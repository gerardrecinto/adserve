// Package pacing spreads a daily impression budget across the day.
package pacing

import "time"

// Slack lets a campaign run this much ahead of an even schedule, so a busy
// minute does not starve it.
const Slack = 1.10

// Allow reports whether a campaign that has reserved `reserved` of `budget`
// impressions may serve another one at `now` (UTC). A budget of 0 means unlimited.
func Allow(reserved, budget uint64, now time.Time) bool {
	if budget == 0 {
		return true
	}
	if reserved >= budget {
		return false
	}
	u := now.UTC()
	secs := u.Hour()*3600 + u.Minute()*60 + u.Second()
	frac := float64(secs) / 86400
	allowed := float64(budget)*frac*Slack + 1 // the +1 lets a new day start
	return float64(reserved) < allowed
}
