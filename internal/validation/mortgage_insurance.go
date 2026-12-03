package validation

import (
	"fmt"
	"math"
)

// The election uses the contractual principal, rate and term from origination.
// A currently outstanding balance on a seasoned or modified loan cannot
// establish the original amortization schedule.
func validateMortgageInsurance(plan map[string]any, path string) error {
	properties, _ := plan["realEstate"].([]any)
	for i, item := range properties {
		property := item.(map[string]any)
		loan, _ := property["mortgage"].(map[string]any)
		policy, _ := loan["privateMortgageInsurance"].(map[string]any)
		if policy == nil {
			continue
		}
		where := childPath(path, fmt.Sprintf("realEstate[%d].mortgage.privateMortgageInsurance", i))
		if property["isRentalProperty"] == true || loan["refinance"] != nil {
			return invalid(where, "use a covered owner-occupied fixed-rate loan at origination without a modeled refinance")
		}
		term := loan["years"].(float64) * 12
		if math.Trunc(term) != term {
			return invalid(where, "the original mortgage term must be a whole number of monthly installments")
		}
		if n, ok := policy["firstUnbilledAfterApproval"].(float64); ok && (n != math.Trunc(n) || n > term) {
			return invalid(where+".firstUnbilledAfterApproval", "enter a whole servicer-confirmed first unbilled payment within the original loan term")
		}
	}
	return nil
}
