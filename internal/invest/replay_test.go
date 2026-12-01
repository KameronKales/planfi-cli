package invest

import (
	"testing"

	engine "github.com/KameronKales/planfi-cli"
)

func TestPortableReviewPrecision(t *testing.T) {
	decision := func(r float64, months int) DecisionReport {
		return DecisionReport{HorizonMonths: months, Historical: &HistoricalDecision{
			PoorOpening: &engine.EarlySequence{OpeningReturn: r},
		}}
	}
	saved := review{Balances: map[string]float64{"cashValue": 123.456}, Decision: decision(.25, 24)}
	for _, tc := range []struct {
		cash, rate float64
		months     int
		match      bool
	}{
		{123.455, .25000000000000006, 24, true},
		{123.454, .25, 24, false},
		{123.456, .250001, 24, false},
		{123.456, .25, 23, false},
	} {
		if got := reviewMatches(map[string]float64{"cashValue": tc.cash}, decision(tc.rate, tc.months), saved); got != tc.match {
			t.Errorf("cash %v rate %v months %d matched %t", tc.cash, tc.rate, tc.months, got)
		}
	}
}
