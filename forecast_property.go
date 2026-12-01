package engine

import (
	"context"
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/jsmath"
	"github.com/KameronKales/planfi-cli/internal/projection"
	"math"
	"strconv"
)

// All period amounts retain their source units. Rent, operating expenses and
// mortgage payments are monthly snapshots. CashReserve carries actual cash
// receipts, debt service and one-time sale proceeds through this period.
type forecastPropertyPeriod struct {
	BrokerageDeposit, RentalDeposit, Equity, Rent, Expenses, MortgagePayments float64
	Freed, RentalFreed, Extra, TotalRentalCashFlow, CashReserve               float64
	DepreciationShelter                                                       float64
	Details                                                                   []any
}

type forecastLoan struct {
	principal, monthlyRate, termMonths, required, scheduled float64
	extraBalances                                           []float64
	payoff                                                  int
}

func newForecastLoan(loan forecastObject) forecastLoan {
	principal := loan.f("principal")
	rate := loan.f("annualInterestRate") / 12
	term := loan.f("years") * 12
	l := forecastLoan{principal: principal, monthlyRate: rate, termMonths: term, payoff: int(math.Ceil(term))}
	if term <= 0 {
		return l
	}
	if rate == 0 {
		l.required = principal / term
	} else {
		l.required = principal * rate / -jsmath.Expm1(-term*jsmath.Log1p(rate))
	}
	extra := loan.f("extraMonthlyPayment")
	l.scheduled = l.required + extra
	// With an extra payment the reference amortizes one installment at a
	// time. Reuse that exact sequence for all annual/monthly snapshots.
	if extra != 0 {
		l.extraBalances = []float64{principal}
		balance := principal
		for balance > 0 && float64(len(l.extraBalances)-1) < term {
			interest := multiply(balance, rate)
			balance -= min(l.scheduled-interest, balance)
			l.extraBalances = append(l.extraBalances, balance)
		}
		l.payoff = len(l.extraBalances) - 1
	}
	return l
}

func (l forecastLoan) balance(month int) float64 {
	if float64(month) >= l.termMonths || l.principal == 0 {
		return 0
	}
	if month <= 0 {
		return l.principal
	}
	if l.extraBalances != nil {
		if month >= len(l.extraBalances) {
			return 0
		}
		return l.extraBalances[month]
	}
	remaining := l.termMonths - float64(month)
	if l.monthlyRate == 0 {
		return l.principal * (remaining / l.termMonths)
	}
	r := jsmath.Log1p(l.monthlyRate)
	return multiply(l.principal, jsmath.Expm1(-remaining*r)) / jsmath.Expm1(-l.termMonths*r)
}

func forecastCashBalance(cash forecastObject, t, age, yearsToRetirement float64) float64 {
	deferredYears := max(0, t-yearsToRetirement)
	t = min(t, yearsToRetirement)
	if cash == nil {
		return 0
	}
	r := cash.f("annualAppreciationRate")
	value := multiply(cash.f("initialValue"), jsPow(1+r, t))
	monthly := cash.f("monthlyContribution")
	var schedule []projection.CashPhase
	for _, phase := range cash.arr("contributionSchedule") {
		amount := monthly
		if phase.b("stop") {
			amount = 0
		} else if phase["amount"] != nil {
			amount = phase.f("amount") / 12
		}
		schedule = append(schedule, projection.CashPhase{StartAge: phase.f("startAge"), Monthly: amount})
	}
	value += projection.CashDeposits(r, t, age, monthly, schedule)
	return multiply(value, jsPow(1+r, deferredYears))
}

func warningCash(input forecastObject, t, age float64) float64 {
	cash := input.obj("cash")
	value := forecastCashBalance(cash, t, age, t)
	r := cash.f("annualAppreciationRate")
	sales := 0.0
	for _, holding := range input.arr("speculativeInvestments") {
		exit := holding.f("holdPeriodYears")
		if !holding.b("isCompleteLoss") && exit > 0 && t >= exit {
			proceeds := holding.f("initialValue") * jsPow(1+holding.f("annualGrowthRate"), exit)
			sales += multiply(proceeds, jsPow(1+r, t-exit))
		}
	}
	return value + sales
}

type projectedProperty struct {
	spec              forecastObject
	name              string
	loan              forecastLoan
	purchase, sale    int
	rental            bool
	expenses, netRent float64
}

func rentalTax(property forecastObject, status string, sale forecastObject) forecastObject {
	loan := property.obj("mortgage")
	down := 1.0
	if loan.f("principal") > 0 {
		down = max(0, 1-loan.f("principal")/max(1, property.f("initialValue")))
	}
	args := forecastObject{"purchasePrice": property.f("initialValue"), "landValuePercent": property.f("landValuePercent", .2), "closingCostsPercent": property.f("closingCostsPercent", .03), "downPaymentPercent": down, "mortgageRate": loan.f("annualInterestRate"), "mortgageTermYears": loan.f("years"), "monthlyRent": property.f("rentalIncome"), "vacancyRate": property.f("vacancyRate", .05), "managementFeePercent": property.f("managementFeePercent"), "annualAppreciation": property.f("annualAppreciationRate"), "filingStatus": status}
	if sale == nil {
		args["annualPropertyTax"] = property.f("monthlyPropertyTaxExpense") * 12
		args["annualInsurance"] = property.f("monthlyHomeownersInsuranceExpense") * 12
		args["annualMaintenance"] = property.f("monthlyMaintenanceExpense") * 12
		args["annualHOA"] = property.f("monthlyHoaExpense") * 12
	} else {
		for key, value := range sale {
			args[key] = value
		}
	}
	// The reference leaves pre-tax cash flow intact when an older stored
	// property lacks the fields required for a tax estimate.
	result, _ := forecastSpecialist("rental-property-tax", args)
	return result
}

func forecastProperties(ctx context.Context, input forecastObject, periods int, monthly bool, age, retirementAge float64) ([]forecastPropertyPeriod, error) {
	rows := make([]forecastPropertyPeriod, periods+1)
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		rows[i].Details = []any{}
	}
	step := 12
	if monthly {
		step = 1
	}
	status := input.obj("fundingWaterfall").s("filingStatus")
	if status == "" {
		status = "single"
	}
	var props []projectedProperty
	shelters := make(map[int]float64)
	fromRent := make([]float64, periods+1)
	for i, p := range input.arr("realEstate") {
		l := newForecastLoan(p.obj("mortgage"))
		prop := projectedProperty{spec: p, name: p.s("name"), loan: l, rental: p.b("isRentalProperty"),
			purchase: int(math.Round(p.f("purchaseYearsFromNow") * 12)), sale: math.MaxInt32}
		if prop.name == "" {
			prop.name = "Property " + strconv.Itoa(i+1)
		}
		if p["sellYearsFromNow"] != nil {
			prop.sale = int(math.Round(p.f("sellYearsFromNow") * 12))
		}
		prop.expenses = p.f("monthlyMaintenanceExpense") + p.f("monthlyPropertyTaxExpense") + p.f("monthlyHomeownersInsuranceExpense") + p.f("monthlyHoaExpense") + p.f("additionalMonthlyExpense")
		prop.netRent = p.f("rentalIncome") - prop.expenses
		if prop.rental && p.b("afterTax") {
			shelters[i] = rentalTax(p, status, nil).f("depreciationShelterValue")
		}
		props = append(props, prop)
		if l.principal <= 0 {
			continue
		}
		last := prop.purchase + l.payoff - 1
		end := min(float64(periods*step), (retirementAge-age)*12, float64(prop.sale))
		surplus := max(0, l.scheduled-multiply(l.balance(l.payoff-1), 1+l.monthlyRate))
		for m := max(last, 0); float64(m) < end; m++ {
			freed := l.scheduled
			if m == last {
				freed = surplus
			}
			rows[m/step+1].BrokerageDeposit += freed
			if prop.rental {
				fromRent[m/step+1] += freed
				rows[m/step+1].RentalDeposit += freed
			}
		}
	}
	cash := 0.0
	cashGrowth := jsPow(1+input.obj("cash").f("annualAppreciationRate"), float64(step)/12)
	for i := range rows {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		row := &rows[i]
		if i > 0 {
			cash = multiply(cash, cashGrowth) - fromRent[i]
		}
		elapsed := i * step
		for idx, p := range props {
			l := p.loan
			s := p.spec
			start, end := max(p.purchase, elapsed-step, 0), min(elapsed, p.sale)
			if p.rental && end > start {
				if elapsed%12 == 0 {
					row.DepreciationShelter += shelters[idx]
				}
				bal := l.balance(start - p.purchase)
				for m := start; m < end; m++ {
					due := multiply(bal, 1+l.monthlyRate)
					payment := min(l.scheduled, due)
					cash += p.netRent - payment
					bal = due - payment
				}
			}
			if elapsed < p.purchase {
				continue
			}

			if elapsed >= p.sale {
				if p.sale >= p.purchase && elapsed-step < p.sale {
					held := p.sale - p.purchase
					price := s.f("salePriceOverride", multiply(s.f("initialValue"), jsPow(1+s.f("annualAppreciationRate"), float64(held)/12)))
					cost := s.f("sellingCostPct", .07)
					proceeds := price - multiply(price, cost) - l.balance(held)
					if s.b("afterTax") {
						proceeds -= rentalTax(s, status, forecastObject{"holdYears": max(1, float64(held)/12), "salePriceOverride": price, "sellingCostPercent": cost, "exchange1031": s.b("exchange1031")}).f("totalSaleTax")
					}
					cash += proceeds
				}
				row.Details = append(row.Details, forecastObject{"planIndex": idx, "held": false, "marketValue": 0, "mortgageBalance": 0, "name": p.name + " (sold)", "propertyValue": "$0", "remainingBalance": "$0", "isPaidOff": true})
				continue
			}
			held := elapsed - p.purchase
			value := multiply(s.f("initialValue"), jsPow(1+s.f("annualAppreciationRate"), float64(held)/12))
			balance := l.balance(held)
			row.Equity += value - balance
			next := min(l.scheduled, multiply(balance, 1+l.monthlyRate))
			detail := forecastObject{"planIndex": idx, "held": true, "marketValue": value, "mortgageBalance": balance, "name": p.name, "propertyValue": forecastMoney(value), "remainingBalance": forecastMoney(balance), "isPaidOff": balance <= 0}
			if p.rental {
				net := p.netRent - next
				row.Rent += s.f("rentalIncome")
				row.Expenses += p.expenses
				row.TotalRentalCashFlow += net
				detail["monthlyCashFlow"] = forecastMoney(net)
				if net < 0 {
					reserve := warningCash(input, float64(elapsed/12)+float64(elapsed%12)/12, age)
					msg := "Negative cash flow of " + forecastMoney(-net) + " per month"
					if reserve > 0 {
						msg += fmt.Sprintf(". Cash will be exhausted in %.0f months.", math.Floor(reserve/-net))
					} else {
						msg += " with no cash reserves."
					}
					detail["cashFlowWarning"] = msg
				}
			}
			row.Details = append(row.Details, detail)
			row.MortgagePayments += next
			row.Extra += max(0, next-(l.scheduled-s.obj("mortgage").f("extraMonthlyPayment")))
			if l.principal > 0 && age+float64(elapsed/12)+float64(elapsed%12)/12 < retirementAge {
				row.Freed += l.scheduled - next
				if p.rental {
					row.RentalFreed += l.scheduled - next
				}
			}
		}
		row.CashReserve = cash
	}
	return rows, nil
}
