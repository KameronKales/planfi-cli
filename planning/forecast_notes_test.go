package planning

import (
	"encoding/json"
	"testing"
)

func TestForecastNotesFollowExplicitAssumptions(t *testing.T) {
	if empty, err := json.Marshal(ForecastNotes(Plan{})); err != nil || string(empty) != "[]" {
		t.Fatalf("empty plan notes %s, %v", empty, err)
	}
	p := Plan{
		LongTermCare: &LongTermCare{ProbabilityNeedCare: new(0.0)},
		RMD:          &RMD{},
		RealEstate:   []RealEstate{{PurchaseYearsFromNow: new(0.0)}, {PurchaseYearsFromNow: new(1.0)}},
	}
	n := ForecastNotes(p)
	if len(n) != 3 || n[0].Code != "specified_care_episode" || n[0].Field != "longTermCare.probabilityNeedCare" || n[0].Calculator != "long-term-care" || n[1].Calculator != "rmd-projection" || n[2].Field != "realEstate.1.purchaseYearsFromNow" {
		t.Fatalf("unexpected notes %+v", n)
	}
}
