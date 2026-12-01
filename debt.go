package engine

import "math"

type Debt struct {
	Name    string  `json:"name"`
	Balance float64 `json:"balance"`
	Rate    float64 `json:"rate"`
	Minimum float64 `json:"min_payment"`
}

type DebtPayoffInput struct {
	Debts  []Debt   `json:"debts"`
	Extra  float64  `json:"extraMonthlyPayment"`
	Return *float64 `json:"investmentReturn"`
}

type PayoffStrategy struct {
	Months      int      `json:"months_to_debt_free"`
	Interest    float64  `json:"total_interest_paid"`
	Order       []string `json:"payoff_order"`
	Years       float64  `json:"years_to_debt_free"`
	Description string   `json:"description"`
}

type InvestmentAlternative struct {
	Return         float64 `json:"assumed_investment_return_pct"`
	Highest        float64 `json:"highest_debt_rate_pct"`
	Weighted       float64 `json:"weighted_avg_debt_rate_pct"`
	Recommendation string  `json:"recommendation"`
}

type DebtPayoffResult struct {
	Avalanche   PayoffStrategy        `json:"avalanche"`
	Snowball    PayoffStrategy        `json:"snowball"`
	Savings     float64               `json:"interest_saved_avalanche_vs_snowball"`
	Unpayable   []string              `json:"unpayableDebts"`
	Alternative InvestmentAlternative `json:"invest_instead"`
}

func payoffMonths(balance, rate, payment float64) float64 {
	if balance <= 0 {
		return 0
	}
	if payment <= 0 {
		return math.Inf(1)
	}
	r := rate / 12
	if r <= 0 {
		return math.Ceil(balance / payment)
	}
	if payment <= balance*r {
		return math.Inf(1)
	}
	return math.Ceil(-math.Log(1-r*balance/payment) / math.Log(1+r))
}

func payoffStrategy(input []Debt, extra float64, avalanche bool) PayoffStrategy {
	debts := append([]Debt(nil), input...)
	result := PayoffStrategy{Order: []string{}, Description: "Smallest balance first (faster first wins, more motivation)"}
	if avalanche {
		result.Description = "Highest interest rate first (minimizes total interest)"
	}
	minimums := 0.0
	for _, d := range debts {
		minimums += d.Minimum
	}
	recorded := make(map[string]bool)
	for result.Months < 1200 {
		active := false
		pool := extra + minimums
		for i := range debts {
			d := &debts[i]
			if d.Balance <= 0.01 {
				continue
			}
			active = true
			interest := d.Balance * (d.Rate / 12)
			d.Balance += interest
			result.Interest += interest
			payment := min(d.Minimum, d.Balance)
			d.Balance -= payment
			pool -= payment
		}
		if !active {
			break
		}
		result.Months++
		for pool > 0.01 {
			target := -1
			for i, d := range debts {
				if d.Balance <= 0.01 {
					continue
				}
				if target < 0 || (avalanche && d.Rate > debts[target].Rate) || (!avalanche && d.Balance < debts[target].Balance) {
					target = i
				}
			}
			if target < 0 {
				break
			}
			payment := min(pool, debts[target].Balance)
			debts[target].Balance -= payment
			pool -= payment
		}
		for _, d := range debts {
			if d.Balance <= 0.01 && !recorded[d.Name] {
				result.Order = append(result.Order, d.Name)
				recorded[d.Name] = true
			}
		}
	}
	result.Years = math.Floor(float64(result.Months)/12*10+0.5) / 10
	result.Interest = math.Floor(result.Interest + 0.5)
	return result
}

// DebtPayoff compares avalanche, snowball and investing using the same
// amortization threshold and minimum-payment budget as the household planner.
func DebtPayoff(input DebtPayoffInput) DebtPayoffResult {
	r := DebtPayoffResult{Unpayable: []string{}}
	var payable []Debt
	var total, weighted, highest float64
	for _, d := range input.Debts {
		if math.IsInf(payoffMonths(d.Balance, d.Rate, d.Minimum+input.Extra), 1) {
			r.Unpayable = append(r.Unpayable, d.Name)
			continue
		}
		payable = append(payable, d)
		total += d.Balance
		weighted += float64(d.Rate * d.Balance)
		highest = max(highest, d.Rate)
	}
	if total > 0 {
		weighted /= total
	}
	r.Avalanche = payoffStrategy(payable, input.Extra, true)
	r.Snowball = payoffStrategy(payable, input.Extra, false)
	r.Savings = r.Snowball.Interest - r.Avalanche.Interest
	expected := 0.07
	if input.Return != nil {
		expected = *input.Return
	}
	r.Alternative = InvestmentAlternative{
		Return:  math.Floor(expected*100 + 0.5),
		Highest: math.Floor(highest*1000+0.5) / 10, Weighted: math.Floor(weighted*1000+0.5) / 10,
		Recommendation: "Paying down debt gives a guaranteed return higher than the assumed market return — prioritize debt payoff.",
	}
	if expected > highest {
		r.Alternative.Recommendation = "Investing the extra likely beats paying down even your highest-rate debt — but pay all minimums and weigh the guaranteed return of debt payoff against market risk."
	} else if expected > weighted {
		r.Alternative.Recommendation = "Mixed: investing may beat your lower-rate debts but not the highest. Consider paying down high-rate debt first, then investing."
	}
	return r
}
