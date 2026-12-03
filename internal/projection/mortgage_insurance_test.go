package projection

import "testing"

func TestMortgageInsuranceDelinquencyAndCure(t *testing.T) {
	loan := map[string]any{"principal": 81000.0, "annualInterestRate": 0.06, "years": 10.0,
		"privateMortgageInsurance": map[string]any{"monthlyPremium": 81.0, "originalValue": 100000.0}}
	h := NewHouseholdLoans([]any{map[string]any{"mortgage": loan}}, nil)
	for month := 1; month <= 7; month++ {
		cash := 1200.0
		if month == 5 || month == 6 {
			cash = 899.27
		}
		if month == 7 {
			cash = 2000
		}
		result, err := h.Month(month, 0, 0, cash, 0, 0)
		if err != nil {
			t.Fatal(err)
		}
		p := result.Insurance[0].(map[string]any)
		if month == 6 && (p["status"] != "waiting_for_current_payments" || p["premiumDue"] != 81.0 || result.UnpaidInsurance != 162.0) {
			t.Fatal(p)
		}
		if month == 7 && (p["status"] != "automatic_78" || p["premiumDue"] != 0.0 || p["premiumPaid"] != 162.0 || result.UnpaidInsurance != 0.0) {
			t.Fatal(p)
		}
	}
}
