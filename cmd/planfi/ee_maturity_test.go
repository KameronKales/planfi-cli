package main

import (
	"fmt"
	"testing"
)

// A zero original rate isolates the guarantee. At a 4% extension rate the
// $25 unit becomes $25.50 and then $26.01 across its next two half years.
func TestEEExtensionAndFinalMaturity(t *testing.T) {
	for _, tc := range []struct {
		years                 int
		rate, extension, want float64
	}{
		{20, 0, 0, 2000}, {21, 0, .04, 2080.80}, {30, 0, 0, 2000}, {35, 0, 0, 2000},
	} {
		input := fmt.Sprintf(`{"vehicle":"ee","eePurchase":1000,"eeFixedRate":%v,"eeExtensionRate":%v,"holdYears":%d}`, tc.rate, tc.extension, tc.years)
		checkSpecialist(t, "cash-ladder", input, func(r map[string]any) {
			ee := r["savingsBonds"].(map[string]any)["ee"].(map[string]any)
			if ee["valueAtHold"] != tc.want || ee["redemptionValueNet"] != tc.want {
				t.Fatal(ee)
			}
		})
	}
	// Positive extension interest must stop after the thirtieth year.
	var atMaturity float64
	for _, years := range []int{30, 31} {
		input := fmt.Sprintf(`{"vehicle":"ee","eePurchase":1000,"eeFixedRate":0,"eeExtensionRate":0.04,"holdYears":%d}`, years)
		checkSpecialist(t, "cash-ladder", input, func(r map[string]any) {
			v := r["savingsBonds"].(map[string]any)["ee"].(map[string]any)["valueAtHold"].(float64)
			if years == 30 {
				atMaturity = v
			} else if v != atMaturity {
				t.Fatalf("post-maturity accrual %v to %v", atMaturity, v)
			}
		})
	}
}
