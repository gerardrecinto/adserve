// Package campaign holds campaigns as an immutable snapshot that readers load
// without a lock. A reload builds a new snapshot and swaps one pointer.
package campaign

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync/atomic"

	"github.com/gerardrecinto/adserve/internal/target"
)

//go:embed sample.json
var sampleJSON []byte

// Sample returns the built-in demo campaigns.
func Sample() []byte { return sampleJSON }

// Spec is the JSON shape of a campaign.
type Spec struct {
	ID            uint32   `json:"id"`
	Name          string   `json:"name"`
	Creative      string   `json:"creative"`
	BidCPM        float64  `json:"bid_cpm"`
	DailyBudget   uint64   `json:"daily_budget"` // impressions per day, 0 = unlimited
	FreqCap       int      `json:"freq_cap"`     // per user per window, 0 = none
	FreqWindowSec int      `json:"freq_window_sec"`
	Countries     []string `json:"countries"`
	Devices       []string `json:"devices"`
	HourFrom      int      `json:"hour_from"`
	HourTo        int      `json:"hour_to"`
}

// Campaign is a Spec compiled for the hot path. The counters are shared across snapshots.
type Campaign struct {
	Spec
	Match     target.Targeter
	Reserved  *atomic.Uint64 // decisions that chose this campaign today
	Delivered *atomic.Uint64 // impressions confirmed over TCP
}

// Snapshot is sorted by bid, highest first, so the first campaign that passes every check wins.
type Snapshot struct {
	Campaigns []*Campaign
	byID      map[uint32]*Campaign
}

func (s *Snapshot) Get(id uint32) (*Campaign, bool) { c, ok := s.byID[id]; return c, ok }

// Store holds the current snapshot.
type Store struct{ p atomic.Pointer[Snapshot] }

func (s *Store) Load() *Snapshot { return s.p.Load() }

// Replace compiles specs and swaps them in. Counters of campaigns that keep their id carry over.
func (s *Store) Replace(specs []Spec) error {
	seen := map[uint32]bool{}
	old := s.p.Load()
	snap := &Snapshot{byID: make(map[uint32]*Campaign, len(specs))}
	for _, sp := range specs {
		if seen[sp.ID] {
			return fmt.Errorf("duplicate campaign id %d", sp.ID)
		}
		seen[sp.ID] = true
		if sp.BidCPM < 0 || sp.HourFrom < 0 || sp.HourFrom > 24 || sp.HourTo < 0 || sp.HourTo > 24 {
			return fmt.Errorf("campaign %d: bid or hours out of range", sp.ID)
		}
		if sp.FreqCap > 0 && sp.FreqWindowSec <= 0 {
			return fmt.Errorf("campaign %d: freq_cap needs freq_window_sec", sp.ID)
		}
		c := &Campaign{Spec: sp, Reserved: new(atomic.Uint64), Delivered: new(atomic.Uint64)}
		if old != nil {
			if prev, ok := old.byID[sp.ID]; ok {
				c.Reserved, c.Delivered = prev.Reserved, prev.Delivered
			}
		}
		c.Match = target.All{target.NewGeo(sp.Countries), target.NewDevice(sp.Devices), target.Daypart{From: sp.HourFrom, To: sp.HourTo}}
		snap.Campaigns = append(snap.Campaigns, c)
		snap.byID[sp.ID] = c
	}
	sort.SliceStable(snap.Campaigns, func(i, j int) bool { return snap.Campaigns[i].BidCPM > snap.Campaigns[j].BidCPM })
	s.p.Store(snap)
	return nil
}

// ReplaceJSON parses a JSON array of specs and swaps them in.
func (s *Store) ReplaceJSON(b []byte) error {
	var specs []Spec
	if err := json.Unmarshal(b, &specs); err != nil {
		return fmt.Errorf("parse campaigns: %w", err)
	}
	return s.Replace(specs)
}

// ReloadFile reads path and swaps it in. A bad file leaves the old snapshot serving.
func (s *Store) ReloadFile(path string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return s.ReplaceJSON(b)
}

// Impression records a confirmed impression. It reports false for an unknown campaign.
func (s *Store) Impression(id uint32) bool {
	snap := s.p.Load()
	if snap == nil {
		return false
	}
	c, ok := snap.byID[id]
	if ok {
		c.Delivered.Add(1)
	}
	return ok
}
