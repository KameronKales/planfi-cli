package planning

import (
	"strings"
	"testing"
)

func TestPersonalReturnRoots(t *testing.T) {
	// Equal ACT/365 periods make each equation a quadratic in (1 + rate).
	for _, tt := range []struct {
		name                          string
		open, interim, endFlow, close int64
		want                          float64
		reason                        string
	}{
		{"two positive roots at ten and twenty percent", 100, -230, 132, 0, 0, "multiple"},
		{"no positive root", 100, -100, 100, 0, 0, "no money-weighted return"},
		{"near tangency", 100, -200, 100, 0, 0, "cannot certify"},
		{"total loss", 100, 0, 0, 0, -1, ""},
		{"total loss before a close-day deposit", 100, 0, 90, 90, -1, ""},
		{"investment doubles over two years", 100, 0, 0, 200, .41421356, ""},
		{"zero return", 100, 0, 0, 100, 0, ""},
		{"never invested", 0, 0, 0, 0, 0, "no net invested"},
		{"only ending deposit", 0, 0, 100, 100, 0, "no net invested"},
		{"no initial capital and no contributions", 0, 0, 0, 100, 0, "both capital"},
		{"prior withdrawal and final contribution", 100, -200, 60, 140, 1.34164079, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, unavailable := personalReturn("2024-12-31", "2026-12-31", USDFromCents(tt.open), USDFromCents(tt.close), map[string]USD{"2025-12-31": USDFromCents(tt.interim), "2026-12-31": USDFromCents(tt.endFlow)})
			if tt.reason != "" {
				if r != nil || !strings.Contains(unavailable, tt.reason) {
					t.Fatalf("rate %v, reason %q", r, unavailable)
				}
				return
			}
			if r == nil || *r != tt.want || unavailable != "" {
				t.Fatalf("got %v (%s), want %v", r, unavailable, tt.want)
			}
		})
	}
}
