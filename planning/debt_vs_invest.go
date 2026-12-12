package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math/big"
	"slices"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	debtVsInvestMaxBps = 10_000
)

var (
	debtVsInvestBpsScale    = big.NewInt(10_000)
	debtVsInvestHalfBps     = big.NewInt(5_000)
	debtVsInvestYearBps     = big.NewInt(120_000)
	debtVsInvestHalfYearBps = big.NewInt(60_000)
)

var debtVsInvestExclusions = []string{
	"state_tax",
	"amt",
	"niit",
	"short_term_gains",
	"annual_dividend_tax_drag",
}

// DebtVsInvestStatus describes whether a debt-vs-invest comparison completed
// across a finite baseline debt-free horizon or stopped because minimums alone
// cannot retire the selected loans.
type DebtVsInvestStatus string

const (
	DebtVsInvestComplete            DebtVsInvestStatus = "complete"
	DebtVsInvestInsufficientPayment DebtVsInvestStatus = "insufficient_payment"
	DebtVsInvestHorizonExceeded     DebtVsInvestStatus = "horizon_exceeded"
)

// DebtVsInvestWinner identifies which path produced the higher after-tax net
// worth at the baseline debt-free horizon.
type DebtVsInvestWinner string

const (
	DebtVsInvestWinnerPayDebtFirst DebtVsInvestWinner = "pay_debt_first"
	DebtVsInvestWinnerInvestExtra  DebtVsInvestWinner = "invest_extra"
	DebtVsInvestWinnerTie          DebtVsInvestWinner = "tie"
)

// CompareDebtVsInvestRequest compares paying extra cash toward debt first
// (after-tax avalanche, then investing the freed monthly budget through the
// baseline debt-free horizon) against paying contractual minimums and
// investing extra cash and freed minimums immediately.
type CompareDebtVsInvestRequest struct {
	AsOf                    string                   `json:"asOf"`
	ExtraMonthlyPayment     USD                      `json:"extraMonthlyPayment"`
	ExpectedAnnualReturnBps int                      `json:"expectedAnnualReturnBps"`
	CapitalGainsTaxRateBps  int                      `json:"capitalGainsTaxRateBps"`
	SavedLoans              []SavedDebtVsInvestLoan  `json:"savedLoans,omitempty"`
	InlineLoans             []InlineDebtVsInvestLoan `json:"inlineLoans,omitempty"`
}

// SavedDebtVsInvestLoan references an active saved lender loan and supplies
// its fixed nominal APR, monthly minimum principal-and-interest payment, and
// optional federal marginal tax rate applied to deductible loan interest.
type SavedDebtVsInvestLoan struct {
	LoanID                      string  `json:"loanId"`
	APR                         float64 `json:"apr"` // allow-float64: fixed nominal annual rate fraction in [0,1] at 0.000001 increments
	MinPayment                  USD     `json:"minPayment"`
	MarginalTaxDeductionRateBps int     `json:"marginalTaxDeductionRateBps,omitempty"`
}

// InlineDebtVsInvestLoan supplies a standalone liability balance, fixed nominal
// APR, monthly minimum payment, and optional federal marginal tax rate applied
// to deductible loan interest without reading household storage.
type InlineDebtVsInvestLoan struct {
	ID                          string  `json:"id"`
	Balance                     USD     `json:"balance"`
	APR                         float64 `json:"apr"` // allow-float64: fixed nominal annual rate fraction in [0,1] at 0.000001 increments
	MinPayment                  USD     `json:"minPayment"`
	MarginalTaxDeductionRateBps int     `json:"marginalTaxDeductionRateBps,omitempty"`
}

// DebtVsInvestPathResult summarizes one strategy path (pay_debt_first or
// invest_extra) evaluated at the common baseline debt-free horizon.
type DebtVsInvestPathResult struct {
	MonthsToDebtFree         int    `json:"monthsToDebtFree"`
	DebtFreeMonth            string `json:"debtFreeMonth"`
	TotalInterestPaid        USD    `json:"totalInterestPaid"`
	TotalInterestTaxSavings  USD    `json:"totalInterestTaxSavings"`
	NetInterestCost          USD    `json:"netInterestCost"`
	TotalInvested            USD    `json:"totalInvested"`
	EndingInvestmentGross    USD    `json:"endingInvestmentGross"`
	EndingUnrealizedGain     USD    `json:"endingUnrealizedGain"`
	CapitalGainsTax          USD    `json:"capitalGainsTax"`
	EndingInvestmentAfterTax USD    `json:"endingInvestmentAfterTax"`
	EndingDebtBalance        USD    `json:"endingDebtBalance"`
	EndingNetWorth           USD    `json:"endingNetWorth"`
}

// CompareDebtVsInvestReport compares paying extra cash toward debt first
// against investing extra cash immediately at the baseline debt-free horizon.
// NetWorthDelta equals PayDebtFirst.EndingNetWorth minus
// InvestExtra.EndingNetWorth (positive favors pay_debt_first, negative favors
// invest_extra).
type CompareDebtVsInvestReport struct {
	AsOf                    string                  `json:"asOf"`
	Status                  DebtVsInvestStatus      `json:"status"`
	MonthlyBudget           USD                     `json:"monthlyBudget"`
	ExpectedAnnualReturnBps int                     `json:"expectedAnnualReturnBps"`
	CapitalGainsTaxRateBps  int                     `json:"capitalGainsTaxRateBps"`
	HorizonMonths           *int                    `json:"horizonMonths"`
	HorizonMonth            *string                 `json:"horizonMonth"`
	MonthsSimulated         int                     `json:"monthsSimulated"`
	Winner                  *DebtVsInvestWinner     `json:"winner"`
	NetWorthDelta           *USD                    `json:"netWorthDelta"`
	PayDebtFirst            *DebtVsInvestPathResult `json:"payDebtFirst"`
	InvestExtra             *DebtVsInvestPathResult `json:"investExtra"`
	RemainingLoanIDs        []string                `json:"remainingLoanIds"`
	Exclusions              []string                `json:"exclusions"`
}

func (q *CompareDebtVsInvestRequest) UnmarshalJSON(raw []byte) error {
	var w struct {
		AsOf                    string                   `json:"asOf"`
		ExtraMonthlyPayment     *USD                     `json:"extraMonthlyPayment"`
		ExpectedAnnualReturnBps *int                     `json:"expectedAnnualReturnBps"`
		CapitalGainsTaxRateBps  *int                     `json:"capitalGainsTaxRateBps"`
		SavedLoans              []SavedDebtVsInvestLoan  `json:"savedLoans,omitempty"`
		InlineLoans             []InlineDebtVsInvestLoan `json:"inlineLoans,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.ExtraMonthlyPayment == nil {
		return contractjson.At("extraMonthlyPayment", errors.New("extraMonthlyPayment is required"))
	}
	if w.ExpectedAnnualReturnBps == nil {
		return contractjson.At("expectedAnnualReturnBps", errors.New("expectedAnnualReturnBps is required"))
	}
	if w.CapitalGainsTaxRateBps == nil {
		return contractjson.At("capitalGainsTaxRateBps", errors.New("capitalGainsTaxRateBps is required"))
	}
	*q = CompareDebtVsInvestRequest{
		AsOf:                    w.AsOf,
		ExtraMonthlyPayment:     *w.ExtraMonthlyPayment,
		ExpectedAnnualReturnBps: *w.ExpectedAnnualReturnBps,
		CapitalGainsTaxRateBps:  *w.CapitalGainsTaxRateBps,
		SavedLoans:              w.SavedLoans,
		InlineLoans:             w.InlineLoans,
	}
	return nil
}

func (s *SavedDebtVsInvestLoan) UnmarshalJSON(raw []byte) error {
	var w struct {
		LoanID                      string             `json:"loanId"`
		APR                         *wireDebtPayoffAPR `json:"apr"`
		MinPayment                  *USD               `json:"minPayment"`
		MarginalTaxDeductionRateBps int                `json:"marginalTaxDeductionRateBps,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.APR == nil {
		return contractjson.At("apr", errors.New("apr is required"))
	}
	if w.MinPayment == nil {
		return contractjson.At("minPayment", errors.New("minPayment is required"))
	}
	*s = SavedDebtVsInvestLoan{
		LoanID:                      w.LoanID,
		APR:                         float64(*w.APR),
		MinPayment:                  *w.MinPayment,
		MarginalTaxDeductionRateBps: w.MarginalTaxDeductionRateBps,
	}
	return nil
}

func (l *InlineDebtVsInvestLoan) UnmarshalJSON(raw []byte) error {
	var w struct {
		ID                          string             `json:"id"`
		Balance                     *USD               `json:"balance"`
		APR                         *wireDebtPayoffAPR `json:"apr"`
		MinPayment                  *USD               `json:"minPayment"`
		MarginalTaxDeductionRateBps int                `json:"marginalTaxDeductionRateBps,omitempty"`
	}
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.Balance == nil {
		return contractjson.At("balance", errors.New("balance is required"))
	}
	if w.APR == nil {
		return contractjson.At("apr", errors.New("apr is required"))
	}
	if w.MinPayment == nil {
		return contractjson.At("minPayment", errors.New("minPayment is required"))
	}
	*l = InlineDebtVsInvestLoan{
		ID:                          w.ID,
		Balance:                     *w.Balance,
		APR:                         float64(*w.APR),
		MinPayment:                  *w.MinPayment,
		MarginalTaxDeductionRateBps: w.MarginalTaxDeductionRateBps,
	}
	return nil
}

type debtVsInvestLoanInput struct {
	id             string
	balanceCents   int64
	rateMillionths int64
	minPayCents    int64
	deductionBps   int
}

type validatedDebtVsInvestInputs struct {
	asOfYear   int
	asOfMonth  int
	extraCents int64
	returnBps  int
	ltcgTaxBps int
	saved      []debtVsInvestLoanInput
	inline     []debtVsInvestLoanInput
}

func validateCompareDebtVsInvestRequest(q CompareDebtVsInvestRequest, allowSaved bool) (validatedDebtVsInvestInputs, error) {
	var out validatedDebtVsInvestInputs
	if !validBankDate(q.AsOf) {
		return out, contractjson.At("asOf", errors.New("supply a valid calendar date as YYYY-MM-DD"))
	}
	d, _ := time.Parse(time.DateOnly, q.AsOf)
	out.asOfYear, out.asOfMonth = d.Year(), int(d.Month())
	if q.ExtraMonthlyPayment.Cents() < 0 {
		return out, contractjson.At("extraMonthlyPayment", errors.New("extraMonthlyPayment must be nonnegative"))
	}
	out.extraCents = q.ExtraMonthlyPayment.Cents()
	if q.ExpectedAnnualReturnBps < 0 || q.ExpectedAnnualReturnBps > debtVsInvestMaxBps {
		return out, contractjson.At("expectedAnnualReturnBps", errors.New("expectedAnnualReturnBps must be between 0 and 10000 inclusive"))
	}
	out.returnBps = q.ExpectedAnnualReturnBps
	if q.CapitalGainsTaxRateBps < 0 || q.CapitalGainsTaxRateBps > debtVsInvestMaxBps {
		return out, contractjson.At("capitalGainsTaxRateBps", errors.New("capitalGainsTaxRateBps must be between 0 and 10000 inclusive"))
	}
	out.ltcgTaxBps = q.CapitalGainsTaxRateBps
	if !allowSaved && len(q.SavedLoans) > 0 {
		return out, contractjson.At("savedLoans", errors.New("saved loans require a household; use Household.CompareDebtVsInvest or supply inlineLoans"))
	}
	if len(q.SavedLoans) == 0 && len(q.InlineLoans) == 0 {
		return out, contractjson.Invalid(errors.New("select at least one saved or inline loan"))
	}

	seen := make(map[string]bool, len(q.SavedLoans)+len(q.InlineLoans))
	out.saved = make([]debtVsInvestLoanInput, 0, len(q.SavedLoans))
	for i, row := range q.SavedLoans {
		if !budget.ValidEnvelopeID(row.LoanID) {
			return out, atItem("savedLoans", i, contractjson.At("loanId", errors.New("supply a lowercase loan ID")))
		}
		if seen[row.LoanID] {
			return out, atItem("savedLoans", i, contractjson.At("loanId", fmt.Errorf("duplicate loan ID %q", row.LoanID)))
		}
		seen[row.LoanID] = true
		rate, err := aprToMillionths(row.APR)
		if err != nil {
			return out, atItem("savedLoans", i, contractjson.At("apr", err))
		}
		if row.MinPayment.Cents() < 0 {
			return out, atItem("savedLoans", i, contractjson.At("minPayment", errors.New("minPayment must be nonnegative")))
		}
		if row.MarginalTaxDeductionRateBps < 0 || row.MarginalTaxDeductionRateBps > debtVsInvestMaxBps {
			return out, atItem("savedLoans", i, contractjson.At("marginalTaxDeductionRateBps", errors.New("marginalTaxDeductionRateBps must be between 0 and 10000 inclusive")))
		}
		out.saved = append(out.saved, debtVsInvestLoanInput{
			id:             row.LoanID,
			rateMillionths: rate,
			minPayCents:    row.MinPayment.Cents(),
			deductionBps:   row.MarginalTaxDeductionRateBps,
		})
	}
	out.inline = make([]debtVsInvestLoanInput, 0, len(q.InlineLoans))
	for i, row := range q.InlineLoans {
		if !budget.ValidEnvelopeID(row.ID) {
			return out, atItem("inlineLoans", i, contractjson.At("id", errors.New("supply a lowercase loan ID")))
		}
		if seen[row.ID] {
			return out, atItem("inlineLoans", i, contractjson.At("id", fmt.Errorf("duplicate loan ID %q", row.ID)))
		}
		seen[row.ID] = true
		if row.Balance.Cents() <= 0 {
			return out, atItem("inlineLoans", i, contractjson.At("balance", errors.New("balance must be positive")))
		}
		rate, err := aprToMillionths(row.APR)
		if err != nil {
			return out, atItem("inlineLoans", i, contractjson.At("apr", err))
		}
		if row.MinPayment.Cents() < 0 {
			return out, atItem("inlineLoans", i, contractjson.At("minPayment", errors.New("minPayment must be nonnegative")))
		}
		if row.MarginalTaxDeductionRateBps < 0 || row.MarginalTaxDeductionRateBps > debtVsInvestMaxBps {
			return out, atItem("inlineLoans", i, contractjson.At("marginalTaxDeductionRateBps", errors.New("marginalTaxDeductionRateBps must be between 0 and 10000 inclusive")))
		}
		out.inline = append(out.inline, debtVsInvestLoanInput{
			id:             row.ID,
			balanceCents:   row.Balance.Cents(),
			rateMillionths: rate,
			minPayCents:    row.MinPayment.Cents(),
			deductionBps:   row.MarginalTaxDeductionRateBps,
		})
	}
	return out, nil
}

// CompareDebtVsInvest compares paying extra cash toward debt first against
// investing extra cash immediately on inline loan inputs without opening a
// household store.
func CompareDebtVsInvest(ctx context.Context, q CompareDebtVsInvestRequest) (CompareDebtVsInvestReport, error) {
	if err := ctx.Err(); err != nil {
		return CompareDebtVsInvestReport{}, err
	}
	in, err := validateCompareDebtVsInvestRequest(q, false)
	if err != nil {
		return CompareDebtVsInvestReport{}, err
	}
	return runDebtVsInvestComparison(ctx, q.AsOf, in, in.inline)
}

// CompareDebtVsInvest resolves selected active saved lender loans at the
// inclusive close of AsOf in one read transaction and compares paying extra
// cash toward debt first against investing extra cash immediately across saved
// and inline loans.
func (h *Household) CompareDebtVsInvest(ctx context.Context, q CompareDebtVsInvestRequest) (CompareDebtVsInvestReport, error) {
	if err := ctx.Err(); err != nil {
		return CompareDebtVsInvestReport{}, err
	}
	in, err := validateCompareDebtVsInvestRequest(q, true)
	if err != nil {
		return CompareDebtVsInvestReport{}, err
	}
	loans := make([]debtVsInvestLoanInput, 0, len(in.saved)+len(in.inline))
	if len(in.saved) > 0 {
		resolved, err := transaction(ctx, h.db.View, func(tx household.Reader) ([]debtVsInvestLoanInput, error) {
			p, err := budget.Records(ctx, tx)
			if err != nil {
				return nil, err
			}
			return resolveSavedDebtVsInvestLoans(p, q.AsOf, in.saved)
		})
		if err != nil {
			return CompareDebtVsInvestReport{}, err
		}
		loans = append(loans, resolved...)
	}
	loans = append(loans, in.inline...)
	return runDebtVsInvestComparison(ctx, q.AsOf, in, loans)
}

func resolveSavedDebtVsInvestLoans(p budget.Plan, asOf string, saved []debtVsInvestLoanInput) ([]debtVsInvestLoanInput, error) {
	base := make([]payoffLoanInput, len(saved))
	for i, s := range saved {
		base[i] = payoffLoanInput{
			id:             s.id,
			hasAPR:         true,
			rateMillionths: s.rateMillionths,
			hasMinPay:      true,
			minPayCents:    s.minPayCents,
		}
	}
	resolved, err := resolveSavedDebtPayoffLoans(p, asOf, base)
	if err != nil {
		return nil, err
	}
	out := make([]debtVsInvestLoanInput, len(saved))
	for i, s := range saved {
		s.balanceCents = resolved[i].balanceCents
		out[i] = s
	}
	return out, nil
}

func runDebtVsInvestComparison(ctx context.Context, asOf string, in validatedDebtVsInvestInputs, loans []debtVsInvestLoanInput) (CompareDebtVsInvestReport, error) {
	pool := in.extraCents
	var err error
	baseInputs := make([]payoffLoanInput, len(loans))
	for i, l := range loans {
		pool, err = checkedAddNonnegInt64(pool, l.minPayCents)
		if err != nil {
			return CompareDebtVsInvestReport{}, err
		}
		baseInputs[i] = payoffLoanInput{
			id:             l.id,
			balanceCents:   l.balanceCents,
			hasAPR:         true,
			rateMillionths: l.rateMillionths,
			hasMinPay:      true,
			minPayCents:    l.minPayCents,
		}
	}

	baseline, err := simulateDebtPayoff(ctx, in.asOfYear, in.asOfMonth, pool, baseInputs, strategyBaseline, payoffSimulationOptions{})
	if err != nil {
		return CompareDebtVsInvestReport{}, err
	}
	if baseline.Status != DebtPayoffPaidOff {
		status := DebtVsInvestInsufficientPayment
		if baseline.Status == DebtPayoffHorizonExceeded {
			status = DebtVsInvestHorizonExceeded
		}
		return CompareDebtVsInvestReport{
			AsOf:                    asOf,
			Status:                  status,
			MonthlyBudget:           USDFromCents(pool),
			ExpectedAnnualReturnBps: in.returnBps,
			CapitalGainsTaxRateBps:  in.ltcgTaxBps,
			MonthsSimulated:         baseline.MonthsSimulated,
			RemainingLoanIDs:        baseline.RemainingLoanIDs,
			Exclusions:              slices.Clone(debtVsInvestExclusions),
		}, nil
	}

	horizon := *baseline.MonthsToDebtFree
	horizonMonth := *baseline.DebtFreeMonth

	payDebtFirst, err := simulateDebtVsInvestPath(ctx, in.asOfYear, in.asOfMonth, horizon, pool, in.returnBps, in.ltcgTaxBps, loans, true)
	if err != nil {
		return CompareDebtVsInvestReport{}, err
	}
	investExtra, err := simulateDebtVsInvestPath(ctx, in.asOfYear, in.asOfMonth, horizon, pool, in.returnBps, in.ltcgTaxBps, loans, false)
	if err != nil {
		return CompareDebtVsInvestReport{}, err
	}

	delta, err := moneyDifference(payDebtFirst.EndingNetWorth, investExtra.EndingNetWorth)
	if err != nil {
		return CompareDebtVsInvestReport{}, err
	}
	winner := DebtVsInvestWinnerTie
	if delta.Cents() > 0 {
		winner = DebtVsInvestWinnerPayDebtFirst
	} else if delta.Cents() < 0 {
		winner = DebtVsInvestWinnerInvestExtra
	}

	return CompareDebtVsInvestReport{
		AsOf:                    asOf,
		Status:                  DebtVsInvestComplete,
		MonthlyBudget:           USDFromCents(pool),
		ExpectedAnnualReturnBps: in.returnBps,
		CapitalGainsTaxRateBps:  in.ltcgTaxBps,
		HorizonMonths:           &horizon,
		HorizonMonth:            &horizonMonth,
		MonthsSimulated:         horizon,
		Winner:                  &winner,
		NetWorthDelta:           &delta,
		PayDebtFirst:            &payDebtFirst,
		InvestExtra:             &investExtra,
		RemainingLoanIDs:        []string{},
		Exclusions:              slices.Clone(debtVsInvestExclusions),
	}, nil
}

type debtVsInvestLoanState struct {
	id             string
	balance        int64
	rateMillionths int64
	minPay         int64
	deductionBps   int
	effectiveRate  int64 // rateMillionths * (10000 - deductionBps)
	interest       int64
	due            int64
	cappedMin      int64
	rem            int64
}

func simulateDebtVsInvestPath(
	ctx context.Context,
	asOfYear, asOfMonth, horizon int,
	pool int64,
	returnBps, ltcgTaxBps int,
	inputs []debtVsInvestLoanInput,
	avalancheExtra bool,
) (DebtVsInvestPathResult, error) {
	state := make([]debtVsInvestLoanState, len(inputs))
	for i, in := range inputs {
		state[i] = debtVsInvestLoanState{
			id:             in.id,
			balance:        in.balanceCents,
			rateMillionths: in.rateMillionths,
			minPay:         in.minPayCents,
			deductionBps:   in.deductionBps,
			effectiveRate:  in.rateMillionths * int64(debtVsInvestMaxBps-in.deductionBps),
		}
	}

	active := make([]int, 0, len(state))
	live := make([]int, 0, len(state))

	var investBalance int64
	var investBasis int64
	var totalInterest int64
	var totalTaxSavings int64
	debtFreeMonth := 0

	for month := 1; month <= horizon; month++ {
		if err := ctx.Err(); err != nil {
			return DebtVsInvestPathResult{}, err
		}

		// 1. Investment return compounds on opening balance.
		gain := monthlyReturnHalfUp(investBalance, returnBps)
		var err error
		investBalance, err = checkedAddNonnegInt64(investBalance, gain)
		if err != nil {
			return DebtVsInvestPathResult{}, err
		}

		// 2. Active loans accrue monthly interest and receive payments.
		active = active[:0]
		for i := range state {
			if state[i].balance > 0 {
				active = append(active, i)
			}
		}

		var debtPaid int64
		var monthTaxSavings int64
		if len(active) > 0 {
			for _, idx := range active {
				s := &state[idx]
				s.interest = monthlyInterestHalfUp(s.balance, s.rateMillionths)
				s.due, err = checkedAddNonnegInt64(s.balance, s.interest)
				if err != nil {
					return DebtVsInvestPathResult{}, err
				}
				s.cappedMin = min(s.minPay, s.due)
				s.rem = s.due - s.cappedMin
				debtPaid, err = checkedAddNonnegInt64(debtPaid, s.cappedMin)
				if err != nil {
					return DebtVsInvestPathResult{}, err
				}
				totalInterest, err = checkedAddNonnegInt64(totalInterest, s.interest)
				if err != nil {
					return DebtVsInvestPathResult{}, err
				}
				ts := applyBpsHalfUp(s.interest, s.deductionBps)
				monthTaxSavings, err = checkedAddNonnegInt64(monthTaxSavings, ts)
				if err != nil {
					return DebtVsInvestPathResult{}, err
				}
				totalTaxSavings, err = checkedAddNonnegInt64(totalTaxSavings, ts)
				if err != nil {
					return DebtVsInvestPathResult{}, err
				}
			}

			if avalancheExtra {
				surplus := pool - debtPaid
				live = live[:0]
				for _, idx := range active {
					if state[idx].rem > 0 {
						live = append(live, idx)
					}
				}
				slices.SortFunc(live, func(a, b int) int {
					la, lb := &state[a], &state[b]
					if c := cmp.Compare(lb.effectiveRate, la.effectiveRate); c != 0 {
						return c
					}
					if c := cmp.Compare(lb.rateMillionths, la.rateMillionths); c != 0 {
						return c
					}
					if c := cmp.Compare(la.rem, lb.rem); c != 0 {
						return c
					}
					return cmp.Compare(la.id, lb.id)
				})
				for _, idx := range live {
					if surplus <= 0 {
						break
					}
					pay := min(surplus, state[idx].rem)
					state[idx].rem -= pay
					debtPaid += pay
					surplus -= pay
				}
			}

			anyRemaining := false
			for _, idx := range active {
				state[idx].balance = state[idx].rem
				if state[idx].balance > 0 {
					anyRemaining = true
				}
			}
			if !anyRemaining && debtFreeMonth == 0 {
				debtFreeMonth = month
			}
		}

		// 3. Remaining monthly budget plus deductible-interest tax savings are
		// invested at month end.
		contrib, err := checkedAddNonnegInt64(pool-debtPaid, monthTaxSavings)
		if err != nil {
			return DebtVsInvestPathResult{}, err
		}
		investBalance, err = checkedAddNonnegInt64(investBalance, contrib)
		if err != nil {
			return DebtVsInvestPathResult{}, err
		}
		investBasis, err = checkedAddNonnegInt64(investBasis, contrib)
		if err != nil {
			return DebtVsInvestPathResult{}, err
		}
	}

	var endingDebt int64
	var err error
	for i := range state {
		endingDebt, err = checkedAddNonnegInt64(endingDebt, state[i].balance)
		if err != nil {
			return DebtVsInvestPathResult{}, err
		}
	}

	unrealizedGain := max(int64(0), investBalance-investBasis)
	cgTax := applyBpsHalfUp(unrealizedGain, ltcgTaxBps)
	afterTaxInvest := investBalance - cgTax
	endingNetWorth, err := moneyDifference(USDFromCents(afterTaxInvest), USDFromCents(endingDebt))
	if err != nil {
		return DebtVsInvestPathResult{}, err
	}

	return DebtVsInvestPathResult{
		MonthsToDebtFree:         debtFreeMonth,
		DebtFreeMonth:            payoffCalendarMonth(asOfYear, asOfMonth, debtFreeMonth),
		TotalInterestPaid:        USDFromCents(totalInterest),
		TotalInterestTaxSavings:  USDFromCents(totalTaxSavings),
		NetInterestCost:          USDFromCents(totalInterest - totalTaxSavings),
		TotalInvested:            USDFromCents(investBasis),
		EndingInvestmentGross:    USDFromCents(investBalance),
		EndingUnrealizedGain:     USDFromCents(unrealizedGain),
		CapitalGainsTax:          USDFromCents(cgTax),
		EndingInvestmentAfterTax: USDFromCents(afterTaxInvest),
		EndingDebtBalance:        USDFromCents(endingDebt),
		EndingNetWorth:           endingNetWorth,
	}, nil
}

func applyBpsHalfUp(amountCents int64, bps int) int64 {
	if amountCents == 0 || bps == 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(amountCents), big.NewInt(int64(bps)))
	n.Add(n, debtVsInvestHalfBps)
	n.Quo(n, debtVsInvestBpsScale)
	return n.Int64()
}

func monthlyReturnHalfUp(balanceCents int64, annualReturnBps int) int64 {
	if balanceCents == 0 || annualReturnBps == 0 {
		return 0
	}
	n := new(big.Int).Mul(big.NewInt(balanceCents), big.NewInt(int64(annualReturnBps)))
	n.Add(n, debtVsInvestHalfYearBps)
	n.Quo(n, debtVsInvestYearBps)
	return n.Int64()
}
