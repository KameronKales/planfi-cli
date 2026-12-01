package engine

import (
	"encoding/json"
	"math"
)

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
	// Months and Years apply only when PaidOff is true. An incomplete schedule
	// emits null for both durations in JSON.
	PaidOff         bool     `json:"paid_off"`
	MonthsSimulated int      `json:"months_simulated"`
	Status          string   `json:"status"`
	Remaining       []string `json:"remaining_debts"`
	Months          int      `json:"months_to_debt_free"`
	Interest        float64  `json:"total_interest_paid"`
	Order           []string `json:"payoff_order"`
	Years           float64  `json:"years_to_debt_free"`
	Description     string   `json:"description"`
}

func (p PayoffStrategy) MarshalJSON() ([]byte, error) {
	type plain PayoffStrategy
	var months *int
	var years *float64
	if p.PaidOff {
		months, years = &p.Months, &p.Years
	}
	return json.Marshal(struct {
		plain
		Months *int     `json:"months_to_debt_free"`
		Years  *float64 `json:"years_to_debt_free"`
	}{plain(p), months, years})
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

func (r DebtPayoffResult) MarshalJSON() ([]byte, error) {
	type plain DebtPayoffResult
	var savings *float64
	if r.Avalanche.PaidOff && r.Snowball.PaidOff {
		savings = &r.Savings
	}
	return json.Marshal(struct {
		plain
		Savings *float64 `json:"interest_saved_avalanche_vs_snowball"`
	}{plain(r), savings})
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

// Simulate the household's fixed payment budget, redirecting unused minimums
// and extra payments to the chosen target after paying all active minimums.
func payoffStrategy(input []Debt, extra float64, avalanche bool) PayoffStrategy {
	debts := append([]Debt(nil), input...)
	result := PayoffStrategy{Order: []string{}, Remaining: []string{}, Description: "Smallest balance first (faster first wins, more motivation)"}
	if avalanche {
		result.Description = "Highest interest rate first (minimizes total interest)"
	}
	budget := extra
	for _, d := range debts {
		if d.Balance > 0 {
			budget += d.Minimum
		}
	}
	interestDue := make([]float64, len(debts))
	pay := func(i int, limit float64) float64 {
		d := &debts[i]
		amount := min(limit, d.Balance)
		if amount <= 0 {
			return 0
		}
		interest := min(interestDue[i], amount)
		result.Interest += interest
		interestDue[i] -= interest
		d.Balance -= amount
		if d.Balance == 0 {
			result.Order = append(result.Order, d.Name)
		}
		return amount
	}
	const horizon = 1200
	for {
		pending, canReduce := false, false
		for _, d := range debts {
			if d.Balance <= 0 {
				continue
			}
			pending = true
			if budget > d.Balance*(d.Rate/12) {
				canReduce = true
			}
		}
		if !pending {
			result.Status = "paid_off"
			result.PaidOff = true
			result.Months = result.MonthsSimulated
			result.Years = math.Round(float64(result.Months)/12*10) / 10
			break
		}
		if !canReduce {
			result.Status = "insufficient_payment"
			break
		}
		if result.MonthsSimulated == horizon {
			result.Status = "horizon_exceeded"
			break
		}
		result.MonthsSimulated++
		pool := budget
		for i := range debts {
			d := &debts[i]
			interest := d.Balance * (d.Rate / 12)
			d.Balance += interest
			interestDue[i] += interest
			pool -= pay(i, d.Minimum)
		}
		for pool > 0 {
			target := -1
			for i, d := range debts {
				if d.Balance <= 0 {
					continue
				}
				if target < 0 || (avalanche && d.Rate > debts[target].Rate) || (!avalanche && d.Balance < debts[target].Balance) {
					target = i
				}
			}
			if target < 0 {
				break
			}
			pool -= pay(target, pool)
		}
	}
	for _, d := range debts {
		if d.Balance > 0 {
			result.Remaining = append(result.Remaining, d.Name)
		}
	}
	result.Interest = math.Round(result.Interest*100) / 100
	return result
}

func DebtPayoff(input DebtPayoffInput) DebtPayoffResult {
	r := DebtPayoffResult{Unpayable: []string{}}
	var total, weighted, highest float64
	for _, d := range input.Debts {
		if d.Balance <= 0 {
			continue
		}
		total += d.Balance
		weighted += d.Rate * d.Balance
		highest = max(highest, d.Rate)
	}
	if total > 0 {
		weighted /= total
	}
	r.Avalanche = payoffStrategy(input.Debts, input.Extra, true)
	r.Snowball = payoffStrategy(input.Debts, input.Extra, false)
	// A strategy which merely hit the simulation horizon has not proved a
	// debt unpayable. Report proven inability to progress separately.
	if r.Avalanche.Status == "insufficient_payment" && r.Snowball.Status == "insufficient_payment" {
		inSnowball := make(map[string]bool)
		for _, name := range r.Snowball.Remaining {
			inSnowball[name] = true
		}
		for _, name := range r.Avalanche.Remaining {
			if inSnowball[name] {
				r.Unpayable = append(r.Unpayable, name)
			}
		}
	}
	if r.Avalanche.PaidOff && r.Snowball.PaidOff {
		r.Savings = math.Round((r.Snowball.Interest-r.Avalanche.Interest)*100) / 100
	}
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
