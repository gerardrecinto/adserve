package pacing

import (
	"testing"
	"time"
)

func at(h, m int) time.Time { return time.Date(2026, 12, 1, h, m, 0, 0, time.UTC) }

func TestAllow(t *testing.T) {
	if !Allow(0, 1000, at(0, 0)) {
		t.Error("first impression of the day must be allowed")
	}
	if !Allow(100, 1000, at(6, 0)) { // a quarter of the day: about 275 allowed
		t.Error("100 of 1000 at 06:00 should be allowed")
	}
	if Allow(300, 1000, at(6, 0)) {
		t.Error("300 of 1000 at 06:00 is ahead of schedule even with slack")
	}
	if Allow(1000, 1000, at(23, 59)) {
		t.Error("a spent budget must stop")
	}
	if !Allow(5_000_000, 0, at(1, 0)) {
		t.Error("budget 0 means unlimited")
	}
}
