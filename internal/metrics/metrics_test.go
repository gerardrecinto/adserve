package metrics

import (
	"strings"
	"sync"
	"testing"
)

func TestRenderAndConcurrency(t *testing.T) {
	r := New()
	c := r.Counter("ads_total", "Ads.", `result="fill"`)
	h := r.Histogram("lat_seconds", "Latency.", []float64{0.001, 0.01})
	r.Gauge("campaigns", "Loaded.", func() float64 { return 3 })
	var wg sync.WaitGroup
	for i := 0; i < 50; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 100; j++ {
				c.Inc()
				h.Observe(0.0005)
			}
		}()
	}
	wg.Wait()
	var b strings.Builder
	r.Render(&b)
	out := b.String()
	for _, want := range []string{`ads_total{result="fill"} 5000`, `lat_seconds_bucket{le="0.001"} 5000`, `lat_seconds_bucket{le="+Inf"} 5000`, `lat_seconds_count 5000`, "campaigns 3"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q in\n%s", want, out)
		}
	}
	if r.Counter("ads_total", "x", `result="fill"`) != c {
		t.Error("same name and labels must return the same counter")
	}
}
