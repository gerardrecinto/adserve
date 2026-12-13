package target

import "testing"

func TestRules(t *testing.T) {
	req := Request{Country: "CA", Device: "mobile", Hour: 23}
	cases := []struct {
		name string
		t    Targeter
		want bool
	}{
		{"geo hit", NewGeo([]string{"CA", "US"}), true},
		{"geo miss", NewGeo([]string{"CY"}), false},
		{"geo empty matches all", NewGeo(nil), true},
		{"device miss", NewDevice([]string{"tv"}), false},
		{"daypart inside", Daypart{From: 18, To: 24}, true},
		{"daypart wraps midnight, late hour", Daypart{From: 22, To: 2}, true},
		{"all needs every rule", All{NewGeo([]string{"CA"}), NewDevice([]string{"tv"})}, false},
		{"all passes", All{NewGeo([]string{"CA"}), Daypart{From: 20, To: 24}}, true},
	}
	for _, c := range cases {
		if got := c.t.Match(req); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
	noon := Request{Country: "CA", Hour: 12}
	if (Daypart{From: 22, To: 2}).Match(noon) {
		t.Error("wrapped window matched noon")
	}
}
