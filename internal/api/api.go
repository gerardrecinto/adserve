// Package api is the HTTP side: the ad decision endpoint, health, readiness and metrics.
package api

import (
	"context"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gerardrecinto/adserve/internal/decision"
	"github.com/gerardrecinto/adserve/internal/metrics"
	"github.com/gerardrecinto/adserve/internal/target"
)

// Server wires the engine to HTTP.
type Server struct {
	Engine *decision.Engine
	Reg    *metrics.Registry
	// Ready is asked by /readyz. Return an error to be taken out of rotation.
	Ready func(ctx context.Context) error

	draining atomic.Bool
	once     sync.Once

	fill, noFill, freqErr, badReq *metrics.Counter
	skipT, skipP, skipF           *metrics.Counter
	lat                           *metrics.Histogram
}

func (s *Server) init() {
	s.once.Do(func() {
		r := s.Reg
		s.fill = r.Counter("ad_requests_total", "Ad requests by result.", `result="fill"`)
		s.noFill = r.Counter("ad_requests_total", "Ad requests by result.", `result="no_fill"`)
		s.badReq = r.Counter("ad_requests_total", "Ad requests by result.", `result="bad_request"`)
		s.freqErr = r.Counter("freq_store_errors_total", "Frequency store errors served open.", "")
		s.skipT = r.Counter("ad_skipped_total", "Campaigns skipped by reason.", `reason="targeting"`)
		s.skipP = r.Counter("ad_skipped_total", "Campaigns skipped by reason.", `reason="pacing"`)
		s.skipF = r.Counter("ad_skipped_total", "Campaigns skipped by reason.", `reason="frequency"`)
		s.lat = r.Histogram("ad_decision_seconds", "Time to decide.", []float64{0.00005, 0.0001, 0.00025, 0.0005, 0.001, 0.005, 0.025})
	})
}

// Drain makes /readyz fail so the proxy stops sending traffic before shutdown.
func (s *Server) Drain() { s.draining.Store(true) }

func (s *Server) Handler() http.Handler {
	s.init()
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/ad", s.ad)
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok\n")) })
	mux.HandleFunc("GET /readyz", s.ready)
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; version=0.0.4")
		s.Reg.Render(w)
	})
	return mux
}

func (s *Server) ready(w http.ResponseWriter, r *http.Request) {
	if s.draining.Load() {
		http.Error(w, "draining", http.StatusServiceUnavailable)
		return
	}
	if snap := s.Engine.Campaigns.Load(); snap == nil || len(snap.Campaigns) == 0 {
		http.Error(w, "no campaigns loaded", http.StatusServiceUnavailable)
		return
	}
	if s.Ready != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 200*time.Millisecond)
		defer cancel()
		if err := s.Ready(ctx); err != nil {
			http.Error(w, "dependency: "+err.Error(), http.StatusServiceUnavailable)
			return
		}
	}
	w.Write([]byte("ready\n"))
}

var bufs = sync.Pool{New: func() any { b := make([]byte, 0, 256); return &b }}

// GET /v1/ad?country=CA&device=mobile&user=123[&hour=20]
// 200 with the chosen ad, 204 when nothing fits, 400 for a bad request.
func (s *Server) ad(w http.ResponseWriter, r *http.Request) {
	start := time.Now()
	q := r.URL.Query()
	user, err := strconv.ParseUint(q.Get("user"), 10, 64)
	country, device := q.Get("country"), q.Get("device")
	if err != nil || len(country) != 2 || device == "" {
		s.badReq.Inc()
		http.Error(w, "need country (2 letters), device and numeric user", http.StatusBadRequest)
		return
	}
	hour := s.Engine.Now().UTC().Hour()
	if h := q.Get("hour"); h != "" {
		if hv, err := strconv.Atoi(h); err == nil && hv >= 0 && hv < 24 {
			hour = hv
		}
	}
	res := s.Engine.Decide(r.Context(), target.Request{Country: country, Device: device, Hour: hour, UserID: user})
	s.skipT.Add(uint64(res.SkippedTarget))
	s.skipP.Add(uint64(res.SkippedPacing))
	s.skipF.Add(uint64(res.SkippedFreq))
	if res.FreqError {
		s.freqErr.Inc()
	}
	s.lat.Observe(time.Since(start).Seconds())
	if !res.Filled {
		s.noFill.Inc()
		w.WriteHeader(http.StatusNoContent)
		return
	}
	s.fill.Inc()
	bp := bufs.Get().(*[]byte)
	b := (*bp)[:0]
	b = append(b, `{"campaign":`...)
	b = strconv.AppendUint(b, uint64(res.CampaignID), 10)
	b = append(b, `,"creative":`...)
	b = strconv.AppendQuote(b, res.Creative)
	b = append(b, `,"bid_cpm":`...)
	b = strconv.AppendFloat(b, res.BidCPM, 'f', 2, 64)
	b = append(b, '}', '\n')
	w.Header().Set("Content-Type", "application/json")
	w.Write(b)
	*bp = b
	bufs.Put(bp)
}
