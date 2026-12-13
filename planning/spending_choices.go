package planning

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// SpendingChoicesRequest tests annual spending in today's USD. CashFloor is a
// fixed nominal USD balance at opening and every projected month end.
type SpendingChoicesRequest struct {
	Scenario         string                             `json:"scenario"`
	Months           int                                `json:"months"`
	CashFloor        USD                                `json:"cashFloor"`
	AnnualSpending   []USD                              `json:"annualSpending"`
	ObservedBaseline *RetirementSpendingBaselineRequest `json:"observedBaseline,omitempty"`
}

// SpendingLiability reports loan arrears or unpaid federal income tax, move tax,
// Marketplace premiums or Medicare premiums.
// Peak and terminal are outstanding amounts, not sums across months.
type SpendingLiability struct {
	Kind       string `json:"kind"`
	FirstMonth int    `json:"firstMonth"`
	Peak       USD    `json:"peak"`
	Terminal   USD    `json:"terminal"`
}

type SpendingChoice struct {
	AnnualSpending             USD                 `json:"annualSpending"`
	Sources                    []string            `json:"sources"`
	Feasible                   bool                `json:"feasible"`
	MinimumCash                USD                 `json:"minimumCash"`
	MinimumCashMonth           int                 `json:"minimumCashMonth"`
	FirstReserveBreachMonth    *int                `json:"firstReserveBreachMonth,omitempty"`
	TerminalCash               USD                 `json:"terminalCash"`
	TerminalNetWorth           USD                 `json:"terminalNetWorth"`
	TerminalDebt               USD                 `json:"terminalDebt"`
	RequiredRetirementSpending USD                 `json:"requiredRetirementSpending"`
	UnmetRetirementSpending    USD                 `json:"unmetRetirementSpending"`
	UnmetWorkingCareSpending   USD                 `json:"unmetWorkingCareSpending"`
	FirstUnmetRetirementMonth  *int                `json:"firstUnmetRetirementMonth,omitempty"`
	FirstUnmetWorkingCareMonth *int                `json:"firstUnmetWorkingCareMonth,omitempty"`
	UnpaidObligations          []SpendingLiability `json:"unpaidObligations"`
}

// SpendingChoicesResult identifies the highest feasible tested option only.
// An incomplete or negative-net Budget observation withholds selection while
// preserving coverage evidence and the results for explicitly supplied options.
type SpendingChoicesResult struct {
	RetirementSpendingMonths   int                               `json:"retirementSpendingMonths"`
	OverriddenSpendingStrategy *SpendingStrategy                 `json:"overriddenSpendingStrategy,omitempty"`
	Scenario                   string                            `json:"scenario"`
	Revision                   Revision                          `json:"revision"`
	Months                     int                               `json:"months"`
	CashFloor                  USD                               `json:"cashFloor"`
	OpeningCash                USD                               `json:"openingCash"`
	PlannedAnnualSpending      *USD                              `json:"plannedAnnualSpending,omitempty"`
	ObservedBaseline           *RetirementSpendingBaselineResult `json:"observedBaseline,omitempty"`
	Status                     string                            `json:"status"`
	HighestFeasible            *USD                              `json:"highestFeasible,omitempty"`
	Choices                    []SpendingChoice                  `json:"choices"`
	Timing                     string                            `json:"timing"`
	Interpretation             string                            `json:"interpretation"`
}

type spendingChoicesSnapshot struct {
	invest.ForecastInputs
	observed *RetirementSpendingBaselineResult
}

// CompareRetirementSpending freezes the effective saved scenario, its market
// data and any selected Budget evidence in one read transaction. Each option
// receives a fresh projection; the saved plan and its ledgers are never edited.
func (h *Household) CompareRetirementSpending(ctx context.Context, q SpendingChoicesRequest) (SpendingChoicesResult, error) {
	var empty SpendingChoicesResult
	if err := validScenarioID(q.Scenario); err != nil {
		return empty, contractjson.At("scenario", err)
	}
	if err := validateMonths(q.Months); err != nil {
		return empty, err
	}
	if q.CashFloor.cents < 0 {
		return empty, contractjson.At("cashFloor", errors.New("use a nonnegative cash reserve"))
	}
	if len(q.AnnualSpending) < 1 || len(q.AnnualSpending) > 32 {
		return empty, contractjson.At("annualSpending", errors.New("supply between 1 and 32 annual spending amounts"))
	}
	sources := make(map[int64][]string, len(q.AnnualSpending)+1)
	for i, amount := range q.AnnualSpending {
		if amount.cents < 0 || amount.cents >= 100*(1<<46) {
			return empty, contractjson.At("annualSpending", contractjson.At(strconv.Itoa(i), errors.New("use a nonnegative annual amount below the forecast's exact-cent limit")))
		}
		sources[amount.cents] = []string{"explicit"}
	}
	var selection spendingBaselineSelection
	if q.ObservedBaseline != nil {
		var err error
		selection, err = selectSpendingBaseline(*q.ObservedBaseline)
		if err != nil {
			return empty, contractjson.At("observedBaseline", err)
		}
	}
	asOf := time.Now().UTC()
	snapshot, err := transaction(ctx, h.db.View, func(tx household.Reader) (spendingChoicesSnapshot, error) {
		s, err := invest.ScenarioInputs(tx, h.path, q.Scenario, asOf, nil)
		if err != nil {
			return spendingChoicesSnapshot{}, err
		}
		s.History.AsOf = asOf
		out := spendingChoicesSnapshot{ForecastInputs: s}
		if q.ObservedBaseline != nil {
			observed, err := selection.read(ctx, tx)
			if err != nil {
				return out, contractjson.At("observedBaseline", err)
			}
			out.observed = &observed
		}
		return out, nil
	})
	if err != nil {
		return empty, err
	}
	plan, err := decodeStoredPlan(snapshot.Scenario.Input)
	if err != nil {
		return empty, err
	}
	result := SpendingChoicesResult{Scenario: q.Scenario, Revision: RevisionFromInt64(snapshot.Scenario.Revision), Months: q.Months, CashFloor: q.CashFloor, PlannedAnnualSpending: plan.DesiredAnnualSpend, ObservedBaseline: snapshot.observed, Status: "none_feasible", OverriddenSpendingStrategy: plan.SpendingStrategy,
		Timing:         "Month 0 is opening cash; months 1 through the selected horizon are month-end cash after modeled postings. The nominal cash floor includes equality.",
		Interpretation: "Highest feasible among the tested annual spending amounts under these household assumptions and this horizon. Feasibility tests the cash floor, modeled retirement and working-care spending, loan arrears, and unpaid federal income tax, move tax and health premiums. Required distribution deadlines and success probabilities require separate review."}
	if b := snapshot.observed; b != nil && b.DesiredAnnualSpend != nil {
		n := b.DesiredAnnualSpend.cents
		sources[n] = append(sources[n], "observed_budget")
	}
	amounts := make([]int64, 0, len(sources))
	for n := range sources {
		amounts = append(amounts, n)
	}
	slices.Sort(amounts)
	for _, n := range amounts {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		amount := USDFromCents(n)
		option := plan
		option.SpendingStrategy = nil
		option.DesiredAnnualSpend = &amount
		raw, err := option.engineDocument()
		if err != nil {
			return empty, fmt.Errorf("annual spending %s: %w", amount, err)
		}
		evidence := choiceMonthEvidence{moveTax: make([]USD, 0, q.Months+1)}
		rows, err := projectMonthly(ctx, raw, q.Months, snapshot.History, evidence.observe)
		if err != nil {
			return empty, fmt.Errorf("annual spending %s: %w", amount, err)
		}
		if evidence.retirementMonths == 0 {
			return empty, contractjson.At("months", errors.New("extend the horizon to include a month when a household member has a positive retired spending share"))
		}
		result.RetirementSpendingMonths = evidence.retirementMonths
		choice, err := summarizeSpendingChoice(rows, q.CashFloor, evidence.moveTax)
		if err != nil {
			return empty, err
		}
		choice.AnnualSpending, choice.Sources = amount, sources[n]
		result.Choices = append(result.Choices, choice)
		result.OpeningCash = rows[0].Cash
		if choice.Feasible {
			result.HighestFeasible = &amount
			result.Status = "complete"
		}
	}
	if b := snapshot.observed; b != nil && b.DesiredAnnualSpend == nil {
		result.HighestFeasible = nil
		result.Status = "incomplete_baseline"
	}
	return result, nil
}

// These two raw row values are already calculated in the monthly settlement.
type choiceMonthEvidence struct {
	retirementMonths int
	moveTax          []USD
}

func (e *choiceMonthEvidence) observe(row forecastReportRow) error {
	share := row.Numeric["retirementSpendingShare"]
	if share == nil {
		return errors.New("missing retired spending share")
	}
	if *share > 0 {
		e.retirementMonths++
	}
	var tax USD
	if n := row.Numeric["unpaidMoveTax"]; n != nil {
		amount, err := projectedUSD(*n)
		if err != nil {
			return err
		}
		tax = amount
	}
	e.moveTax = append(e.moveTax, tax)
	return nil
}

func summarizeSpendingChoice(rows []MonthBalance, floor USD, moveTax []USD) (SpendingChoice, error) {
	summary, err := SummarizeForecast(rows)
	if err != nil {
		return SpendingChoice{}, err
	}
	last := rows[len(rows)-1]
	c := SpendingChoice{MinimumCash: rows[0].Cash, TerminalCash: last.Cash, TerminalNetWorth: last.NetWorth, TerminalDebt: last.DebtBalance,
		RequiredRetirementSpending: summary.RetirementSpending.Required, UnmetRetirementSpending: summary.RetirementSpending.Unmet, FirstUnmetRetirementMonth: summary.FirstShortfallMonth,
		UnmetWorkingCareSpending: summary.WorkingCareSpending.Unmet, FirstUnmetWorkingCareMonth: summary.FirstWorkingCareShortfallMonth, UnpaidObligations: []SpendingLiability{}}
	if a := summary.LoanArrears; a.FirstPastDueMonth != nil {
		c.UnpaidObligations = append(c.UnpaidObligations, SpendingLiability{"loan_arrears", *a.FirstPastDueMonth, a.Peak, a.Closing})
	}
	unpaid := map[string]SpendingLiability{}
	for i, row := range rows {
		if row.Cash.cents < c.MinimumCash.cents {
			c.MinimumCash = row.Cash
			c.MinimumCashMonth = i
		}
		if row.Cash.cents < floor.cents && c.FirstReserveBreachMonth == nil {
			c.FirstReserveBreachMonth = &i
		}
		observe := func(kind string, amount USD) {
			if amount.cents <= 0 {
				return
			}
			v, seen := unpaid[kind]
			if !seen {
				v = SpendingLiability{Kind: kind, FirstMonth: i}
			}
			v.Peak.cents = max(v.Peak.cents, amount.cents)
			if i == last.Month {
				v.Terminal = amount
			}
			unpaid[kind] = v
		}
		observe("unpaid_move_tax", moveTax[i])
		if m := row.MedicarePremiums; m != nil {
			observe("medicare_premiums", m.Unpaid)
		}
		if m := row.MarketplacePremiums; m != nil {
			observe("marketplace_premiums", m.Unpaid)
		}
		if r := row.RMD; r != nil && r.IncomeTax != nil {
			observe("federal_income_tax", r.IncomeTax.UnpaidBalance)
		}
	}
	for _, kind := range []string{"federal_income_tax", "unpaid_move_tax", "marketplace_premiums", "medicare_premiums"} {
		if v, ok := unpaid[kind]; ok {
			c.UnpaidObligations = append(c.UnpaidObligations, v)
		}
	}
	c.Feasible = c.FirstReserveBreachMonth == nil && c.UnmetRetirementSpending.cents == 0 && c.UnmetWorkingCareSpending.cents == 0 && len(c.UnpaidObligations) == 0
	return c, nil
}
