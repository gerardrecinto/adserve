// Package metrics is a small Prometheus text-format registry built on the standard library.
package metrics

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

type Counter struct{ v atomic.Uint64 }

func (c *Counter) Inc()          { c.v.Add(1) }
func (c *Counter) Add(n uint64)  { c.v.Add(n) }
func (c *Counter) Value() uint64 { return c.v.Load() }

// Histogram has fixed upper bounds in seconds.
type Histogram struct {
	bounds []float64
	counts []atomic.Uint64
	sumUs  atomic.Uint64
	total  atomic.Uint64
}

func (h *Histogram) Observe(seconds float64) {
	i := sort.SearchFloat64s(h.bounds, seconds)
	h.counts[i].Add(1)
	h.sumUs.Add(uint64(seconds * 1e6))
	h.total.Add(1)
}

type Registry struct {
	mu       sync.Mutex
	counters map[string]*Counter // key is name{labels}
	help     map[string]string
	hists    map[string]*Histogram
	gauges   map[string]func() float64
}

func New() *Registry {
	return &Registry{counters: map[string]*Counter{}, help: map[string]string{}, hists: map[string]*Histogram{}, gauges: map[string]func() float64{}}
}

// Counter returns the counter for name and an optional label string such as `reason="freq"`.
func (r *Registry) Counter(name, help, labels string) *Counter {
	key := name
	if labels != "" {
		key += "{" + labels + "}"
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if c, ok := r.counters[key]; ok {
		return c
	}
	c := &Counter{}
	r.counters[key] = c
	r.help[name] = help
	return c
}

func (r *Registry) Histogram(name, help string, bounds []float64) *Histogram {
	r.mu.Lock()
	defer r.mu.Unlock()
	if h, ok := r.hists[name]; ok {
		return h
	}
	h := &Histogram{bounds: bounds, counts: make([]atomic.Uint64, len(bounds)+1)}
	r.hists[name] = h
	r.help[name] = help
	return h
}

func (r *Registry) Gauge(name, help string, f func() float64) {
	r.mu.Lock()
	r.gauges[name] = f
	r.help[name] = help
	r.mu.Unlock()
}

func base(key string) string {
	if i := strings.IndexByte(key, '{'); i >= 0 {
		return key[:i]
	}
	return key
}

// Render writes the registry in the Prometheus text format.
func (r *Registry) Render(w io.Writer) {
	r.mu.Lock()
	defer r.mu.Unlock()
	keys := make([]string, 0, len(r.counters))
	for k := range r.counters {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	seen := map[string]bool{}
	for _, k := range keys {
		n := base(k)
		if !seen[n] {
			fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s counter\n", n, r.help[n], n)
			seen[n] = true
		}
		fmt.Fprintf(w, "%s %d\n", k, r.counters[k].Value())
	}
	gk := make([]string, 0, len(r.gauges))
	for k := range r.gauges {
		gk = append(gk, k)
	}
	sort.Strings(gk)
	for _, k := range gk {
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s gauge\n%s %g\n", k, r.help[k], k, k, r.gauges[k]())
	}
	hk := make([]string, 0, len(r.hists))
	for k := range r.hists {
		hk = append(hk, k)
	}
	sort.Strings(hk)
	for _, k := range hk {
		h := r.hists[k]
		fmt.Fprintf(w, "# HELP %s %s\n# TYPE %s histogram\n", k, r.help[k], k)
		var cum uint64
		for i, b := range h.bounds {
			cum += h.counts[i].Load()
			fmt.Fprintf(w, "%s_bucket{le=\"%g\"} %d\n", k, b, cum)
		}
		cum += h.counts[len(h.bounds)].Load()
		fmt.Fprintf(w, "%s_bucket{le=\"+Inf\"} %d\n%s_sum %g\n%s_count %d\n", k, cum, k, float64(h.sumUs.Load())/1e6, k, h.total.Load())
	}
}
