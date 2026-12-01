package projection

import (
	"math"

	"github.com/KameronKales/planfi-cli/internal/jsmath"
)

// Purchases tracks brokerage down payments, acquired assets, and their financing.
// Close runs in the investment projection; Month then settles loans against cash.
type Purchases struct {
	goals      []purchase
	homeGrowth float64
}

type purchase struct {
	input                                                     map[string]any
	kind, name                                                string
	month                                                     int
	target, price, principal, rate, payment, balance, arrears float64
	term                                                      int
	attempted, closed                                         bool
	available, paid                                           float64
}

func amount(m map[string]any, key string) float64 {
	v, _ := m[key].(float64)
	return v
}

func NewPurchases(goals []any, baseAge, homeGrowth float64) *Purchases {
	p := &Purchases{homeGrowth: homeGrowth}
	for _, v := range goals {
		g, _ := v.(map[string]any)
		kind, _ := g["type"].(string)
		name, _ := g["name"].(string)
		price := amount(g, "totalCost")
		q := purchase{input: g, kind: kind, name: name, price: price, target: price, month: int(math.Ceil((amount(g, "purchaseAge")-baseAge)*12 - 1e-9))}
		switch kind {
		case "vacation_property":
			q.target = min(price, amount(g, "downPaymentSavings"))
			q.principal = price - q.target
		case "vehicle":
			afterTrade := max(0, price-amount(g, "tradeInValue"))
			q.target = min(afterTrade, amount(g, "downPayment"))
			q.principal = afterTrade - q.target
		}
		q.rate = amount(g, "loanRate") / 12
		q.term = int(math.Ceil(amount(g, "loanTermYears") * 12))
		if q.principal > 0 && q.term > 0 {
			q.payment = q.principal / float64(q.term)
			if q.rate != 0 {
				q.payment = q.principal * q.rate / -jsmath.Expm1(-float64(q.term)*jsmath.Log1p(q.rate))
			}
		}
		q.balance = q.principal
		if q.month < 0 {
			// For purchases made before the opening date assume timely installments
			// through opening. Future principal falls only when cash actually pays.
			q.closed = true
			remaining := max(0, q.term+q.month)
			if q.term > 0 {
				q.balance = q.principal * float64(remaining) / float64(q.term)
				if q.rate > 0 {
					q.balance = q.principal * jsmath.Expm1(-float64(remaining)*jsmath.Log1p(q.rate)) / jsmath.Expm1(-float64(q.term)*jsmath.Log1p(q.rate))
				}
			}
		}
		p.goals = append(p.goals, q)
	}
	return p
}

// Close attempts purchases in input order. A failed purchase consumes no cash.
func (p *Purchases) Close(month int, brokerage float64) float64 {
	for i := range p.goals {
		g := &p.goals[i]
		if month != g.month || g.attempted {
			continue
		}
		g.available = max(0, brokerage)
		g.attempted = true
		if g.target <= g.available+1e-8 {
			g.closed = true
			g.paid = min(g.target, g.available)
			brokerage -= g.paid
		}
	}
	return brokerage
}

type PurchaseFunding struct {
	Month                   int
	Target, Available, Paid float64
	Attempted               bool
}

func (p *Purchases) Funding(i int) PurchaseFunding {
	g := &p.goals[i]
	return PurchaseFunding{Month: g.month, Target: g.target, Available: g.available, Paid: g.paid, Attempted: g.attempted}
}

type PurchaseMonth struct {
	Value, EquityBoost, Debt, CashPayment, NextOperatingFlow float64
	Details                                                  []any
}

// Month values the assets at the end of the month. The first installment is
// due one month after closing. Unpaid interest and past-due installments carry.
func (p *Purchases) Month(month int, cash float64) PurchaseMonth {
	var r PurchaseMonth
	for i := range p.goals {
		g := &p.goals[i]
		owned := g.closed && month >= g.month
		name := g.name
		if name == "" {
			name = g.kind
		}
		d := map[string]any{"name": name, "type": g.kind, "currentValue": 0., "isOwned": owned}
		if id, ok := g.input["id"]; ok {
			d["id"] = id
		}
		if g.attempted && month == g.month {
			d["purchaseCashRequired"] = g.target
			d["brokerageAvailableBefore"] = g.available
			d["purchaseCashPaid"] = g.paid
		}
		r.Details = append(r.Details, d)
		if !owned {
			continue
		}
		if g.name == "" {
			d["name"] = map[string]string{"vacation_property": "Vacation Property", "vehicle": "Vehicle", "boat": "Boat", "renovation": "Renovation"}[g.kind]
		}
		monthsOwned := month - g.month
		age := float64(monthsOwned) / 12
		payment := 0.
		if g.balance > 0 {
			payment = g.payment
			if month > 0 && monthsOwned > 0 {
				g.balance += g.balance * g.rate
				due := min(g.balance, g.payment+g.arrears)
				if monthsOwned >= g.term {
					due = g.balance
				}
				paid := min(cash, due)
				cash -= paid
				r.CashPayment += paid
				g.arrears = due - paid
				g.balance -= paid
				if g.balance < 1e-8 {
					g.balance = 0
					g.arrears = 0
				}
			}
			r.Debt += g.balance
		}
		if g.principal > 0 {
			d["outstandingLoan"] = g.balance
			d["loanArrears"] = g.arrears
		}
		var value float64
		switch g.kind {
		case "vacation_property":
			value = g.price * jsmath.Pow(1+amount(g.input, "annualAppreciationRate"), age)
			income := amount(g.input, "grossRevenueBase") * (1 - amount(g.input, "managementFeePct")) / 12
			cost := amount(g.input, "fixedCosts") / 12
			d["monthlyIncome"] = income
			d["monthlyCost"] = cost + payment
			r.NextOperatingFlow += income - cost
		case "boat", "vehicle":
			value = g.price * jsmath.Pow(1-amount(g.input, "depreciationRate"), age)
			cost := amount(g.input, "annualRunningCosts") / 12
			if g.kind == "vehicle" {
				cost = amount(g.input, "annualInsuranceMaintenance") / 12
			}
			d["monthlyCost"] = cost + payment
			r.NextOperatingFlow -= cost
		case "renovation":
			if adds, _ := g.input["increasesHomeValue"].(bool); adds {
				value = math.Floor(g.price*amount(g.input, "homeValueIncreasePct")/100+.5) * jsmath.Pow(1+p.homeGrowth, age)
			}
			r.EquityBoost += value
		}
		d["currentValue"] = value
		if g.kind != "renovation" {
			r.Value += value
		}
	}
	return r
}
