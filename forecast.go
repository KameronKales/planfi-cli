package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/projection"
	"github.com/KameronKales/planfi-cli/internal/specialist"
	"github.com/KameronKales/planfi-cli/internal/validation"
)

type forecastInvestmentPeriod struct {
	care                                                                                            projection.CareFunding
	brokerageCash                                                                                   float64
	balance, growth, deposits, rollover, extra, cashNeed, requiredSpending, policyGap, retiredShare float64
}

func forecastStockReturns(stocks forecastObject) projection.StockReturns {
	rates, _ := stocks["annualReturns"].([]any)
	return projection.StockReturns{Ongoing: stocks.f("annualAppreciationRate"), Annual: rates, AnnualFee: stocks.f("annualFee")}
}

func (f *forecastFamily) bridgePremium(elapsed float64) float64 {
	total := 0.0
	for index, earner := range f.earners {
		if f.deceased(index, elapsed) {
			continue
		}
		bridge := earner.obj("healthCoverageBridge")
		total += projection.BridgePremium(earner.f("age")+elapsed, earner.f("retirementAge"), bridge.f("endAgeExclusive"), bridge.f("monthlyPremium"))
	}
	return total
}

func forecastWithdrawal(f *forecastFamily, state *forecastYear, intervalAge float64) string {
	if len(f.earners) == 0 {
		if intervalAge >= f.retirement {
			return "full"
		}
		return "none"
	}
	if state.retiredCount == len(f.earners) {
		return "full"
	}
	if state.retiredCount > 0 {
		return "partial"
	}
	return "none"
}

// Each step represents the interval ending at the displayed age. Contributions
// use the employment status at its beginning; discrete events land at its end.
func forecastInvestment(ctx context.Context, f *forecastFamily, goals *forecastGoals, income forecastIncome, loans *projection.HouseholdLoans, lumps map[float64][]forecastLump, props []forecastPropertyPeriod, step int, extraTax, holdings float64, phases []forecastMove, self []float64, observeGoals bool) ([]forecastInvestmentPeriod, float64, error) {
	rows := make([]forecastInvestmentPeriod, len(props))
	stocks := f.input.obj("stocks")
	row := &rows[0]
	for _, l := range lumps[0] {
		row.balance += multiply(l.amount, l.pct) / 100
	}
	row.balance = stocks.f("initialValue") + holdings + row.balance
	opening := row.balance
	settled := stocks.obj("settledCash")
	cash := projection.BrokerageCash{Balance: settled.f("openingBalance"), AnnualReturn: settled.f("annualReturn")}
	paid := min(extraTax, row.balance)
	row.balance = goals.purchases.Close(0, row.balance-paid)
	cash.Settle(opening, row.balance)
	row.brokerageCash = cash.Balance
	rates := forecastStockReturns(stocks)
	swr := f.input.f("safeWithdrawalRate")
	for i := 1; i < len(rows); i++ {
		if err := ctx.Err(); err != nil {
			return nil, 0, err
		}
		r := &rows[i]
		value := rows[i-1].balance
		year := i * step / 12
		if i == 1 && f.input.obj("educationAccount").b("enabled") && f.input.obj("educationAccount").s("netWorthTreatment") == "separate" {
			events := goals.events(0)
			for j := range events {
				if events[j].Type == "college" {
					value = events[j].debit(value, observeGoals)
				}
			}
		}
		before := value
		factor := rates.Growth(float64((i-1)*step)/12, float64(step)/12)
		if settled != nil {
			cash.Settle(rows[i-1].balance, value)
			value = cash.Grow(value, factor, float64(step)/12)
		} else {
			value = multiply(value, factor)
		}
		afterGrowth := value
		r.growth = value - before
		start := (i - 1) * step
		intervalYear := start / 12
		intervalAge := f.age + float64(start)/12
		state := f.monthState(start)
		status := forecastWithdrawal(f, state, intervalAge)
		move := forecastMoveSavings(phases, intervalAge)
		withdraw := 0.0
		share, cap := 0.0, math.Inf(1)
		if status != "none" {
			share = 1
			if status == "partial" {
				share = 0
				for index, earner := range state.statuses {
					if earner.Retired {
						share += f.shares[index]
					}
				}
				cap = multiply(value, swr)
			}
		}
		r.retiredShare = share
		elapsed := float64(start) / 12
		r.care = projection.MonthlyCareFunding(income.care.MonthlyCost(income.care.CurrentAge+elapsed), f.bridgePremium(elapsed), share)
		if status != "none" {
			r.requiredSpending, withdraw, r.policyGap = projection.RetirementSpending(
				state.spend-move+f.bills.AnnualRate(start, step), income.ongoing(intervalAge, state),
				share, r.care.RetiredHealth, cap, float64(step))
			value -= withdraw
		}

		if status != "full" {
			if move != 0 {
				workingShare := 1.0
				if status == "partial" {
					workingShare = 0
					for index, earner := range state.statuses {
						if !earner.Retired {
							workingShare += f.shares[index]
						}
					}
				}
				value += multiply(move, workingShare) * float64(step) / 12
			}
			monthly, _ := f.brokerage(intervalYear, intervalAge)
			monthly += state.taxMonthly
			if self != nil && !f.deceased(0, float64(start)/12) && (len(f.earners) == 0 || !state.statuses[0].Retired) {
				monthly += self[intervalYear]
			}
			r.deposits = multiply(monthly, float64(step))
			value += r.deposits
		}
		if i*step%12 == 0 {
			for _, l := range lumps[float64(year)] {
				value += multiply(l.amount, l.pct/100)
			}
		}
		value = r.care.Reserve(value)
		// Reserve electives only after known care funding. A working debt
		// schedule can release only earnings left after contractual service.
		flows := loans.WorkingPayments(i, r.retiredShare, f.workingMortgageIncome(start), value)
		r.rollover, r.extra = flows.DebtRollover, flows.BrokeragePayment
		value += r.rollover - r.extra
		owner := props[i].BrokerageDeposit - props[i].RentalDeposit
		props[i].BrokerageDeposit = props[i].RentalDeposit + min(owner, flows.HomeRollover)
		ownerNext := props[i-1].Freed - props[i-1].RentalFreed
		props[i-1].Freed = props[i-1].RentalFreed + min(ownerNext, flows.HomeRollover)
		value = goals.purchases.Close(i*step, value)
		if i*step%12 == 0 {
			events := goals.events(year)
			for j := range events {
				if events[j].Type != "purchase" {
					value = events[j].debit(value, observeGoals)
				}
			}
		}
		value += props[i].BrokerageDeposit
		r.cashNeed = min(withdraw, max(0, -value))
		r.balance = max(0, value)
		cash.Settle(afterGrowth, r.balance)
		r.brokerageCash = cash.Balance
	}
	return rows, extraTax - paid, nil
}

func forecastHistoryRow(ctx context.Context, h History, f *forecastFamily, liquid, annualSpend, cashFraction, age, elapsedYears float64) *BacktestResult {
	if liquid < 10000 || len(h.MonthlyReturns) == 0 {
		return nil
	}
	life := f.input.f("lifeExpectancy", 90)
	effectiveAge := age
	if len(f.earners) > 1 {
		effectiveAge = math.Inf(1)
		for _, e := range f.earners {
			effectiveAge = min(effectiveAge, e.f("age")+elapsedYears)
		}
	}
	if effectiveAge >= life {
		return nil
	}
	maxSpending := math.Floor(age) == f.retirement
	result, err := h.BacktestJSONContext(ctx, BacktestInput{RetirementBalance: liquid, AnnualSpending: annualSpend, CurrentAge: effectiveAge, LifeExpectancy: &life, Options: BacktestOptions{CashFraction: cashFraction, IncludeMaxSafeSpending: maxSpending}})
	if err != nil {
		return nil
	}
	value, _ := result.(*BacktestResult)
	return value
}

// Forecast runs the annual or monthly household projection and emits the
// planner's numeric fields and formatted display rows from the same balances.
func Forecast(raw json.RawMessage, monthly bool, months int, includeBacktesting bool, history History) (any, error) {
	numeric, err := planwire.ToEngine(raw)
	if err != nil {
		return nil, err
	}
	return Project(planwire.Projection{Numeric: numeric, Reported: raw}, monthly, months, includeBacktesting, history)
}

// Project runs an internal projection. Applications supply a public plan to Forecast.
func Project(input planwire.Projection, monthly bool, months int, includeBacktesting bool, history History) (any, error) {
	return ProjectContext(context.Background(), input, monthly, months, includeBacktesting, history)
}

// ProjectContext checks cancellation during projection and historical simulations.
func ProjectContext(ctx context.Context, input planwire.Projection, monthly bool, months int, includeBacktesting bool, history History) (any, error) {
	return forecast(ctx, input.Numeric, input.Reported, monthly, months, includeBacktesting, history, nil, nil)
}

// ProjectContextWithRothCapture runs a monthly projection and captures first-year
// baseline conversion state for CompareRothConversions without altering results.
func ProjectContextWithRothCapture(ctx context.Context, input planwire.Projection, months int, history History, capture *specialist.RothConversionCapture) (any, error) {
	return forecast(ctx, input.Numeric, input.Reported, true, months, false, history, nil, capture)
}

func forecast(ctx context.Context, raw, reportedInput json.RawMessage, monthly bool, months int, includeBacktesting bool, history History, outcomes *[]PlannedGoalFunding, rothCapture *specialist.RothConversionCapture) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var requested any
	if err := json.Unmarshal(raw, &requested); err != nil {
		return nil, &validation.Error{Message: err.Error()}
	}
	requestedPlan, _ := requested.(map[string]any)
	_, enteredSalary := requestedPlan["annualSalary"]
	normalized, err := validation.Normalize("NetWorthInputSchema", requested)
	if err != nil {
		return nil, fmt.Errorf("invalid plan: %w", err)
	}
	in := forecastObject(normalized.(map[string]any))
	if settled := in.obj("stocks").obj("settledCash"); settled != nil && settled.f("openingBalance") > in.obj("stocks").f("initialValue") {
		return nil, &validation.Error{Path: "stocks.settledCash.openingBalance", Message: "settled cash is part of the opening brokerage balance and cannot exceed it"}
	}
	if in.obj("budgetExpenseLinks") != nil {
		return nil, &validation.Error{Path: "budgetExpenseLinks", Message: "use a saved household forecast to resolve linked bills or extract its frozen plan first"}
	}
	if in.obj("householdBenefits").obj("stateTax") != nil && ((monthly && months > 12) || (!monthly && in.f("years") > 1)) {
		return nil, &validation.Error{Path: "householdBenefits.stateTax", Message: "2026 workplace resident-state tax covers only the first 12 forecast months; shorten the projection or omit the election"}
	}
	if !fastForecastInput(in) {
		market := history.specialistMarket(ctx)
		market.RothCapture = rothCapture
		var purchases *projection.Purchases
		if outcomes != nil {
			market.PurchaseEvidence = func(p *projection.Purchases) { purchases = p }
		}
		result, err := generatedWithMarket(in, reportedInput, monthly, months, includeBacktesting, market, enteredSalary)
		if err == nil && outcomes != nil {
			horizon := months
			if !monthly {
				horizon = int(in.f("years") * 12)
			}
			schedule, e := newForecastGoals(in, newForecastFamily(in).age, (horizon+11)/12)
			if e != nil {
				return nil, e
			}
			if purchases != nil {
				schedule.purchases = purchases
			}
			*outcomes, err = summarizePlannedGoals(in, schedule, horizon)
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return result, err
	}
	f := newForecastFamily(in)
	f.enteredSalary = enteredSalary
	years := int(in.f("years"))
	periods := months
	if !monthly {
		periods = years * 12
	}
	const step = 1
	if periods < 0 {
		return nil, forecastUnknown("negative forecast horizon")
	}
	props, err := forecastProperties(ctx, in, periods, true, f.age, f.retirement)
	if err != nil {
		return nil, err
	}
	properties, _ := in["realEstate"].([]any)
	if len(properties) > 0 && (len(f.earners) > 0 || enteredSalary) {
		limits := projection.NewHouseholdLoans(properties, nil).WorkingRollovers(periods+1, f.workingMortgageIncome)
		for i := range props {
			ownerDeposit := props[i].BrokerageDeposit - props[i].RentalDeposit
			props[i].BrokerageDeposit = props[i].RentalDeposit + min(ownerDeposit, limits[i])
			ownerNext := props[i].Freed - props[i].RentalFreed
			props[i].Freed = props[i].RentalFreed + min(ownerNext, limits[i+1])
		}
	}
	goals, err := newForecastGoals(in, f.age, max(years, (periods*step+11)/12))
	if err != nil {
		return nil, err
	}
	income := forecastIncome{social: in.arr("socialSecurity"), windows: projection.BenefitWindows(in), guaranteed: in.obj("guaranteedIncome"), care: projection.CareFromInput(in.obj("longTermCare"))}

	members, _ := in["earners"].([]any)
	events, _ := in["lifeEvents"].([]any)
	income.payment = projection.NewGuaranteedPayment(income.guaranteed, members, events, f.age)

	debts, _ := in["debts"].([]any)
	restrictedEscrow, hasRestrictedEscrow := projection.RestrictedEscrow(debts)
	debtAssets := 0.0
	for _, d := range in.arr("debts") {
		debtAssets += d.f("assetValue")
	}
	lumps := forecastLumps(in)
	phases, err := forecastMoves(in, f.retirement)
	if err != nil {
		return nil, err
	}
	self, err := forecastSelfEmployed(&f, max(years, (periods*step+11)/12))
	if err != nil {
		return nil, err
	}
	moveTax := 0.0
	if tx := in.obj("multiStatePartYearTax"); tx != nil {
		r, err := forecastSpecialist("multi-state-tax", tx)
		if err != nil {
			return nil, err
		}
		moveTax = max(0, -r.f("netVsNaive"))
	}
	holdings, err := history.HoldingsValue(in.obj("stocks"))
	if err != nil {
		return nil, err
	}
	stocks, moveTaxAfterStocks, err := forecastInvestment(ctx, &f, goals, income, projection.NewHouseholdLoans(properties, debts), lumps, props, step, moveTax, holdings, phases, self, outcomes != nil)
	if err != nil {
		return nil, err
	}
	if outcomes != nil {
		*outcomes, err = summarizePlannedGoals(in, goals, periods)
		if err != nil {
			return nil, err
		}
	}
	unpaidMoveTax := moveTaxAfterStocks
	moveCash, retainedDeposits := 0.0, 0.0
	payTaxFromDeposits := false
	cash := in.obj("cash")
	cashRate := cash.f("annualAppreciationRate")
	cashGrowth := jsPow(1+cashRate, float64(step)/12)
	swr := in.f("safeWithdrawalRate")
	lifeCash, allDraws, lumpCash, previous := 0.0, 0.0, 0.0, 0.0
	advancedTaxes := 0.0
	metadata := forecastObject{"totalYears": years}
	rows := make([]forecastObject, 0, periods+1)

	speculative := in.arr("speculativeInvestments")
	cashIncomes := in.arr("cashFlowIncomes")
	rates := forecastStockReturns(in.obj("stocks"))
	housing := projection.NewHouseholdLoans(properties, debts)
	var annual projection.Year
	for i := 0; i <= periods; i++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		y, m := i*step/12, i*step%12
		t := float64(y) + float64(m)/12
		age := f.age + float64(y) + float64(m)/12
		state := f.monthState(i * step)
		st := stocks[i]
		prop := props[i]
		row := forecastObject{"year": i, "age": math.Floor(age), "propertyDetails": prop.Details, "backtestingResults": nil}
		childcare, costAfterOffsets := 0.0, 0.0
		if m == 0 {
			if events := goals.events(y); len(events) > 0 {
				list := make([]any, 0, len(events))
				for _, e := range events {
					list = append(list, forecastObject{"name": e.Name, "amount": e.Amount, "type": e.Type})
					if e.Type == "childcare" {
						childcare += e.Amount
						costAfterOffsets += e.Deduction
					}
				}
				row["familyGoalEvents"] = list
			}
			if list := lumps[float64(y)]; len(list) > 0 {
				events := make([]any, 0, len(list))
				for _, l := range list {
					toStocks := multiply(l.amount, l.pct/100)
					toCash := l.amount - toStocks
					lumpCash += toCash
					events = append(events, forecastObject{"name": l.name, "amount": l.amount, "type": l.kind, "toStocks": toStocks, "toCash": toCash})
				}
				row["incomeEvents"] = events
			}
		}
		specValue, sales, details := forecastSpeculative(speculative, float64(i*step)/12, cashRate)
		if len(details) > 0 {
			row["speculativeDetails"] = details
			row["speculativeValue"] = forecastMoney(specValue)
		}
		cashBase := forecastCashBalance(cash, t, f.age, max(0, f.retirement-f.age))
		if payTaxFromDeposits && cash != nil {
			startMonth := (i - 1) * step
			startYear := startMonth / 12
			scheduled := 0.0
			if float64(i*step) <= (f.retirement-f.age)*12+1e-9 {
				scheduled, _ = forecastMonthly(cash, startYear, f.age+float64(startMonth)/12)
			}
			deposit := multiply(scheduled, float64(step))
			toTax := min(deposit, unpaidMoveTax)
			unpaidMoveTax -= toTax
			retainedDeposits = multiply(retainedDeposits, cashGrowth) + (deposit - toTax)
			cashBase = multiply(cash.f("initialValue"), jsPow(1+cashRate, t)) + retainedDeposits
		}
		if i > 0 {
			moveCash = multiply(moveCash, cashGrowth)
			allDraws = multiply(allDraws, cashGrowth)
		}
		advancedTaxes -= prop.DepreciationShelter
		available, err := projection.PropertyCash(i, cashBase+sales+prop.CashReserve+lumpCash+lifeCash-advancedTaxes-moveCash-allDraws, prop.CashReserve)
		if err != nil {
			return nil, err
		}
		payment := min(unpaidMoveTax, available)
		unpaidMoveTax -= payment
		moveCash += payment
		if i == 0 {
			payTaxFromDeposits = unpaidMoveTax > 0
		}
		available -= payment
		draw := min(available, st.cashNeed)
		allDraws += draw
		workingCareDraw := min(available-draw, st.care.CashNeed)
		allDraws += workingCareDraw
		cashValue := available - draw - workingCareDraw
		settlement, err := housing.Month(i, st.retiredShare, max(0, st.requiredSpending-st.policyGap-st.cashNeed+draw-st.care.RetiredHealth), cashValue, f.workingMortgageIncome(max(0, i-1)), st.extra)
		if err != nil {
			return nil, err
		}
		if len(settlement.Insurance) > 0 {
			row["privateMortgageInsurance"] = settlement.Insurance
		}
		cashValue -= settlement.CashPaid
		allDraws += settlement.CashPaid
		for _, adjustment := range settlement.Loans {
			for _, item := range prop.Details {
				detail := item.(forecastObject)
				if detail["planIndex"] != adjustment.Index {
					continue
				}
				prop.Equity -= adjustment.Balance - detail.f("mortgageBalance")
				detail["mortgageBalance"] = adjustment.Balance
				detail["remainingBalance"] = forecastMoney(adjustment.Balance)
				detail["mortgageArrears"] = adjustment.Arrears
				detail["isPaidOff"] = adjustment.Balance <= 0
			}
		}
		purchases := goals.purchases.Month(i, cashValue)
		lifeValue := purchases.Value
		cashValue -= purchases.CashPayment
		allDraws += purchases.CashPayment
		lifeCash += purchases.NextOperatingFlow
		equity := prop.Equity + purchases.EquityBoost
		if len(purchases.Details) > 0 {
			row["lifestyleGoalDetails"] = purchases.Details
		}
		balance := settlement.DebtBalance + settlement.UnpaidInsurance + unpaidMoveTax + purchases.Debt
		edu, separate := goals.educationBalance(y, m)
		total := in.f("reimbursementReceivable") + equity + st.balance + cashValue + specValue + lifeValue + debtAssets + restrictedEscrow - balance + edu
		liquid := st.balance + cashValue - balance
		growth := jsPow(1+in.f("annualSalaryGrowthRate"), float64(y))
		salary := multiply(in.f("annualSalary"), growth)
		projectedSalary := salary
		if len(f.earners) > 0 {
			salary = state.salary
		}
		bench := forecastBench(int(math.Floor(age)))
		behind := false
		if bench > 0 && salary > 0 {
			target := multiply(salary, bench)
			row["retirementBenchmarkTarget"] = forecastMoney(target)
			behind = liquid < target
		}
		row["isBehindRetirementBenchmark"] = behind
		change := total - previous
		previous = total
		if i == 0 {
			change = 0
			row["netWorthChange"] = "N/A"
		} else {
			row["netWorthChange"] = forecastMoney(change)
		}
		ongoing := income.ongoing(age, state)
		care := 12 * income.care.MonthlyCost(income.care.CurrentAge+t)
		move := forecastMoveSavings(phases, age)
		baseSpend := state.spend
		if len(f.earners) == 0 {
			baseSpend = in.f("desiredAnnualSpend")
		}
		baseSpend += f.bills.AnnualRate(i*step, 12)
		spending := max(0, baseSpend+care-move) + 12*f.bridgePremium(t)
		need := max(0, spending-ongoing)
		target := need / swr
		covered := baseSpend > 0 && spending > 0 && ongoing >= spending
		fire := 0.0
		if target > 0 {
			fire = (liquid / target) * 100
		} else if covered {
			fire = 100
		}
		achieved := covered || (target > 0 && liquid >= target)
		if achieved && metadata["fireYear"] == nil {
			metadata["fireYear"] = y
			metadata["fireAge"] = math.Floor(age)
		}
		capacity := multiply(max(0, liquid), swr) + ongoing
		coverage := 0.0
		if spending > 0 {
			coverage = 100 * capacity / spending
		}
		remainingYears := max(0, f.retirement-math.Floor(age))
		futureFactor := rates.Growth(t, remainingYears)
		future := multiply(st.balance, futureFactor)
		if cfg := in.obj("stocks").obj("settledCash"); cfg != nil {
			futureCash := projection.BrokerageCash{Balance: st.brokerageCash, AnnualReturn: cfg.f("annualReturn")}
			future = futureCash.Grow(st.balance, futureFactor, remainingYears)
		}
		coastTarget := need * (1 / swr)
		coast := 0.0
		if coastTarget > 0 {
			coast = (future / coastTarget) * 100
		} else if covered {
			coast = 100
		}
		rentIn := 0.0
		for _, entry := range cashIncomes {
			if float64(y) >= entry.f("startYear") && float64(y) <= entry.f("endYear") {
				rentIn += entry.f("monthlyAmount")
			}
		}
		rentIn += prop.Rent
		cashOut := prop.MortgagePayments + prop.Expenses
		broker, cashContrib, tax, freed, extra := 0.0, 0.0, 0.0, 0.0, 0.0
		if age < f.retirement {
			broker, _ = f.brokerage(y, age)
			tax = state.taxMonthly
			freed = prop.Freed
			extra = prop.Extra
			v, grows := forecastMonthly(cash, y, age)
			cashContrib = v
			if grows {
				cashContrib *= growth
			}
		}
		totalContrib := broker + cashContrib + tax + freed + extra
		num := forecastObject{
			"realEstateEquity":   equity,
			"stockValue":         st.balance,
			"cashValue":          cashValue,
			"speculativeValue":   specValue,
			"lifestyleGoalValue": lifeValue,
			"totalNetWorth":      total,
			"liquidNetWorth":     liquid,
			"debtBalance":        balance,
			"debtAssetValue":     debtAssets,

			"annualRetirementSpending":    spending,
			"requiredRetirementSpending":  st.requiredSpending,
			"retirementSpendingShare":     st.retiredShare,
			"requiredWorkingCareSpending": st.care.Working,
			"workingCareCashDraw":         workingCareDraw,
			"unfundedWorkingCareSpending": st.care.CashNeed - workingCareDraw,
			"annualRetirementIncome":      ongoing,
			"financialIndependenceTarget": target,
			"investmentGrowth":            st.growth,
			"recurringInvestmentDeposits": st.deposits,
			"debtPaymentRollover":         st.rollover,
			"debtExtraPayments":           settlement.DebtExtraPaid,
			"debtPayments":                settlement.DebtPaid,
			"installmentDebtArrears":      settlement.DebtArrears,
			"installmentDebtBalance":      settlement.DebtBalance,
			"installmentDebtInterest":     settlement.DebtInterest,
			"childcareCost":               childcare,
			"childcareNet":                costAfterOffsets,
			"netWorthChange":              change,
			"firePct":                     fire,
			"coastPct":                    coast,
			"portfolioIncomeCoveragePct":  coverage,
			"totalMonthlyContributions":   totalContrib,
		}
		if in.obj("stocks").obj("settledCash") != nil {
			num["brokerageCash"] = st.brokerageCash
		}
		if _, ok := in["reimbursementReceivable"]; ok {
			num["reimbursementReceivable"] = in.f("reimbursementReceivable")
		}
		if hasRestrictedEscrow {
			num["restrictedEscrow"] = restrictedEscrow
		}
		if moveTaxAfterStocks > 0 {
			num["unpaidMoveTax"] = unpaidMoveTax
		}
		if draw > 0 {
			num["retirementCashDraw"] = draw
		}
		if short := st.policyGap + (st.cashNeed - draw); short >= .005 {
			num["unfundedRetirementSpending"] = short
		}
		if separate {
			num["educationBalance"] = edu
			row["educationBalance"] = forecastMoney(edu)
		}
		row["_num"] = num
		row["contributionBreakdown"] = forecastObject{"brokerage": broker, "cash": cashContrib, "taxAdvantaged": tax, "freedMortgage": freed, "extraPrincipal": extra}
		row["realEstateEquity"] = forecastMoney(equity)
		row["stockValue"] = forecastMoney(st.balance)
		row["totalNetWorth"] = forecastMoney(total)
		row["liquidNetWorth"] = forecastMoney(liquid)
		row["futureValue"] = forecastMoney(future)
		row["futureIncome"] = forecastMoney(future * swr)
		row["monthlyCashFlow"] = forecastMoney(rentIn - cashOut)
		row["monthlyCashFlowIn"] = forecastMoney(rentIn)
		row["monthlyCashFlowOut"] = forecastMoney(cashOut)
		row["totalMonthlyContributions"] = forecastMoney(totalContrib)
		row["freedUpCashFlow"] = forecastMoney(prop.Freed)
		row["baseMonthlyContributions"] = forecastMoney(broker + cashContrib)
		row["monthlyRentalExpenses"] = forecastMoney(prop.Expenses)
		row["totalRentalCashFlow"] = forecastMoney(prop.TotalRentalCashFlow)
		if cash != nil {
			row["cashValue"] = forecastMoney(cashValue)
		}
		if len(debts) > 0 || moveTaxAfterStocks > 0 || purchases.Debt > 0 || settlement.UnpaidInsurance > 0 {
			row["debtBalance"] = forecastMoney(balance)
		}
		row["firePct"] = forecastPercent(fire)
		row["coastPct"] = forecastPercent(coast)
		row["portfolioIncomeCoveragePct"] = forecastPercent(coverage)
		if in.f("annualSalaryGrowthRate") > 0 {
			row["projectedSalary"] = forecastMoney(projectedSalary)
			row["contributionGrowthFactor"] = growth
		}
		if len(f.earners) > 0 {
			status := forecastWithdrawal(&f, state, age)
			row["earnerStatuses"] = state.statuses
			row["combinedSalary"] = forecastMoney(salary)
			row["hasPartialRetirement"] = status == "partial"
			row["isFullyRetired"] = status == "full"
			row["activeLifeEvents"] = state.events
			row["withdrawalStatus"] = status
		}
		if includeBacktesting && achieved && (monthly || m == 0) {
			fraction := 0.0
			if st.balance+cashValue > 0 {
				fraction = (cashValue + st.brokerageCash) / (st.balance + cashValue)
			}
			row["backtestingResults"] = forecastHistoryRow(ctx, history, &f, max(0, liquid), need, fraction, age, t)
		}
		if monthly || annual.Include(i, row, num) {
			rows = append(rows, row)
		}
	}
	if len(f.earners) > 0 {
		sum := forecastTaxSplit{}
		for year := 0; year < years; year++ {
			s := f.at(year).tax
			sum.Taxable += s.Taxable
			sum.Traditional += s.Traditional
			sum.Roth += s.Roth
		}
		metadata["contributionsByTreatment"] = sum
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	metadata["finalNetWorth"] = rows[len(rows)-1]["totalNetWorth"]
	return forecastObject{"success": true, "data": forecastObject{"summary": rows, "monthly": monthly, "months": months, "input": reportedInput, "metadata": metadata}}, nil
}

// DecodeMonthlyRows reads one report row at a time so a caller can cancel a
// long projection during conversion and avoid encoding the entire report twice.
func DecodeMonthlyRows[T any](ctx context.Context, report any, months int) ([]T, error) {
	var count int
	var rowAt func(int) any
	switch r := report.(type) {
	case forecastObject:
		data, _ := r["data"].(forecastObject)
		rows, _ := data["summary"].([]forecastObject)
		count = len(rows)
		rowAt = func(i int) any { return rows[i] }
	case map[string]any:
		if success, ok := r["success"].(bool); ok && !success {
			if message, ok := r["error"].(string); ok && message != "" {
				for _, path := range []string{"householdRmd.conversions", "householdBenefits.spousalHsaAllocation.firstSpouseFamilyShare", "householdBenefits.spousalHsaAllocation"} {
					if detail, found := strings.CutPrefix(message, path+": "); found {
						return nil, &validation.Error{Path: path, Message: detail}
					}
				}
				return nil, errors.New(message)
			}
		}
		data, _ := r["data"].(map[string]any)
		rows, _ := data["summary"].([]any)
		count = len(rows)
		rowAt = func(i int) any { return rows[i] }
	}
	if count != months+1 {
		return nil, fmt.Errorf("incomplete monthly forecast: received %d rows, expected %d", count, months+1)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	out := make([]T, count)
	for i := range out {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		raw, err := json.Marshal(rowAt(i))
		if err != nil {
			return nil, err
		}
		if err = json.Unmarshal(raw, &out[i]); err != nil {
			return nil, err
		}
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
