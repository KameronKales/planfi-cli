package planning

import (
	"context"
	"encoding/json"
	"fmt"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// DecisionComparison evaluates each plan over its own configured horizon.
// Optional fields are omitted when the metric does not apply.
type DecisionComparison struct {
	Baseline    DecisionReport     `json:"baseline"`
	Alternative DecisionReport     `json:"alternative"`
	Difference  DecisionDifference `json:"alternativeMinusBaseline"`
}
type DecisionDifference struct {
	MinimumLiquidNetWorth              USD      `json:"minimumLiquidNetWorth"`
	FirstShortfallMonthsLater          *int     `json:"firstShortfallMonthsLater,omitempty"`
	RetirementCoveragePercentagePoints *float64 `json:"retirementCoveragePercentagePoints,omitempty"`
	HistoricalFundingPercentagePoints  *float64 `json:"historicalFundingPercentagePoints,omitempty"`
}
type DecisionReport struct {
	MissingSurvivorElection bool               `json:"missingSurvivorElection,omitempty"`
	LoanArrears             LoanArrears        `json:"loanArrears"`
	HorizonMonths           int                `json:"horizonMonths"`
	FirstSpendingShortfall  *DecisionPoint     `json:"firstSpendingShortfall,omitempty"`
	MinimumLiquidity        DecisionPoint      `json:"minimumLiquidity"`
	RetirementGoal          *RetirementGoal    `json:"retirementGoal,omitempty"`
	OtherGoals              []DecisionGoal     `json:"otherGoals"`
	Historical              *HistoricalFunding `json:"historical,omitempty"`
	HistoricalUnavailable   string             `json:"historicalUnavailable,omitempty"`
	SmallestTestedChange    *SpendingChange    `json:"smallestTestedChange,omitempty"`
}
type DecisionPoint struct {
	Month  int     `json:"month"`
	Age    float64 `json:"age"`
	Amount USD     `json:"amount"`
}
type RetirementGoal struct {
	FullRetirementMonth       int      `json:"fullRetirementMonth"`
	AnnualSpending            USD      `json:"annualSpending"`
	AnnualRecurringIncome     USD      `json:"annualRecurringIncome"`
	AnnualCapacity            USD      `json:"annualCapacity"`
	AdditionalLiquidForTarget USD      `json:"additionalLiquidForTarget"`
	CoveragePercent           *float64 `json:"coveragePercent,omitempty"`
	FullyFundedMonths         int      `json:"fullyFundedMonths"`
	RetirementMonths          int      `json:"retirementMonths"`
}
type DecisionGoal struct {
	Name                     string `json:"name"`
	Kind                     string `json:"kind"`
	Status                   string `json:"status"`
	Basis                    string `json:"basis"`
	Month                    *int   `json:"month,omitempty"`
	Target                   *USD   `json:"target,omitempty"`
	Funded                   *USD   `json:"funded,omitempty"`
	PortfolioAvailableBefore *USD   `json:"portfolioAvailableBefore,omitempty"`
	PortfolioFunded          *USD   `json:"portfolioFunded,omitempty"`
	DedicatedEducation       *USD   `json:"dedicatedEducation,omitempty"`
	ChildcareOffsets         *USD   `json:"childcareOffsets,omitempty"`
	PurchasePrice            *USD   `json:"purchasePrice,omitempty"`
}
type HistoricalFunding struct {
	OpeningLiquid          USD              `json:"openingLiquid"`
	AnnualWithdrawal       USD              `json:"annualWithdrawal"`
	CashFraction           float64          `json:"cashFraction"`
	InvestedEquityFraction float64          `json:"investedEquityFraction"`
	AnnualFeeFraction      float64          `json:"annualFeeFraction"`
	RequestedMonths        int              `json:"requestedMonths"`
	FullyFundedWindows     int              `json:"fullyFundedWindows"`
	TotalWindows           int              `json:"totalWindows"`
	HardestPeriod          HistoricalWindow `json:"hardestPeriod"`
	PoorOpening            *OpeningSequence `json:"poorOpening,omitempty"`
}
type HistoricalWindow struct {
	StartMonth         string `json:"startMonth"`
	EndMonth           string `json:"endMonth"`
	FirstUnfundedMonth string `json:"firstUnfundedMonth,omitempty"`
	MonthsFunded       int    `json:"monthsFunded"`
	EndingReserve      USD    `json:"endingReserve"`
	FullyFunded        bool   `json:"fullyFunded"`
}
type OpeningSequence struct {
	OpeningMonths         int              `json:"openingMonths"`
	OpeningReturnFraction float64          `json:"openingReturnFraction"`
	MatchedMonthlyReturn  float64          `json:"matchedMonthlyReturn"`
	Historical            HistoricalWindow `json:"historical"`
	BaselineMonthsFunded  int              `json:"baselineMonthsFunded"`
	BaselineEndingReserve USD              `json:"baselineEndingReserve"`
}
type SpendingChange struct {
	Lever                  string `json:"lever"`
	Criterion              string `json:"criterion"`
	MinimumAnnualReduction USD    `json:"minimumAnnualReduction"`
	NewAnnualWithdrawal    USD    `json:"newAnnualWithdrawal"`
}

// ComparePlans uses the same deterministic, goal and historical analysis as
// Invest's decision comparison. It runs with bundled history and no household store.
func ComparePlans(ctx context.Context, baseline, alternative Plan) (DecisionComparison, error) {
	if err := ctx.Err(); err != nil {
		return DecisionComparison{}, err
	}
	var inputs [2]json.RawMessage
	var err error
	for i, p := range []*Plan{&baseline, &alternative} {
		inputs[i], err = p.engineDocument()
		if err != nil {
			return DecisionComparison{}, err
		}
	}
	history, err := invest.BundledHistory()
	if err != nil {
		return DecisionComparison{}, err
	}
	c, err := invest.CompareDecisionsContext(ctx, inputs, history)
	if err != nil {
		return DecisionComparison{}, err
	}
	if err := ctx.Err(); err != nil {
		return DecisionComparison{}, err
	}
	var conversionErr error
	// Converting money in the public report is all-or-nothing. Preserve the first
	// out-of-range result so callers never receive a plausible partial report.
	money := func(n float64) USD {
		v, err := projectedUSD(n)
		if conversionErr == nil {
			conversionErr = err
		}
		return v
	}
	optional := func(n *float64) *USD {
		if n == nil {
			return nil
		}
		m := money(*n)
		return &m
	}
	window := func(w engine.Scenario) HistoricalWindow {
		return HistoricalWindow{
			StartMonth: w.StartMonth, EndMonth: w.EndMonth, FirstUnfundedMonth: w.FirstUnfundedMonth,
			MonthsFunded: w.MonthsFunded, EndingReserve: money(w.EndingReserve), FullyFunded: w.Success,
		}
	}
	point := func(p invest.DecisionPoint) DecisionPoint { return DecisionPoint{p.Month, p.Age, money(p.AmountUSD)} }
	report := func(r invest.DecisionReport) DecisionReport {
		out := DecisionReport{MissingSurvivorElection: r.MissingSurvivorElection, HorizonMonths: r.HorizonMonths, MinimumLiquidity: point(r.MinimumLiquidity), HistoricalUnavailable: r.HistoricalUnavailable, OtherGoals: make([]DecisionGoal, 0, len(r.OtherGoals))}
		out.LoanArrears = LoanArrears{r.LoanArrears.FirstPastDueMonth, money(r.LoanArrears.PeakUSD), money(r.LoanArrears.ClosingUSD)}
		if p := r.FirstSpendingShortfall; p != nil {
			v := point(*p)
			out.FirstSpendingShortfall = &v
		}
		if g := r.RetirementGoalCoverage; g != nil {
			out.RetirementGoal = &RetirementGoal{
				FullRetirementMonth: g.RetirementMonth, AnnualSpending: money(g.AnnualSpendingUSD),
				AnnualRecurringIncome: money(g.AnnualRecurringIncomeUSD), AnnualCapacity: money(g.AnnualCapacityUSD),
				AdditionalLiquidForTarget: money(g.AdditionalLiquidForTargetUSD), CoveragePercent: g.CoveragePercent,
				FullyFundedMonths: g.FullyFundedMonths, RetirementMonths: g.RetirementMonths,
			}
		}
		for _, g := range r.OtherGoals {
			out.OtherGoals = append(out.OtherGoals, DecisionGoal{
				Name: g.Name, Kind: g.Kind, Status: g.Status, Basis: g.Basis, Month: g.Month,
				Target: optional(g.TargetUSD), Funded: optional(g.FundedUSD),
				PortfolioAvailableBefore: optional(g.PortfolioAvailableBeforeUSD), PortfolioFunded: optional(g.PortfolioFundedUSD),
				DedicatedEducation: optional(g.DedicatedEducationUSD), ChildcareOffsets: optional(g.ChildcareOffsetsUSD),
				PurchasePrice: optional(g.PurchasePriceUSD),
			})
		}
		if h := r.Historical; h != nil {
			out.Historical = &HistoricalFunding{
				OpeningLiquid: money(h.OpeningLiquidUSD), AnnualWithdrawal: money(h.AnnualWithdrawalUSD),
				CashFraction: h.CashFraction, InvestedEquityFraction: h.InvestedEquityFraction,
				AnnualFeeFraction: h.AnnualFeeFraction, RequestedMonths: h.RequestedMonths,
				FullyFundedWindows: h.FullyFundedWindows, TotalWindows: h.TotalWindows, HardestPeriod: window(h.HardestPeriod),
			}
			if e := h.PoorOpening; e != nil {
				out.Historical.PoorOpening = &OpeningSequence{e.SelectionMonths, e.OpeningReturn, e.LevelMonthlyReturn, window(e.Historical), e.BaselineMonthsFunded, money(e.BaselineEndingReserve)}
			}
		}
		if s := r.SmallestChange; s != nil {
			out.SmallestTestedChange = &SpendingChange{s.Lever, s.Goal, money(float64(s.ReductionUSD)), money(s.NewAnnualWithdrawalUSD)}
		}
		return out
	}
	d := c.Difference
	result := DecisionComparison{report(c.Baseline), report(c.Scenario), DecisionDifference{money(d.MinimumLiquidityUSD), d.FirstShortfallMonths, d.CoveragePoints, d.PassRatePoints}}
	if conversionErr != nil {
		return DecisionComparison{}, fmt.Errorf("decision report: %w", conversionErr)
	}
	if err := ctx.Err(); err != nil {
		return DecisionComparison{}, err
	}
	return result, nil
}
