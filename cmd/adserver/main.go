// adserver answers ad requests over HTTP and takes impression beacons over TCP.
package main

import (
	"context"
	"encoding/json"
	"flag"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/gerardrecinto/adserve/internal/api"
	"github.com/gerardrecinto/adserve/internal/campaign"
	"github.com/gerardrecinto/adserve/internal/decision"
	"github.com/gerardrecinto/adserve/internal/freq"
	"github.com/gerardrecinto/adserve/internal/ingest"
	"github.com/gerardrecinto/adserve/internal/metrics"
	"github.com/gerardrecinto/adserve/internal/respclient"
)

type sink struct {
	cs         *campaign.Store
	imp, click *metrics.Counter
}

func (s sink) Record(f ingest.Frame) bool {
	if f.Type == ingest.TypeClick {
		_, ok := s.cs.Load().Get(f.Campaign)
		if ok {
			s.click.Inc()
		}
		return ok
	}
	ok := s.cs.Impression(f.Campaign)
	if ok {
		s.imp.Inc()
	}
	return ok
}

func main() {
	httpAddr := flag.String("http", ":8080", "HTTP listen address")
	tcpAddr := flag.String("tcp", ":9090", "impression beacon TCP listen address")
	file := flag.String("campaigns", "", "campaigns JSON file; empty uses the built-in sample")
	redisAddr := flag.String("redis", "", "Redis address for shared frequency caps; empty keeps counts in memory")
	logJSON := flag.Bool("log-json", true, "JSON logs")
	flag.Parse()

	var h slog.Handler = slog.NewTextHandler(os.Stderr, nil)
	if *logJSON {
		h = slog.NewJSONHandler(os.Stderr, nil)
	}
	log := slog.New(h)

	var cs campaign.Store
	load := func() error {
		if *file == "" {
			return cs.ReplaceJSON(campaign.Sample())
		}
		return cs.ReloadFile(*file)
	}
	if err := load(); err != nil {
		log.Error("load campaigns", "err", err)
		os.Exit(1)
	}

	var store freq.Store = freq.NewMemory()
	var ready func(context.Context) error
	reg := metrics.New()
	if *redisAddr != "" {
		rc := respclient.New(*redisAddr, 32, 50*time.Millisecond)
		defer rc.Close()
		br := freq.NewBreaker(freq.Redis{C: rc}, 5, 2*time.Second)
		store = br
		reg.Gauge("freq_breaker_open", "1 while the Redis breaker is open.", func() float64 {
			if br.Open() {
				return 1
			}
			return 0
		})
		ready = func(ctx context.Context) error { _, err := rc.Do(ctx, "PING"); return err }
	}
	reg.Gauge("campaigns_loaded", "Campaigns in the current snapshot.", func() float64 { return float64(len(cs.Load().Campaigns)) })

	engine := decision.New(&cs, store)
	srv := &api.Server{Engine: engine, Reg: reg, Ready: ready}
	httpSrv := &http.Server{
		Addr: *httpAddr, Handler: srv.Handler(),
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second, IdleTimeout: 60 * time.Second,
	}

	ing := &ingest.Server{Sink: sink{cs: &cs, imp: reg.Counter("beacons_total", "Beacons by type.", `type="impression"`), click: reg.Counter("beacons_total", "Beacons by type.", `type="click"`)}, MaxConns: 4096}
	reg.Gauge("ingest_bad_frames_total", "Frames that failed to decode.", func() float64 { return float64(ing.Bad.Load()) })
	reg.Gauge("ingest_busy_total", "Connections refused at the limit.", func() float64 { return float64(ing.Busy.Load()) })
	l, err := net.Listen("tcp", *tcpAddr)
	if err != nil {
		log.Error("listen tcp", "err", err)
		os.Exit(1)
	}

	go func() {
		if err := httpSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Error("http", "err", err)
			os.Exit(1)
		}
	}()
	go func() {
		if err := ing.Serve(l); err != nil {
			log.Error("tcp", "err", err)
		}
	}()
	log.Info("listening", "http", *httpAddr, "tcp", *tcpAddr, "redis", *redisAddr, "campaigns", len(cs.Load().Campaigns))

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	for s := range sig {
		if s == syscall.SIGHUP {
			if err := load(); err != nil {
				log.Error("reload failed, still serving the old campaigns", "err", err)
			} else {
				log.Info("campaigns reloaded", "count", len(cs.Load().Campaigns))
			}
			continue
		}
		log.Info("draining", "signal", s.String())
		srv.Drain()                 // readiness fails first
		time.Sleep(2 * time.Second) // give the proxy time to notice
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = httpSrv.Shutdown(ctx)
		_ = ing.Shutdown(ctx)
		cancel()
		out, _ := json.Marshal(map[string]uint64{"accepted": ing.Accepted.Load(), "rejected": ing.Rejected.Load()})
		log.Info("stopped", "beacons", string(out))
		return
	}
}
