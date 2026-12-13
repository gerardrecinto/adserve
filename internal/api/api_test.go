package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gerardrecinto/adserve/internal/campaign"
	"github.com/gerardrecinto/adserve/internal/decision"
	"github.com/gerardrecinto/adserve/internal/freq"
	"github.com/gerardrecinto/adserve/internal/metrics"
)

func newServer(t *testing.T) *Server {
	t.Helper()
	var cs campaign.Store
	if err := cs.ReplaceJSON(campaign.Sample()); err != nil {
		t.Fatal(err)
	}
	e := decision.New(&cs, freq.NewMemory())
	e.Now = func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }
	return &Server{Engine: e, Reg: metrics.New()}
}

func get(h http.Handler, url string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", url, nil))
	return rec
}

func TestAdEndpoint(t *testing.T) {
	h := newServer(t).Handler()
	rec := get(h, "/v1/ad?country=US&device=desktop&user=1")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"campaign":1`) || !strings.Contains(rec.Body.String(), `"creative":"https://cdn.example/c/premium-na.mp4"`) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	for _, bad := range []string{"/v1/ad", "/v1/ad?country=USA&device=tv&user=1", "/v1/ad?country=US&device=tv&user=abc", "/v1/ad?country=US&user=1"} {
		if c := get(h, bad).Code; c != 400 {
			t.Errorf("%s: got %d want 400", bad, c)
		}
	}
}

func TestNoFillIs204(t *testing.T) {
	s := newServer(t)
	s.Engine.Campaigns.ReplaceJSON([]byte(`[{"id":1,"countries":["CY"]}]`))
	if c := get(s.Handler(), "/v1/ad?country=US&device=tv&user=1").Code; c != 204 {
		t.Fatalf("got %d want 204", c)
	}
}

func TestMetricsCountResultsAndSkips(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	get(h, "/v1/ad?country=US&device=desktop&user=1")
	get(h, "/v1/ad?country=bad&device=desktop&user=1")
	body := get(h, "/metrics").Body.String()
	for _, want := range []string{`ad_requests_total{result="fill"} 1`, `ad_requests_total{result="bad_request"} 1`, "ad_decision_seconds_count 1"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
}

func TestReadinessAndDrain(t *testing.T) {
	s := newServer(t)
	h := s.Handler()
	if c := get(h, "/readyz").Code; c != 200 {
		t.Fatalf("ready: %d", c)
	}
	s.Ready = func(context.Context) error { return errors.New("redis unreachable") }
	if rec := get(h, "/readyz"); rec.Code != 503 || !strings.Contains(rec.Body.String(), "redis") {
		t.Fatalf("dependency down: %d %s", rec.Code, rec.Body)
	}
	s.Ready = nil
	s.Drain()
	if c := get(h, "/readyz").Code; c != 503 {
		t.Fatalf("draining should fail readiness, got %d", c)
	}
	if c := get(h, "/healthz").Code; c != 200 {
		t.Fatalf("liveness must stay up while draining, got %d", c)
	}
}
