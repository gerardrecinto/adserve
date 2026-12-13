// loadgen drives the HTTP ad endpoint and the TCP beacon port and prints throughput and latency.
package main

import (
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gerardrecinto/adserve/internal/ingest"
)

func pct(s []time.Duration, p float64) time.Duration {
	if len(s) == 0 {
		return 0
	}
	return s[int(float64(len(s)-1)*p)]
}

func main() {
	base := flag.String("url", "http://127.0.0.1:8080", "ad server base URL")
	tcp := flag.String("tcp", "", "beacon address; when set, also sends pipelined impression beacons")
	workers := flag.Int("c", 64, "concurrent workers")
	dur := flag.Duration("d", 8*time.Second, "duration")
	users := flag.Int("users", 100000, "distinct users")
	flag.Parse()

	tr := &http.Transport{MaxIdleConnsPerHost: *workers, MaxConnsPerHost: *workers}
	cl := &http.Client{Transport: tr, Timeout: 2 * time.Second}
	countries := []string{"US", "CA", "CY", "DE", "GB", "FR"}
	devices := []string{"mobile", "desktop", "tv"}

	var reqs, fills, nofills, errs atomic.Int64
	lat := make([][]time.Duration, *workers)
	var wg sync.WaitGroup
	end := time.Now().Add(*dur)
	for w := 0; w < *workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			r := rand.New(rand.NewSource(int64(w) + 1))
			for time.Now().Before(end) {
				u := fmt.Sprintf("%s/v1/ad?country=%s&device=%s&user=%d", *base, countries[r.Intn(len(countries))], devices[r.Intn(len(devices))], r.Intn(*users))
				t0 := time.Now()
				resp, err := cl.Get(u)
				if err != nil {
					errs.Add(1)
					continue
				}
				_, _ = io.Copy(io.Discard, resp.Body) // read the body so the connection is reused
				resp.Body.Close()
				lat[w] = append(lat[w], time.Since(t0))
				reqs.Add(1)
				switch resp.StatusCode {
				case 200:
					fills.Add(1)
				case 204:
					nofills.Add(1)
				default:
					errs.Add(1)
				}
			}
		}(w)
	}

	var beacons atomic.Int64
	if *tcp != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, err := net.Dial("tcp", *tcp)
			if err != nil {
				fmt.Fprintln(os.Stderr, "beacon dial:", err)
				return
			}
			defer c.Close()
			const batch = 256
			ack := make([]byte, batch)
			for time.Now().Before(end) {
				var wire []byte
				for i := 0; i < batch; i++ {
					wire = ingest.Encode(wire, ingest.Frame{Type: ingest.TypeImp, Campaign: uint32(1 + i%4), UnixMs: uint64(time.Now().UnixMilli()), User: uint64(i)})
				}
				if _, err := c.Write(wire); err != nil {
					return
				}
				if _, err := io.ReadFull(c, ack); err != nil {
					return
				}
				beacons.Add(batch)
			}
		}()
	}
	wg.Wait()

	var all []time.Duration
	for _, l := range lat {
		all = append(all, l...)
	}
	sort.Slice(all, func(i, j int) bool { return all[i] < all[j] })
	secs := dur.Seconds()
	fmt.Printf("%d requests in %s: %.0f req/s, fill %d, no fill %d, errors %d\n", reqs.Load(), *dur, float64(reqs.Load())/secs, fills.Load(), nofills.Load(), errs.Load())
	fmt.Printf("latency p50 %s  p95 %s  p99 %s  max %s\n", pct(all, .5), pct(all, .95), pct(all, .99), pct(all, 1))
	if *tcp != "" {
		fmt.Printf("beacons acked: %d (%.0f/s)\n", beacons.Load(), float64(beacons.Load())/secs)
	}
	if errs.Load() > 0 {
		os.Exit(1)
	}
}
