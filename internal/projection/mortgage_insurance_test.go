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
		if month == 5 && p["status"] != "threshold_met_payments_past_due" {
			t.Fatal(p)
		}
		if month == 6 && (p["status"] != "waiting_for_current_payments" || p["premiumDue"] != 81.0 || result.UnpaidInsurance != 162.0) {
			t.Fatal(p)
		}
		if month == 7 && (p["status"] != "automatic_78" || p["premiumDue"] != 0.0 || p["premiumPaid"] != 162.0 || result.UnpaidInsurance != 0.0) {
			t.Fatal(p)
		}
	}
}

func TestMortgageInsuranceContractRoundsHalfCent(t *testing.T) {
	// $80,005.20 at 5% / 12 accrues exactly $333.355, posted as $333.36.
	m := map[string]any{"annualInterestRate": 0.05, "privateMortgageInsurance": map[string]any{"originalValue": 100000.0, "monthlyPremium": 81.0}}
	p := newMortgageInsurance(m, 80005.20)
	l := homeLoan{term: 120, installment: 850.00}
	p.settle(&l, 1, func(target float64, _ bool) float64 { return target })
	if p.original.balance != 79488.56 {
		t.Fatal(p.original.balance)
	}
}
