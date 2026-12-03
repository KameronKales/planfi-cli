package projection

import "math"

// mortgageInsurance tracks the original amortization separately from the
// borrower's actual balance. Extra and missed payments change only the latter.
type mortgageInsurance struct {
	original                                 installmentDebt
	value, premium, arrears                  float64
	approved, eligible, termination          int
	ended                                    string
	billed, paid, installmentPaid, extraPaid float64
}

func newMortgageInsurance(m map[string]any, principal float64) *mortgageInsurance {
	p, _ := m["privateMortgageInsurance"].(map[string]any)
	if p == nil {
		return nil
	}
	return &mortgageInsurance{value: amount(p, "originalValue"), premium: amount(p, "monthlyPremium"),
		original: installmentDebt{balance: principal, monthlyRate: decimalMonthlyRate(amount(m, "annualInterestRate"))}, approved: int(amount(p, "firstUnbilledAfterApproval"))}
}

func (p *mortgageInsurance) atThreshold(principal float64, pct int) bool {
	// Both the reported principal and the original property value are USD
	// cents. Do not round the percentage itself to a whole percent.
	return math.Round(principal*100)*100 <= math.Round(p.value*100)*float64(pct)
}

func (p *mortgageInsurance) settle(l *homeLoan, n int, fund func(float64, bool) float64) {
	p.billed, p.paid = 0, 0
	// The original level-payment schedule posts interest and installments in cents.
	p.original.balance = debtMoney(max(0, p.original.balance+p.original.interest()-debtMoney(l.installment)))
	if p.termination == 0 && p.atThreshold(p.original.balance, 78) {
		p.termination = n
	}
	if p.eligible == 0 && p.atThreshold(p.original.balance, 80) {
		p.eligible = n
	}
	// Bring existing premiums current first. A late payment never increases principal.
	p.paid = fund(p.arrears, true)
	p.arrears = debtMoney(p.arrears - p.paid)
	current := l.arrears < 0.005 && p.arrears == 0
	if p.ended == "" {
		switch {
		case current && p.termination != 0:
			p.ended = "automatic_78"
		case current && n > l.term/2:
			p.ended = "midpoint"
		case current && p.approved > 0 && n >= p.approved && p.eligible > 0:
			p.ended = "approved"
		default:
			p.billed = p.premium
			paid := fund(p.billed, true)
			p.paid += paid
			p.arrears = debtMoney(p.arrears + p.billed - paid)
		}
	}
}

func (p *mortgageInsurance) receipt(l *homeLoan, n int) map[string]any {
	status := p.ended
	if status == "" {
		switch {
		case p.termination > 0 || n > l.term/2:
			status = "waiting_for_current_payments"
		case p.eligible > 0 && (l.arrears >= 0.005 || p.arrears > 0):
			status = "threshold_met_payments_past_due"
		case p.eligible > 0:
			status = "eligible_to_request"
		default:
			status = "active"
		}
	}
	return map[string]any{"propertyIndex": float64(l.index), "payment": float64(n), "status": status,
		"scheduledPrincipal": p.original.balance, "actualPrincipal": l.balance, "principalAndInterestPaid": p.installmentPaid,
		"extraPrincipalPaid": p.extraPaid, "premiumDue": p.billed, "premiumPaid": p.paid, "unpaidPremium": p.arrears,
		"firstEligiblePayment": float64(p.eligible), "scheduled78Payment": float64(p.termination)}
}
