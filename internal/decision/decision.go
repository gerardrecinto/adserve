// Package decision picks the ad for one request.
//
// Order of checks, cheapest first: targeting, pacing, frequency cap. The frequency
// check can hit the network, so it runs only for a campaign that already passed the other two.
package decision

import (
	"context"
	"time"

	"github.com/gerardrecinto/adserve/internal/campaign"
	"github.com/gerardrecinto/adserve/internal/freq"
	"github.com/gerardrecinto/adserve/internal/pacing"
	"github.com/gerardrecinto/adserve/internal/target"
)

// Result is the outcome of one decision, with counts of why other campaigns were skipped.
type Result struct {
	Filled     bool
	CampaignID uint32
	Creative   string
	BidCPM     float64

	SkippedTarget, SkippedPacing, SkippedFreq int
	FreqError                                 bool // the store failed and we served without a cap check
}

// Engine is safe for concurrent use.
type Engine struct {
	Campaigns *campaign.Store
	Freq      freq.Store
	Now       func() time.Time
	// FailOpen serves the ad when the frequency store errors. Without it the
	// campaign is skipped. Serving is the default: an ad shown one time too many
	// costs less than an empty slot.
	FailOpen bool
	// OnStep, when set, is told each check as it runs: stage is "target", "pacing"
	// or "freq". It is nil on the server and used by the browser demo to draw the trace.
	OnStep func(campaignID uint32, stage string, passed bool)
}

func New(c *campaign.Store, f freq.Store) *Engine {
	return &Engine{Campaigns: c, Freq: f, Now: time.Now, FailOpen: true}
}

func (e *Engine) Decide(ctx context.Context, req target.Request) Result {
	var res Result
	snap := e.Campaigns.Load()
	if snap == nil {
		return res
	}
	now := e.Now()
	for _, c := range snap.Campaigns {
		okT := c.Match.Match(req)
		e.step(c.ID, "target", okT)
		if !okT {
			res.SkippedTarget++
			continue
		}
		okP := pacing.Allow(c.Reserved.Load(), c.DailyBudget, now)
		e.step(c.ID, "pacing", okP)
		if !okP {
			res.SkippedPacing++
			continue
		}
		if c.FreqCap > 0 && e.Freq != nil {
			ok, err := e.Freq.Allow(ctx, freq.Key(c.ID, req.UserID), c.FreqCap, time.Duration(c.FreqWindowSec)*time.Second)
			e.step(c.ID, "freq", err != nil && e.FailOpen || err == nil && ok)
			if err != nil {
				res.FreqError = true
				if !e.FailOpen {
					res.SkippedFreq++
					continue
				}
			} else if !ok {
				res.SkippedFreq++
				continue
			}
		}
		c.Reserved.Add(1)
		res.Filled, res.CampaignID, res.Creative, res.BidCPM = true, c.ID, c.Creative, c.BidCPM
		return res
	}
	return res
}

func (e *Engine) step(id uint32, stage string, ok bool) {
	if e.OnStep != nil {
		e.OnStep(id, stage, ok)
	}
}
