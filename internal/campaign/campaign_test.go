package campaign

import (
	"strings"
	"sync"
	"testing"

	"github.com/gerardrecinto/adserve/internal/target"
)

func TestSampleLoadsSortedByBid(t *testing.T) {
	var s Store
	if err := s.ReplaceJSON(Sample()); err != nil {
		t.Fatal(err)
	}
	cs := s.Load().Campaigns
	if len(cs) != 4 || cs[0].ID != 1 || cs[3].ID != 4 {
		t.Fatalf("unexpected order: %v", cs)
	}
	if !cs[0].Match.Match(target.Request{Country: "CA", Device: "tv"}) {
		t.Error("campaign 1 should match CA on tv")
	}
}

func TestBadInputKeepsOldSnapshot(t *testing.T) {
	var s Store
	if err := s.ReplaceJSON(Sample()); err != nil {
		t.Fatal(err)
	}
	before := s.Load()
	for name, in := range map[string]string{
		"duplicate id":  `[{"id":1},{"id":1}]`,
		"cap no window": `[{"id":1,"freq_cap":3}]`,
		"not json":      `{`,
		"bad hours":     `[{"id":1,"hour_from":30}]`,
	} {
		if err := s.ReplaceJSON([]byte(in)); err == nil {
			t.Errorf("%s: expected an error", name)
		}
	}
	if s.Load() != before {
		t.Error("a failed reload replaced the snapshot")
	}
}

func TestCountersSurviveReload(t *testing.T) {
	var s Store
	_ = s.ReplaceJSON(Sample())
	c, _ := s.Load().Get(1)
	c.Reserved.Add(7)
	if !s.Impression(1) || s.Impression(99) {
		t.Fatal("impression bookkeeping wrong")
	}
	_ = s.ReplaceJSON([]byte(strings.Replace(string(Sample()), `"bid_cpm": 9.50`, `"bid_cpm": 1.00`, 1)))
	c2, _ := s.Load().Get(1)
	if c2.Reserved.Load() != 7 || c2.Delivered.Load() != 1 {
		t.Errorf("counters lost on reload: %d %d", c2.Reserved.Load(), c2.Delivered.Load())
	}
	if s.Load().Campaigns[0].ID == 1 {
		t.Error("lower bid should have moved campaign 1 down")
	}
}

func TestReadersDuringReload(t *testing.T) {
	var s Store
	_ = s.ReplaceJSON(Sample())
	var wg sync.WaitGroup
	stop := make(chan struct{})
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					if len(s.Load().Campaigns) != 4 {
						t.Error("reader saw a partial snapshot")
						return
					}
				}
			}
		}()
	}
	for i := 0; i < 200; i++ {
		_ = s.ReplaceJSON(Sample())
	}
	close(stop)
	wg.Wait()
}
