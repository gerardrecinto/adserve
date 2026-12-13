package decision

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/gerardrecinto/adserve/internal/campaign"
	"github.com/gerardrecinto/adserve/internal/freq"
	"github.com/gerardrecinto/adserve/internal/target"
)

var ctx = context.Background()

func newEngine(t *testing.T, at time.Time) *Engine {
	t.Helper()
	var s campaign.Store
	if err := s.ReplaceJSON(campaign.Sample()); err != nil {
		t.Fatal(err)
	}
	m := freq.NewMemory()
	m.Now = func() time.Time { return at }
	e := New(&s, m)
	e.Now = func() time.Time { return at }
	return e
}

func at(h int) time.Time { return time.Date(2026, 12, 1, h, 0, 0, 0, time.UTC) }

func TestHighestEligibleBidWins(t *testing.T) {
	e := newEngine(t, at(12))
	r := e.Decide(ctx, target.Request{Country: "US", Device: "desktop", Hour: 12, UserID: 1})
	if !r.Filled || r.CampaignID != 1 {
		t.Fatalf("want campaign 1, got %+v", r)
	}
	r = e.Decide(ctx, target.Request{Country: "US", Device: "mobile", Hour: 12, UserID: 1})
	if r.CampaignID != 4 { // not desktop, not evening, not Europe: house ad
		t.Fatalf("mobile at noon should fall to the house ad, got %+v", r)
	}
	if r.SkippedTarget != 3 {
		t.Errorf("skipped by targeting: %d, want 3", r.SkippedTarget)
	}
}

func TestDaypartWrapsMidnight(t *testing.T) {
	e := newEngine(t, at(23))
	r := e.Decide(ctx, target.Request{Country: "CY", Device: "mobile", Hour: 23, UserID: 7})
	if r.CampaignID != 2 {
		t.Fatalf("mobile at 23:00 should get the evening game ad, got %+v", r)
	}
}

func TestFrequencyCapFallsThroughToNextCampaign(t *testing.T) {
	e := newEngine(t, at(12))
	req := target.Request{Country: "US", Device: "desktop", Hour: 12, UserID: 9}
	for i := 0; i < 3; i++ {
		if r := e.Decide(ctx, req); r.CampaignID != 1 {
			t.Fatalf("impression %d: %+v", i+1, r)
		}
	}
	r := e.Decide(ctx, req)
	if r.CampaignID != 4 || r.SkippedFreq != 1 {
		t.Fatalf("after the cap the user should see the house ad with 1 freq skip, got %+v", r)
	}
}

func TestPacingStopsABurst(t *testing.T) {
	e := newEngine(t, at(0)) // midnight: only the first impression of the day is allowed
	filled := 0
	for u := uint64(1); u <= 50; u++ {
		if r := e.Decide(ctx, target.Request{Country: "US", Device: "desktop", UserID: u}); r.CampaignID == 1 {
			filled++
		}
	}
	if filled > 2 {
		t.Fatalf("campaign 1 served %d at midnight; pacing should hold it to about 1", filled)
	}
}

type down struct{}

func (down) Allow(context.Context, string, int, time.Duration) (bool, error) {
	return false, errors.New("redis down")
}

func TestStoreFailureFailsOpenByDefault(t *testing.T) {
	e := newEngine(t, at(12))
	e.Freq = down{}
	req := target.Request{Country: "US", Device: "desktop", Hour: 12, UserID: 1}
	r := e.Decide(ctx, req)
	if !r.Filled || r.CampaignID != 1 || !r.FreqError {
		t.Fatalf("fail open should serve campaign 1 and flag the error: %+v", r)
	}
	e.FailOpen = false
	if r := e.Decide(ctx, req); r.CampaignID != 4 {
		t.Fatalf("fail closed should skip the capped campaign: %+v", r)
	}
}

func TestOnStepTracesEachCheck(t *testing.T) {
	e := newEngine(t, at(12))
	var got []string
	e.OnStep = func(id uint32, stage string, ok bool) {
		got = append(got, fmt.Sprintf("%d/%s/%v", id, stage, ok))
	}
	e.Decide(ctx, target.Request{Country: "US", Device: "desktop", Hour: 12, UserID: 3})
	want := []string{"1/target/true", "1/pacing/true", "1/freq/true"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("trace %v, want %v", got, want)
	}
}

func TestEmptyStoreDoesNotPanic(t *testing.T) {
	var s campaign.Store
	if r := New(&s, nil).Decide(ctx, target.Request{}); r.Filled {
		t.Fatal("no campaigns, nothing to fill")
	}
}

// The benchmark uses unlimited budgets so pacing never ends the run early:
// it measures the full path, targeting, pacing and a frequency check.
func BenchmarkDecide(b *testing.B) {
	var s campaign.Store
	_ = s.Replace([]campaign.Spec{
		{ID: 1, BidCPM: 9, Countries: []string{"US"}},
		{ID: 2, BidCPM: 7, Devices: []string{"mobile"}, FreqCap: 1000000, FreqWindowSec: 3600},
		{ID: 3, BidCPM: 1},
	})
	e := New(&s, freq.NewMemory())
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		var u uint64
		for pb.Next() {
			u++
			if !e.Decide(ctx, target.Request{Country: "CY", Device: "mobile", Hour: 20, UserID: u % 5000}).Filled {
				b.Error("no fill")
				return
			}
		}
	})
}
