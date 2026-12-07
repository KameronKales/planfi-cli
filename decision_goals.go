package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/KameronKales/planfi-cli/internal/planwire"
	"github.com/KameronKales/planfi-cli/internal/projection"
	"slices"
)

// PlannedGoalFunding identifies the evidence available for one goal. A
// scheduled purchase or portfolio deduction alone does not prove it was funded.
type PlannedGoalFunding struct {
	Name                        string   `json:"name"`
	Kind                        string   `json:"kind"`
	Month                       *int     `json:"month,omitempty"`
	TargetUSD                   *float64 `json:"target_usd,omitempty"`
	FundedUSD                   *float64 `json:"funded_usd,omitempty"`
	Status                      string   `json:"status"`
	Basis                       string   `json:"basis"`
	PortfolioAvailableBeforeUSD *float64 `json:"portfolio_available_before_usd,omitempty"`
	PortfolioFundedUSD          *float64 `json:"portfolio_funded_usd,omitempty"`
	DedicatedEducationUSD       *float64 `json:"dedicated_education_usd,omitempty"`
	ChildcareOffsetsUSD         *float64 `json:"childcare_offsets_usd,omitempty"`
	PurchasePriceUSD            *float64 `json:"purchase_price_usd,omitempty"`
}

func plannedCoverage(name, kind string, month int, target, funded float64, basis string) PlannedGoalFunding {
	amount := max(0, min(funded, target))
	status := "covered"
	if target-amount > .005 {
		status = "partially_covered"
		if amount < .005 {
			status = "uncovered"
		}
	}
	return PlannedGoalFunding{Name: name, Kind: kind, Month: &month, TargetUSD: &target, FundedUSD: &amount, Status: status, Basis: basis}
}

// ForecastWithGoalOutcomes returns the monthly projection and the evidence for each
// goal charged to its portfolio. Both outputs use the same prices and event order.
func ForecastWithGoalOutcomes(raw json.RawMessage, months int, history History) (any, []PlannedGoalFunding, error) {
	return ForecastWithGoalOutcomesContext(context.Background(), raw, months, history)
}

// ForecastWithGoalOutcomesContext allows cancellation during both forecast implementations.
func ForecastWithGoalOutcomesContext(ctx context.Context, raw json.RawMessage, months int, history History) (any, []PlannedGoalFunding, error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	numeric, err := planwire.ToEngine(raw)
	if err != nil {
		return nil, nil, err
	}
	var goals []PlannedGoalFunding
	result, err := forecast(ctx, numeric, raw, true, months, false, history, &goals, nil)
	return result, goals, err
}

// PlannedGoalOutcomes projects the complete plan horizon without historical tests.
// Use ForecastWithGoalOutcomes to supply share prices for individual holdings.
func PlannedGoalOutcomes(raw json.RawMessage) ([]PlannedGoalFunding, error) {
	numeric, err := planwire.ToEngine(raw)
	if err != nil {
		return nil, err
	}
	var goals []PlannedGoalFunding
	_, err = forecast(context.Background(), numeric, raw, false, 0, false, History{}, &goals, nil)
	return goals, err
}

func goalOutcome(e forecastGoalEvent, name, kind string, month, horizon int, education bool) PlannedGoalFunding {
	g := PlannedGoalFunding{Name: name, Kind: kind, Month: &month, TargetUSD: &e.Amount, Status: "unassessed"}
	if month > horizon {
		g.Basis = "The expense falls beyond the projection horizon."
		return g
	}
	offset := max(0, min(e.Amount, e.Amount-e.Deduction))
	if !e.observed {
		g.Basis = "The projection has no individual portfolio payment recorded for this expense."
		if e.Type == "college" && education {
			g.Basis = "The dedicated education amount is known. The projection has no individual portfolio payment recorded for the remaining tuition."
			if offset >= e.Amount {
				g = plannedCoverage(name, kind, month, e.Amount, offset, "The dedicated education account covers the entire tuition charge.")
			}
			g.DedicatedEducationUSD = &offset
		}
		return g
	}
	portfolio := min(e.available, max(0, e.Deduction))
	basis := "Brokerage dollars available when the forecast charges this goal, after prior scheduled deductions."
	funded := portfolio
	if e.Type == "college" && education {
		funded += offset
		basis = "Dedicated education account funds plus brokerage dollars available for the remaining tuition."
	} else if e.Type == "childcare" {
		funded += offset
		basis = "Modeled childcare offsets plus brokerage dollars available for the remaining childcare bill."
	}
	g = plannedCoverage(name, kind, month, e.Amount, funded, basis)
	g.PortfolioAvailableBeforeUSD = &e.available
	g.PortfolioFundedUSD = &portfolio
	if e.Type == "college" && education {
		g.DedicatedEducationUSD = &offset
	} else if e.Type == "childcare" {
		g.ChildcareOffsetsUSD = &offset
	}
	return g
}

func purchaseOutcome(g forecastObject, f projection.PurchaseFunding, horizon int) PlannedGoalFunding {
	name, kind := goalName(g, g.s("type")), g.s("type")
	price := g.f("totalCost")
	r := PlannedGoalFunding{Name: name, Kind: kind, Month: &f.Month, TargetUSD: &f.Target, PurchasePriceUSD: &price, Status: "unassessed", Basis: "The purchase falls outside the projection horizon."}
	if f.Attempted && f.Month <= horizon {
		basis := "The brokerage paid the required purchase cost in the scheduled month."
		if kind == "vehicle" || kind == "vacation_property" {
			basis = "The brokerage covered the down payment. The projected liability tracks the remaining financing."
		}
		if f.Paid+1e-8 < f.Target {
			basis = "The brokerage could not cover the required cash at closing. The purchase was skipped and its funds stayed in the portfolio."
		}
		r = plannedCoverage(name, kind, f.Month, f.Target, f.Paid, basis)
		r.PurchasePriceUSD = &price
		r.PortfolioAvailableBeforeUSD = &f.Available
		r.PortfolioFundedUSD = &f.Paid
	}
	return r
}

func summarizePlannedGoals(in forecastObject, goals *forecastGoals, horizon int) ([]PlannedGoalFunding, error) {
	f := newForecastFamily(in)
	if goals == nil {
		var err error
		goals, err = newForecastGoals(in, f.age, (horizon+11)/12)
		if err != nil {
			return nil, err
		}
	}
	out := []PlannedGoalFunding{}
	years := make([]int, 0, len(goals.byYear))
	for year := range goals.byYear {
		years = append(years, year)
	}
	slices.Sort(years)
	hasEducation := in.obj("educationAccount").b("enabled")
	var collegeTargets bool
	listed := make([]bool, len(goals.lifestyleGoals))
	for _, year := range years {
		for _, e := range goals.events(year) {
			if e.Amount <= 0 && e.Type != "purchase" {
				continue
			}
			if e.Type == "purchase" {
				i := e.LifestyleIndex
				listed[i] = true
				out = append(out, purchaseOutcome(goals.lifestyleGoals[i], goals.purchases.Funding(i), horizon))
			} else {
				out = append(out, goalOutcome(e, e.Name, e.Type, year*12, horizon, hasEducation))
			}
			if e.Type == "college" {
				collegeTargets = true
			}
		}
	}
	if hasEducation && !collegeTargets {
		out = append(out, PlannedGoalFunding{Name: "Education account", Kind: "college", Status: "unassessed", Basis: "The model supplies no upcoming positive tuition target to compare with the account."})
	}
	for i, g := range goals.lifestyleGoals {
		if listed[i] {
			continue
		}
		out = append(out, purchaseOutcome(g, goals.purchases.Funding(i), horizon))
	}
	if fund := in.obj("emergencyFund"); fund != nil {
		result, err := forecastSpecialist("emergency-fund", fund)
		if err != nil {
			return nil, fmt.Errorf("emergency reserve goal: %w", err)
		}
		target := result.f("recommendedFundCrisis")
		if target > 0 {
			out = append(out, plannedCoverage("Emergency reserve", "emergency_fund", 0, target, fund.f("currentLiquidSavings"), "Current reserve inputs against the emergency-fund calculator's crisis-spending target."))
		} else {
			out = append(out, PlannedGoalFunding{Name: "Emergency reserve", Kind: "emergency_fund", Status: "unassessed", Basis: "The emergency-fund inputs produce no positive dollar target."})
		}
	}
	return out, nil
}
