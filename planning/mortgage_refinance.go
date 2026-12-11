package planning

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// MortgagePMIQuote describes an explicit monthly mortgage insurance quote for
// either zero dollars for zero months, or a positive monthly USD premium for 1
// through the loan's contractual term.
type MortgagePMIQuote struct {
	Monthly USD `json:"monthly"`
	Months  int `json:"months"`
}

func (q *MortgagePMIQuote) UnmarshalJSON(raw []byte) error {
	type wire MortgagePMIQuote
	return contractjson.Object(raw, (*wire)(q))
}

// MortgageRefinanceRequest compares keeping an existing conventional fixed-rate
// mortgage against a quoted refinance offer through a chosen sale horizon and
// through both loans' payoffs.
type MortgageRefinanceRequest struct {
	AsOf                   string            `json:"asOf"`
	LoanID                 string            `json:"loanId,omitempty"`
	CurrentBalance         *USD              `json:"currentBalance,omitempty"`
	CurrentAnnualRate      float64           `json:"currentAnnualRate"` // allow-float64: fixed nominal annual note rate as a fraction in [0,1] on the 0.000001 grid
	CurrentRemainingMonths int               `json:"currentRemainingMonths"`
	CurrentMonthlyPI       *USD              `json:"currentMonthlyPI,omitempty"`
	NewAnnualRate          float64           `json:"newAnnualRate"` // allow-float64: fixed nominal annual note rate as a fraction in [0,1] on the 0.000001 grid
	NewTermMonths          int               `json:"newTermMonths"`
	ClosingCostMode        string            `json:"closingCostMode"`
	ClosingCosts           USD               `json:"closingCosts"`
	DiscountPoints         *USD              `json:"discountPoints,omitempty"`
	CurrentPMI             *MortgagePMIQuote `json:"currentPMI,omitempty"`
	NewPMI                 *MortgagePMIQuote `json:"newPMI,omitempty"`
	HorizonMonths          int               `json:"horizonMonths"`
	AnnualOpportunityRate  *float64          `json:"annualOpportunityRate,omitempty"` // allow-float64: effective annual investment opportunity cost discount rate as a fraction in [0,1] on the 0.000001 grid
	SpecialCircumstances   []string          `json:"specialCircumstances,omitempty"`
}

func (q *MortgageRefinanceRequest) UnmarshalJSON(raw []byte) error {
	type wire struct {
		AsOf                   string            `json:"asOf"`
		LoanID                 *string           `json:"loanId,omitempty"`
		CurrentBalance         *USD              `json:"currentBalance,omitempty"`
		CurrentAnnualRate      float64           `json:"currentAnnualRate"` // allow-float64: fixed nominal annual note rate as a fraction in [0,1] on the 0.000001 grid
		CurrentRemainingMonths int               `json:"currentRemainingMonths"`
		CurrentMonthlyPI       *USD              `json:"currentMonthlyPI,omitempty"`
		NewAnnualRate          float64           `json:"newAnnualRate"` // allow-float64: fixed nominal annual note rate as a fraction in [0,1] on the 0.000001 grid
		NewTermMonths          int               `json:"newTermMonths"`
		ClosingCostMode        string            `json:"closingCostMode"`
		ClosingCosts           USD               `json:"closingCosts"`
		DiscountPoints         *USD              `json:"discountPoints,omitempty"`
		CurrentPMI             *MortgagePMIQuote `json:"currentPMI,omitempty"`
		NewPMI                 *MortgagePMIQuote `json:"newPMI,omitempty"`
		HorizonMonths          int               `json:"horizonMonths"`
		AnnualOpportunityRate  *float64          `json:"annualOpportunityRate,omitempty"` // allow-float64: effective annual investment opportunity cost discount rate as a fraction in [0,1] on the 0.000001 grid
		SpecialCircumstances   []string          `json:"specialCircumstances,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	loanID := ""
	if w.LoanID != nil {
		if *w.LoanID == "" {
			return contractjson.At("loanId", errors.New("supply a non-empty lender loan ID"))
		}
		loanID = *w.LoanID
	}
	*q = MortgageRefinanceRequest{
		AsOf:                   w.AsOf,
		LoanID:                 loanID,
		CurrentBalance:         w.CurrentBalance,
		CurrentAnnualRate:      w.CurrentAnnualRate,
		CurrentRemainingMonths: w.CurrentRemainingMonths,
		CurrentMonthlyPI:       w.CurrentMonthlyPI,
		NewAnnualRate:          w.NewAnnualRate,
		NewTermMonths:          w.NewTermMonths,
		ClosingCostMode:        w.ClosingCostMode,
		ClosingCosts:           w.ClosingCosts,
		DiscountPoints:         w.DiscountPoints,
		CurrentPMI:             w.CurrentPMI,
		NewPMI:                 w.NewPMI,
		HorizonMonths:          w.HorizonMonths,
		AnnualOpportunityRate:  w.AnnualOpportunityRate,
		SpecialCircumstances:   w.SpecialCircumstances,
	}
	return nil
}

// MortgageRefinanceLoan summarizes one side of a completed refinance comparison.
type MortgageRefinanceLoan struct {
	OpeningPrincipal USD `json:"openingPrincipal"`
	UpfrontCashCost  USD `json:"upfrontCashCost"`
	MonthlyPI        USD `json:"monthlyPI"`
	PayoffMonth      int `json:"payoffMonth"`
	TotalInterest    USD `json:"totalInterest"`
	TotalPMI         USD `json:"totalPMI"`
	TotalCashOutlay  USD `json:"totalCashOutlay"`
}

// MortgageRefinanceSnapshot compares cumulative cash outlays, remaining balances,
// cash-flow savings, payoff-equivalent net-worth savings, and (when an
// annualOpportunityRate is supplied) discounted NPV savings at a single month.
type MortgageRefinanceSnapshot struct {
	Month                       int  `json:"month"`
	KeepCashOutlay              USD  `json:"keepCashOutlay"`
	RefinanceCashOutlay         USD  `json:"refinanceCashOutlay"`
	KeepRemainingPrincipal      USD  `json:"keepRemainingPrincipal"`
	RefinanceRemainingPrincipal USD  `json:"refinanceRemainingPrincipal"`
	CashFlowSavings             USD  `json:"cashFlowSavings"`
	NetWorthSavings             USD  `json:"netWorthSavings"`
	NPVSavings                  *USD `json:"npvSavings,omitempty"`
}

// MortgageRefinanceResult reports either a completed keep-vs-refinance comparison
// or an explicit non-complete status (no_outstanding_balance, unsupported, or
// insufficient_input) without emitting comparative savings.
type MortgageRefinanceResult struct {
	AsOf                   string                     `json:"asOf"`
	ClosingCostMode        string                     `json:"closingCostMode"`
	Status                 string                     `json:"status"`
	RecordedPrincipal      Balance                    `json:"recordedPrincipal"`
	Reasons                []string                   `json:"reasons,omitempty"`
	Missing                []string                   `json:"missing,omitempty"`
	Keep                   *MortgageRefinanceLoan     `json:"keep,omitempty"`
	Refinance              *MortgageRefinanceLoan     `json:"refinance,omitempty"`
	CashFlowBreakEvenMonth *int                       `json:"cashFlowBreakEvenMonth,omitempty"`
	NetWorthBreakEvenMonth *int                       `json:"netWorthBreakEvenMonth,omitempty"`
	NetWorthReversalMonth  *int                       `json:"netWorthReversalMonth,omitempty"`
	NPVBreakEvenMonth      *int                       `json:"npvBreakEvenMonth,omitempty"`
	NPVReversalMonth       *int                       `json:"npvReversalMonth,omitempty"`
	AtHorizon              *MortgageRefinanceSnapshot `json:"atHorizon,omitempty"`
	AtOldPayoff            *MortgageRefinanceSnapshot `json:"atOldPayoff,omitempty"`
	AtFullPayoff           *MortgageRefinanceSnapshot `json:"atFullPayoff,omitempty"`
}

// MarshalJSON ensures complete results always emit nullable break-even/reversal
// months (including JSON null), emit nullable NPV crossing months when NPV
// discounting was requested, and omit all comparative fields on non-complete
// statuses.
func (r MortgageRefinanceResult) MarshalJSON() ([]byte, error) {
	if r.Status == "complete" {
		hasNPV := (r.AtHorizon != nil && r.AtHorizon.NPVSavings != nil) ||
			(r.AtOldPayoff != nil && r.AtOldPayoff.NPVSavings != nil) ||
			(r.AtFullPayoff != nil && r.AtFullPayoff.NPVSavings != nil) ||
			r.NPVBreakEvenMonth != nil ||
			r.NPVReversalMonth != nil
		if hasNPV {
			type completeNPVWire struct {
				AsOf                   string                     `json:"asOf"`
				ClosingCostMode        string                     `json:"closingCostMode"`
				Status                 string                     `json:"status"`
				RecordedPrincipal      Balance                    `json:"recordedPrincipal"`
				Keep                   *MortgageRefinanceLoan     `json:"keep"`
				Refinance              *MortgageRefinanceLoan     `json:"refinance"`
				CashFlowBreakEvenMonth *int                       `json:"cashFlowBreakEvenMonth"`
				NetWorthBreakEvenMonth *int                       `json:"netWorthBreakEvenMonth"`
				NetWorthReversalMonth  *int                       `json:"netWorthReversalMonth"`
				NPVBreakEvenMonth      *int                       `json:"npvBreakEvenMonth"`
				NPVReversalMonth       *int                       `json:"npvReversalMonth"`
				AtHorizon              *MortgageRefinanceSnapshot `json:"atHorizon"`
				AtOldPayoff            *MortgageRefinanceSnapshot `json:"atOldPayoff"`
				AtFullPayoff           *MortgageRefinanceSnapshot `json:"atFullPayoff"`
			}
			return json.Marshal(completeNPVWire{
				AsOf:                   r.AsOf,
				ClosingCostMode:        r.ClosingCostMode,
				Status:                 r.Status,
				RecordedPrincipal:      r.RecordedPrincipal,
				Keep:                   r.Keep,
				Refinance:              r.Refinance,
				CashFlowBreakEvenMonth: r.CashFlowBreakEvenMonth,
				NetWorthBreakEvenMonth: r.NetWorthBreakEvenMonth,
				NetWorthReversalMonth:  r.NetWorthReversalMonth,
				NPVBreakEvenMonth:      r.NPVBreakEvenMonth,
				NPVReversalMonth:       r.NPVReversalMonth,
				AtHorizon:              r.AtHorizon,
				AtOldPayoff:            r.AtOldPayoff,
				AtFullPayoff:           r.AtFullPayoff,
			})
		}
		type completeWire struct {
			AsOf                   string                     `json:"asOf"`
			ClosingCostMode        string                     `json:"closingCostMode"`
			Status                 string                     `json:"status"`
			RecordedPrincipal      Balance                    `json:"recordedPrincipal"`
			Keep                   *MortgageRefinanceLoan     `json:"keep"`
			Refinance              *MortgageRefinanceLoan     `json:"refinance"`
			CashFlowBreakEvenMonth *int                       `json:"cashFlowBreakEvenMonth"`
			NetWorthBreakEvenMonth *int                       `json:"netWorthBreakEvenMonth"`
			NetWorthReversalMonth  *int                       `json:"netWorthReversalMonth"`
			AtHorizon              *MortgageRefinanceSnapshot `json:"atHorizon"`
			AtOldPayoff            *MortgageRefinanceSnapshot `json:"atOldPayoff"`
			AtFullPayoff           *MortgageRefinanceSnapshot `json:"atFullPayoff"`
		}
		return json.Marshal(completeWire{
			AsOf:                   r.AsOf,
			ClosingCostMode:        r.ClosingCostMode,
			Status:                 r.Status,
			RecordedPrincipal:      r.RecordedPrincipal,
			Keep:                   r.Keep,
			Refinance:              r.Refinance,
			CashFlowBreakEvenMonth: r.CashFlowBreakEvenMonth,
			NetWorthBreakEvenMonth: r.NetWorthBreakEvenMonth,
			NetWorthReversalMonth:  r.NetWorthReversalMonth,
			AtHorizon:              r.AtHorizon,
			AtOldPayoff:            r.AtOldPayoff,
			AtFullPayoff:           r.AtFullPayoff,
		})
	}
	type nonCompleteWire struct {
		AsOf              string   `json:"asOf"`
		ClosingCostMode   string   `json:"closingCostMode"`
		Status            string   `json:"status"`
		RecordedPrincipal Balance  `json:"recordedPrincipal"`
		Reasons           []string `json:"reasons,omitempty"`
		Missing           []string `json:"missing,omitempty"`
	}
	return json.Marshal(nonCompleteWire{
		AsOf:              r.AsOf,
		ClosingCostMode:   r.ClosingCostMode,
		Status:            r.Status,
		RecordedPrincipal: r.RecordedPrincipal,
		Reasons:           r.Reasons,
		Missing:           r.Missing,
	})
}

var mortgageRefinanceSpecialCircumstances = map[string]bool{
	"adjustable_rate":    true,
	"balloon":            true,
	"cash_out":           true,
	"fha_or_va":          true,
	"interest_only":      true,
	"opportunity_cost":   true,
	"prepayment_penalty": true,
	"tax_deduction":      true,
}

type validatedRefinance struct {
	currentRateMillionths     int64
	newRateMillionths         int64
	hasOpportunityRate        bool
	opportunityRateMillionths int64
	feeTotal                  USD
	reasons                   []string
}

func validateMortgageRefinanceRequest(q MortgageRefinanceRequest) (validatedRefinance, error) {
	var v validatedRefinance
	if !validBankDate(q.AsOf) {
		return v, contractjson.At("asOf", errors.New("supply asOf as a Gregorian date YYYY-MM-DD"))
	}
	hasLoan := q.LoanID != ""
	hasBal := q.CurrentBalance != nil
	if hasLoan == hasBal {
		return v, contractjson.Invalid(errors.New("supply exactly one principal source: either loanId or currentBalance"))
	}
	if hasBal && q.CurrentBalance.Cents() < 0 {
		return v, contractjson.At("currentBalance", errors.New("currentBalance must be nonnegative"))
	}
	var err error
	v.currentRateMillionths, err = parseRateMillionths(q.CurrentAnnualRate)
	if err != nil {
		return v, contractjson.At("currentAnnualRate", err)
	}
	if q.CurrentRemainingMonths < 1 || q.CurrentRemainingMonths > 600 {
		return v, contractjson.At("currentRemainingMonths", errors.New("currentRemainingMonths must be an integer from 1 to 600"))
	}
	if q.CurrentMonthlyPI != nil && q.CurrentMonthlyPI.Cents() <= 0 {
		return v, contractjson.At("currentMonthlyPI", errors.New("currentMonthlyPI must be positive"))
	}
	v.newRateMillionths, err = parseRateMillionths(q.NewAnnualRate)
	if err != nil {
		return v, contractjson.At("newAnnualRate", err)
	}
	if q.NewTermMonths < 1 || q.NewTermMonths > 600 {
		return v, contractjson.At("newTermMonths", errors.New("newTermMonths must be an integer from 1 to 600"))
	}
	if q.ClosingCostMode != "upfront_cash" && q.ClosingCostMode != "rolled_in" {
		return v, contractjson.At("closingCostMode", errors.New("closingCostMode must be upfront_cash or rolled_in"))
	}
	if q.ClosingCosts.Cents() < 0 {
		return v, contractjson.At("closingCosts", errors.New("closingCosts must be nonnegative"))
	}
	points := USD{}
	if q.DiscountPoints != nil {
		if q.DiscountPoints.Cents() < 0 {
			return v, contractjson.At("discountPoints", errors.New("discountPoints must be nonnegative"))
		}
		points = *q.DiscountPoints
	}
	v.feeTotal, err = addMoney(q.ClosingCosts, points)
	if err != nil {
		return v, err
	}
	if err := validatePMIQuote("currentPMI", q.CurrentPMI, q.CurrentRemainingMonths); err != nil {
		return v, err
	}
	if err := validatePMIQuote("newPMI", q.NewPMI, q.NewTermMonths); err != nil {
		return v, err
	}
	if q.HorizonMonths < 0 || q.HorizonMonths > 600 {
		return v, contractjson.At("horizonMonths", errors.New("horizonMonths must be an integer from 0 to 600"))
	}
	if q.AnnualOpportunityRate != nil {
		v.opportunityRateMillionths, err = parseRateMillionths(*q.AnnualOpportunityRate)
		if err != nil {
			return v, contractjson.At("annualOpportunityRate", errors.New("supply an effective annual opportunity rate fraction in [0, 1] on the 0.000001 grid"))
		}
		v.hasOpportunityRate = true
	}
	if len(q.SpecialCircumstances) > 0 {
		seen := make(map[string]bool, len(q.SpecialCircumstances))
		v.reasons = make([]string, 0, len(q.SpecialCircumstances))
		for i, token := range q.SpecialCircumstances {
			if !mortgageRefinanceSpecialCircumstances[token] {
				return v, contractjson.At("specialCircumstances", contractjson.At(strconv.Itoa(i), fmt.Errorf("unknown special circumstance %q", token)))
			}
			if seen[token] {
				return v, contractjson.At("specialCircumstances", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate special circumstance %q", token)))
			}
			seen[token] = true
			v.reasons = append(v.reasons, token)
		}
		slices.Sort(v.reasons)
	}
	return v, nil
}

func validatePMIQuote(field string, quote *MortgagePMIQuote, termMonths int) error {
	if quote == nil {
		return nil
	}
	if quote.Monthly.Cents() < 0 {
		return contractjson.At(field, contractjson.At("monthly", errors.New("monthly PMI must be nonnegative")))
	}
	if quote.Months < 0 || quote.Months > termMonths {
		return contractjson.At(field, contractjson.At("months", fmt.Errorf("PMI months must be between 0 and %d", termMonths)))
	}
	if (quote.Monthly.Cents() == 0) != (quote.Months == 0) {
		return contractjson.At(field, errors.New("PMI quote must be either $0.00 for 0 months or a positive amount for 1 through the loan term"))
	}
	return nil
}

func parseRateMillionths(rate float64) (int64, error) {
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate < 0 || rate > 1 {
		return 0, errors.New("supply a fixed nominal annual note rate fraction in [0, 1]")
	}
	if rate == 0 {
		return 0, nil
	}
	if rate == 1 {
		return 1_000_000, nil
	}
	s := strconv.FormatFloat(rate, 'f', -1, 64)
	whole, frac, _ := strings.Cut(s, ".")
	if len(frac) > 6 {
		return 0, errors.New("annual note rate must lie on the 0.000001 grid")
	}
	padded := whole + (frac + "000000")[:6]
	m, err := strconv.ParseInt(padded, 10, 64)
	if err != nil || m < 0 || m > 1_000_000 {
		return 0, errors.New("supply a fixed nominal annual note rate fraction in [0, 1] on the 0.000001 grid")
	}
	return m, nil
}

// CompareMortgageRefinance evaluates a standalone inline mortgage refinance
// comparison without opening a household store.
func CompareMortgageRefinance(ctx context.Context, q MortgageRefinanceRequest) (MortgageRefinanceResult, error) {
	if err := ctx.Err(); err != nil {
		return MortgageRefinanceResult{}, err
	}
	v, err := validateMortgageRefinanceRequest(q)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if q.LoanID != "" {
		return MortgageRefinanceResult{}, contractjson.At("loanId", errors.New("saved lender loans require a household; use (*Household).CompareMortgageRefinance"))
	}
	return compareMortgageRefinance(ctx, q, v, *q.CurrentBalance, Balance{})
}

// CompareMortgageRefinance evaluates a read-only mortgage refinance comparison
// from either a saved active lender loan (resolved through asOf in one View
// transaction) or an inline principal assumption.
func (h *Household) CompareMortgageRefinance(ctx context.Context, q MortgageRefinanceRequest) (MortgageRefinanceResult, error) {
	if err := ctx.Err(); err != nil {
		return MortgageRefinanceResult{}, err
	}
	v, err := validateMortgageRefinanceRequest(q)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if q.LoanID == "" {
		return compareMortgageRefinance(ctx, q, v, *q.CurrentBalance, Balance{})
	}
	principal, err := transaction(ctx, h.db.View, func(tx household.Reader) (USD, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return USD{}, err
		}
		return resolveSavedMortgagePrincipal(p, q.LoanID, q.AsOf)
	})
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	return compareMortgageRefinance(ctx, q, v, principal, KnownBalance(principal))
}

func resolveSavedMortgagePrincipal(p budget.Plan, loanID, asOf string) (USD, error) {
	l, err := findLenderLoan(p, loanID)
	if err != nil {
		return USD{}, err
	}
	if l.Archived {
		return USD{}, contractjson.At("loanId", fmt.Errorf("lender loan %q is archived", loanID))
	}
	if asOf < l.Date {
		return USD{}, contractjson.At("asOf", errors.New("supply asOf on or after the loan opening date"))
	}
	_, remaining, err := lenderPrincipalAsOf(p, l, asOf)
	return remaining, err
}

func compareMortgageRefinanceWithPlan(ctx context.Context, p budget.Plan, q MortgageRefinanceRequest) (MortgageRefinanceResult, error) {
	if err := ctx.Err(); err != nil {
		return MortgageRefinanceResult{}, err
	}
	v, err := validateMortgageRefinanceRequest(q)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if q.LoanID == "" {
		return compareMortgageRefinance(ctx, q, v, *q.CurrentBalance, Balance{})
	}
	principal, err := resolveSavedMortgagePrincipal(p, q.LoanID, q.AsOf)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	return compareMortgageRefinance(ctx, q, v, principal, KnownBalance(principal))
}

func compareMortgageRefinance(ctx context.Context, q MortgageRefinanceRequest, v validatedRefinance, principal USD, recorded Balance) (MortgageRefinanceResult, error) {
	if err := ctx.Err(); err != nil {
		return MortgageRefinanceResult{}, err
	}
	base := MortgageRefinanceResult{
		AsOf:              q.AsOf,
		ClosingCostMode:   q.ClosingCostMode,
		RecordedPrincipal: recorded,
	}
	// Success states in specified precedence order:
	// 1. no_outstanding_balance
	if principal.Cents() == 0 {
		base.Status = "no_outstanding_balance"
		return base, nil
	}
	// 2. unsupported (declared special circumstances)
	if len(v.reasons) > 0 {
		base.Status = "unsupported"
		base.Reasons = v.reasons
		return base, nil
	}
	// 3. insufficient_input (missing PMI quotes, current then new)
	var missing []string
	if q.CurrentPMI == nil {
		missing = append(missing, "/currentPMI")
	}
	if q.NewPMI == nil {
		missing = append(missing, "/newPMI")
	}
	if len(missing) > 0 {
		base.Status = "insufficient_input"
		base.Missing = missing
		return base, nil
	}

	// Determine opening principals and upfront cash costs.
	refiPrincipal := principal
	refiUpfront := v.feeTotal
	if q.ClosingCostMode == "rolled_in" {
		var err error
		refiPrincipal, err = addMoney(principal, v.feeTotal)
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		refiUpfront = USD{}
	}

	keepSched, keepMismatch, err := simulateMortgageSchedule(ctx, principal, v.currentRateMillionths, q.CurrentRemainingMonths, USD{}, *q.CurrentPMI, q.CurrentMonthlyPI)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if keepMismatch {
		base.Status = "unsupported"
		base.Reasons = []string{"payment_schedule_mismatch"}
		return base, nil
	}
	refiSched, refiMismatch, err := simulateMortgageSchedule(ctx, refiPrincipal, v.newRateMillionths, q.NewTermMonths, refiUpfront, *q.NewPMI, nil)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if refiMismatch {
		base.Status = "unsupported"
		base.Reasons = []string{"payment_schedule_mismatch"}
		return base, nil
	}

	fullPayoff := max(keepSched.loan.PayoffMonth, refiSched.loan.PayoffMonth)

	var cfBE, nwBE, nwRev *int
	for m := 1; m <= fullPayoff; m++ {
		if err := ctx.Err(); err != nil {
			return MortgageRefinanceResult{}, err
		}
		snap, err := refinanceSnapshotAt(m, keepSched.points, refiSched.points)
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		if cfBE == nil && snap.CashFlowSavings.Cents() >= 0 {
			month := m
			cfBE = &month
		}
		if nwBE == nil && snap.NetWorthSavings.Cents() >= 0 {
			month := m
			nwBE = &month
		} else if nwBE != nil && nwRev == nil && snap.NetWorthSavings.Cents() < 0 {
			month := m
			nwRev = &month
		}
	}

	atHorizon, err := refinanceSnapshotAt(q.HorizonMonths, keepSched.points, refiSched.points)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	atOldPayoff, err := refinanceSnapshotAt(keepSched.loan.PayoffMonth, keepSched.points, refiSched.points)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	atFullPayoff, err := refinanceSnapshotAt(fullPayoff, keepSched.points, refiSched.points)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if v.hasOpportunityRate {
		npvSeries, err := computeRefinanceNPVSeries(ctx, fullPayoff, v.opportunityRateMillionths, keepSched.points, refiSched.points)
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		var npvBE, npvRev *int
		for m := 1; m <= fullPayoff; m++ {
			if npvBE == nil && npvSeries[m].Cents() >= 0 {
				month := m
				npvBE = &month
			} else if npvBE != nil && npvRev == nil && npvSeries[m].Cents() < 0 {
				month := m
				npvRev = &month
			}
		}
		base.NPVBreakEvenMonth = npvBE
		base.NPVReversalMonth = npvRev
		horizonNPV := npvSeries[min(q.HorizonMonths, fullPayoff)]
		oldPayoffNPV := npvSeries[keepSched.loan.PayoffMonth]
		fullPayoffNPV := npvSeries[fullPayoff]
		atHorizon.NPVSavings = &horizonNPV
		atOldPayoff.NPVSavings = &oldPayoffNPV
		atFullPayoff.NPVSavings = &fullPayoffNPV
	}
	if err := ctx.Err(); err != nil {
		return MortgageRefinanceResult{}, err
	}

	base.Status = "complete"
	base.Keep = &keepSched.loan
	base.Refinance = &refiSched.loan
	base.CashFlowBreakEvenMonth = cfBE
	base.NetWorthBreakEvenMonth = nwBE
	base.NetWorthReversalMonth = nwRev
	base.AtHorizon = &atHorizon
	base.AtOldPayoff = &atOldPayoff
	base.AtFullPayoff = &atFullPayoff
	return base, nil
}

type ledgerPoint struct {
	outlay  USD
	balance USD
}

type simulatedMortgage struct {
	loan   MortgageRefinanceLoan
	points []ledgerPoint
}

func simulateMortgageSchedule(ctx context.Context, opening USD, rateMillionths int64, termMonths int, upfront USD, pmi MortgagePMIQuote, overridePI *USD) (simulatedMortgage, bool, error) {
	var out simulatedMortgage
	var monthlyPI USD
	var err error
	if overridePI != nil {
		monthlyPI = *overridePI
	} else {
		monthlyPI, err = deriveMonthlyPI(opening.Cents(), rateMillionths, termMonths)
		if err != nil {
			return out, false, err
		}
	}

	balance := opening
	cumOutlay := upfront
	totalInterest := USD{}
	totalPMI := USD{}
	payoffMonth := 0

	points := make([]ledgerPoint, 0, termMonths+1)
	points = append(points, ledgerPoint{outlay: cumOutlay, balance: balance})

	for m := 1; m <= termMonths; m++ {
		if err := ctx.Err(); err != nil {
			return out, false, err
		}
		if balance.Cents() == 0 {
			points = append(points, ledgerPoint{outlay: cumOutlay, balance: USD{}})
			continue
		}
		interest, err := monthlyInterestCents(balance.Cents(), rateMillionths)
		if err != nil {
			return out, false, err
		}
		amountOwed, err := addMoney(balance, interest)
		if err != nil {
			return out, false, err
		}

		var pay USD
		if overridePI != nil {
			if amountOwed.Cents() <= monthlyPI.Cents() {
				pay = amountOwed
				balance = USD{}
				payoffMonth = m
			} else {
				if m == termMonths || monthlyPI.Cents() <= interest.Cents() {
					return out, true, nil
				}
				pay = monthlyPI
				principalPaid, err := moneyDifference(monthlyPI, interest)
				if err != nil {
					return out, false, err
				}
				balance, err = moneyDifference(balance, principalPaid)
				if err != nil {
					return out, false, err
				}
			}
		} else {
			if m == 1 && termMonths > 1 && monthlyPI.Cents() <= interest.Cents() {
				return out, true, nil
			}
			if m == termMonths || amountOwed.Cents() <= monthlyPI.Cents() {
				pay = amountOwed
				balance = USD{}
				payoffMonth = m
			} else {
				pay = monthlyPI
				principalPaid, err := moneyDifference(monthlyPI, interest)
				if err != nil {
					return out, false, err
				}
				balance, err = moneyDifference(balance, principalPaid)
				if err != nil {
					return out, false, err
				}
			}
		}

		var monthPMI USD
		if m <= pmi.Months {
			monthPMI = pmi.Monthly
		}
		totalInterest, err = addMoney(totalInterest, interest)
		if err != nil {
			return out, false, err
		}
		totalPMI, err = addMoney(totalPMI, monthPMI)
		if err != nil {
			return out, false, err
		}
		cumOutlay, err = addMoney(cumOutlay, pay)
		if err != nil {
			return out, false, err
		}
		cumOutlay, err = addMoney(cumOutlay, monthPMI)
		if err != nil {
			return out, false, err
		}
		points = append(points, ledgerPoint{outlay: cumOutlay, balance: balance})
	}

	out.loan = MortgageRefinanceLoan{
		OpeningPrincipal: opening,
		UpfrontCashCost:  upfront,
		MonthlyPI:        monthlyPI,
		PayoffMonth:      payoffMonth,
		TotalInterest:    totalInterest,
		TotalPMI:         totalPMI,
		TotalCashOutlay:  cumOutlay,
	}
	out.points = points
	return out, false, nil
}

func refinanceSnapshotAt(month int, keepPoints, refiPoints []ledgerPoint) (MortgageRefinanceSnapshot, error) {
	k := keepPoints[min(month, len(keepPoints)-1)]
	r := refiPoints[min(month, len(refiPoints)-1)]

	cf, err := moneyDifference(k.outlay, r.outlay)
	if err != nil {
		return MortgageRefinanceSnapshot{}, err
	}
	// Compute netWorthSavings = (keepOutlay - refiOutlay) + (keepBalance - refiBalance)
	// in big.Int to avoid spurious intermediate overflow while enforcing signed 64-bit cents.
	nwBig := new(big.Int).SetInt64(cf.Cents())
	nwBig.Add(nwBig, new(big.Int).SetInt64(k.balance.Cents()))
	nwBig.Sub(nwBig, new(big.Int).SetInt64(r.balance.Cents()))
	if !nwBig.IsInt64() {
		return MortgageRefinanceSnapshot{}, contractjson.Invalid(errors.New("net-worth savings exceed signed 64-bit cents"))
	}
	return MortgageRefinanceSnapshot{
		Month:                       month,
		KeepCashOutlay:              k.outlay,
		RefinanceCashOutlay:         r.outlay,
		KeepRemainingPrincipal:      k.balance,
		RefinanceRemainingPrincipal: r.balance,
		CashFlowSavings:             cf,
		NetWorthSavings:             USDFromCents(nwBig.Int64()),
	}, nil
}

// deriveMonthlyPI computes round_half_up(P * r / (1 - (1 + r)^(-N))) using
// exact rational big.Int arithmetic (or round_half_up(P / N) when r = 0).
func deriveMonthlyPI(principalCents, rateMillionths int64, termMonths int) (USD, error) {
	if rateMillionths == 0 {
		num := big.NewInt(principalCents)
		den := big.NewInt(int64(termMonths))
		return roundHalfUpBigToUSD(num, den)
	}
	g := gcdInt64(rateMillionths, 12_000_000)
	a := big.NewInt(rateMillionths / g)
	b := big.NewInt(12_000_000 / g)
	bPlusA := new(big.Int).Add(b, a)
	nBig := big.NewInt(int64(termMonths))

	bp := new(big.Int).Exp(bPlusA, nBig, nil)
	bn := new(big.Int).Exp(b, nBig, nil)

	num := new(big.Int).Mul(big.NewInt(principalCents), a)
	num.Mul(num, bp)

	diff := new(big.Int).Sub(bp, bn)
	den := new(big.Int).Mul(b, diff)
	return roundHalfUpBigToUSD(num, den)
}

// monthlyInterestCents computes round_half_up(balanceCents * rateMillionths / 12_000_000).
func monthlyInterestCents(balanceCents, rateMillionths int64) (USD, error) {
	if rateMillionths == 0 || balanceCents == 0 {
		return USD{}, nil
	}
	num := new(big.Int).Mul(big.NewInt(balanceCents), big.NewInt(rateMillionths))
	den := big.NewInt(12_000_000)
	return roundHalfUpBigToUSD(num, den)
}

func roundHalfUpBigToUSD(num, den *big.Int) (USD, error) {
	// For positive num, den: floor((2*num + den) / (2*den)).
	twoNum := new(big.Int).Lsh(num, 1)
	twoNum.Add(twoNum, den)
	twoDen := new(big.Int).Lsh(den, 1)
	q := new(big.Int).Quo(twoNum, twoDen)
	if !q.IsInt64() {
		return USD{}, contractjson.Invalid(errors.New("calculated amount exceeds signed 64-bit cents"))
	}
	return USDFromCents(q.Int64()), nil
}

func gcdInt64(a, b int64) int64 {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// computeRefinanceNPVSeries discounts net monthly cash-flow savings (keep outlay
// minus refinance outlay) plus the terminal principal payoff difference at each
// month 0..fullPayoff using 192-bit big.Float effective-annual monthly weights
// w_t = (1 + r)^(-t/12), rounding each reported month once half-away-from-zero
// to exact USD cents. When r == 0, every weight is 1 and npvSavings equals
// netWorthSavings to the exact cent.
func computeRefinanceNPVSeries(ctx context.Context, fullPayoff int, opportunityRateMillionths int64, keepPoints, refiPoints []ledgerPoint) ([]USD, error) {
	npvs := make([]USD, fullPayoff+1)
	if opportunityRateMillionths == 0 {
		for m := 0; m <= fullPayoff; m++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			snap, err := refinanceSnapshotAt(m, keepPoints, refiPoints)
			if err != nil {
				return nil, err
			}
			npvs[m] = snap.NetWorthSavings
		}
		return npvs, nil
	}

	rate := float64(opportunityRateMillionths) / 1_000_000
	weights := newClaimingDiscounts(rate, fullPayoff+1)

	var pvCashFlow, term, total big.Float
	pvCashFlow.SetPrec(claimingPVPrecision)
	term.SetPrec(claimingPVPrecision)
	total.SetPrec(claimingPVPrecision)

	for m := 0; m <= fullPayoff; m++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		deltaCF := periodOutflowCents(keepPoints, m) - periodOutflowCents(refiPoints, m)
		if deltaCF != 0 {
			term.SetInt64(deltaCF)
			term.Mul(&term, &weights[m])
			pvCashFlow.Add(&pvCashFlow, &term)
		}
		kBal := keepPoints[min(m, len(keepPoints)-1)].balance.Cents()
		rBal := refiPoints[min(m, len(refiPoints)-1)].balance.Cents()
		deltaBal := kBal - rBal
		total.Set(&pvCashFlow)
		if deltaBal != 0 {
			term.SetInt64(deltaBal)
			term.Mul(&term, &weights[m])
			total.Add(&total, &term)
		}
		rounded, err := roundHalfAwayBigFloatToUSD(&total)
		if err != nil {
			return nil, err
		}
		npvs[m] = rounded
	}
	return npvs, nil
}

func periodOutflowCents(points []ledgerPoint, month int) int64 {
	if month == 0 {
		return points[0].outlay.Cents()
	}
	if month >= len(points) {
		return 0
	}
	return points[month].outlay.Cents() - points[month-1].outlay.Cents()
}

func roundHalfAwayBigFloatToUSD(v *big.Float) (USD, error) {
	rounded := new(big.Float).SetPrec(claimingPVPrecision).Set(v)
	half := new(big.Float).SetPrec(claimingPVPrecision).SetFloat64(0.5)
	if rounded.Sign() < 0 {
		rounded.Sub(rounded, half)
	} else if rounded.Sign() > 0 {
		rounded.Add(rounded, half)
	}
	cents, _ := rounded.Int(nil)
	if !cents.IsInt64() {
		return USD{}, contractjson.Invalid(errors.New("NPV savings exceed signed 64-bit cents"))
	}
	return USDFromCents(cents.Int64()), nil
}
