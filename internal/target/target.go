// Package target decides whether a campaign may run for a request.
// Each rule is a small type behind one interface, so rules can be mixed per campaign.
package target

// Request is what the ad slot tells us about the viewer.
type Request struct {
	Country string // ISO code, for example "CA"
	Device  string // "mobile", "desktop", "tv"
	Hour    int    // 0 to 23, UTC
	UserID  uint64
}

// Targeter answers whether a request fits a rule.
type Targeter interface {
	Match(r Request) bool
}

// Geo matches a set of countries. Empty means all.
type Geo struct{ set map[string]struct{} }

func NewGeo(countries []string) Geo {
	g := Geo{set: make(map[string]struct{}, len(countries))}
	for _, c := range countries {
		g.set[c] = struct{}{}
	}
	return g
}

func (g Geo) Match(r Request) bool {
	if len(g.set) == 0 {
		return true
	}
	_, ok := g.set[r.Country]
	return ok
}

// Device matches a set of device classes. Empty means all.
type Device struct{ set map[string]struct{} }

func NewDevice(devices []string) Device {
	d := Device{set: make(map[string]struct{}, len(devices))}
	for _, c := range devices {
		d.set[c] = struct{}{}
	}
	return d
}

func (d Device) Match(r Request) bool {
	if len(d.set) == 0 {
		return true
	}
	_, ok := d.set[r.Device]
	return ok
}

// Daypart matches hours in [From, To). When From > To the window wraps past midnight.
type Daypart struct{ From, To int }

func (d Daypart) Match(r Request) bool {
	if d.From == d.To {
		return true
	}
	if d.From < d.To {
		return r.Hour >= d.From && r.Hour < d.To
	}
	return r.Hour >= d.From || r.Hour < d.To
}

// All is true only when every rule matches. It is itself a Targeter.
type All []Targeter

func (a All) Match(r Request) bool {
	for _, t := range a {
		if !t.Match(r) {
			return false
		}
	}
	return true
}
