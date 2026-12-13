//go:build js && wasm

// Command wasm runs the real decision engine in the browser. The page calls adDecide with
// a request and gets the decision, the skip counts and the live counters back.
package main

import (
	"context"
	"encoding/json"
	"syscall/js"
	"time"

	"github.com/gerardrecinto/adserve/internal/campaign"
	"github.com/gerardrecinto/adserve/internal/decision"
	"github.com/gerardrecinto/adserve/internal/freq"
	"github.com/gerardrecinto/adserve/internal/target"
)

var (
	store  campaign.Store
	engine *decision.Engine
	clock  = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
)

func reset() {
	_ = store.ReplaceJSON(campaign.Sample())
	snap := store.Load()
	for _, c := range snap.Campaigns { // counters carry over a Replace, so zero them
		c.Reserved.Store(0)
		c.Delivered.Store(0)
	}
	m := freq.NewMemory()
	m.Now = func() time.Time { return clock }
	engine = decision.New(&store, m)
	engine.Now = func() time.Time { return clock }
	engine.OnStep = func(id uint32, stage string, ok bool) { trace = append(trace, step{id, stage, ok}) }
}

type out struct {
	Filled        bool              `json:"filled"`
	CampaignID    uint32            `json:"campaign"`
	Creative      string            `json:"creative"`
	BidCPM        float64           `json:"bid"`
	SkippedTarget int               `json:"skipped_target"`
	SkippedPacing int               `json:"skipped_pacing"`
	SkippedFreq   int               `json:"skipped_freq"`
	Reserved      map[uint32]uint64 `json:"reserved"`
	Trace         []step            `json:"trace"`
}

type step struct {
	ID    uint32 `json:"id"`
	Stage string `json:"stage"`
	OK    bool   `json:"ok"`
}

var trace []step

func decide(_ js.Value, a []js.Value) any {
	var in struct {
		Country string `json:"country"`
		Device  string `json:"device"`
		Hour    int    `json:"hour"`
		Minute  int    `json:"minute"`
		User    uint64 `json:"user"`
	}
	if err := json.Unmarshal([]byte(a[0].String()), &in); err != nil {
		return `{"error":"bad json"}`
	}
	clock = time.Date(2026, 12, 1, in.Hour, in.Minute, 0, 0, time.UTC)
	trace = trace[:0]
	r := engine.Decide(context.Background(), target.Request{Country: in.Country, Device: in.Device, Hour: in.Hour, UserID: in.User})
	o := out{Filled: r.Filled, CampaignID: r.CampaignID, Creative: r.Creative, BidCPM: r.BidCPM,
		SkippedTarget: r.SkippedTarget, SkippedPacing: r.SkippedPacing, SkippedFreq: r.SkippedFreq, Reserved: map[uint32]uint64{}, Trace: trace}
	for _, c := range store.Load().Campaigns {
		o.Reserved[c.ID] = c.Reserved.Load()
	}
	b, _ := json.Marshal(o)
	return string(b)
}

func main() {
	reset()
	js.Global().Set("adDecide", js.FuncOf(decide))
	js.Global().Set("adReset", js.FuncOf(func(js.Value, []js.Value) any { reset(); return nil }))
	js.Global().Set("adCampaigns", js.FuncOf(func(js.Value, []js.Value) any { return string(campaign.Sample()) }))
	select {}
}
