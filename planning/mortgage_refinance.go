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
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// Canonical closingCostMode values for MortgageRefinanceRequest.
const (
	MortgageClosingCostModeUpfrontCash = "upfront_cash"
	MortgageClosingCostModeRolledIn    = "rolled_in"
)

// MortgagePMIQuote describes an explicit monthly mortgage insurance quote for
// either zero dollars for zero months, or a positive monthly USD premium for 1
// through the loan's contractual term. When pmiDropRule is "hpa_78_scheduled",
// newPMI may omit months (or pass 0) and PlanFi derives the billed months from
// appraisedValue.
type MortgagePMIQuote struct {
	Monthly       USD `json:"monthly"`
	Months        int `json:"months"`
	monthsOmitted bool
}

func (q *MortgagePMIQuote) UnmarshalJSON(raw []byte) error {
	type wire struct {
		Monthly USD  `json:"monthly"`
		Months  *int `json:"months,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	q.Monthly = w.Monthly
	if w.Months != nil {
		q.Months = *w.Months
		q.monthsOmitted = false
	} else {
		q.Months = 0
		q.monthsOmitted = true
	}
	return nil
}

// MortgageRefinanceFederalTax configures optional federal mortgage interest
// deduction (IRC §163(h)(3)) and refinance discount-point amortization
// (IRC §461(g)) when evaluating after-tax mortgage refinance savings.
// AcquisitionDebtLimit defaults to $750,000.00 when omitted; UnamortizedOldPoints
// defaults to $0.00 when omitted.
type MortgageRefinanceFederalTax struct {
	MarginalRateBps      int  `json:"marginalRateBps"`
	Itemizing            bool `json:"itemizing"`
	AcquisitionDebtLimit *USD `json:"acquisitionDebtLimit,omitempty"`
	UnamortizedOldPoints *USD `json:"unamortizedOldPoints,omitempty"`
}

func (f *MortgageRefinanceFederalTax) UnmarshalJSON(raw []byte) error {
	type wire MortgageRefinanceFederalTax
	return contractjson.Object(raw, (*wire)(f))
}

// MortgageRefinanceRequest compares keeping an existing conventional fixed-rate
// mortgage against a quoted refinance offer through a chosen sale horizon and
// through both loans' payoffs. When LoanID is supplied, omitted current-loan
// terms inherit saved defaults from that LenderLoan (adjusting OriginalTermMonths
// and PMI.Months for calendar months elapsed from LenderLoan.Date through AsOf),
// with explicit request values taking precedence.
type MortgageRefinanceRequest struct {
	AsOf                   string                       `json:"asOf"`
	LoanID                 string                       `json:"loanId,omitempty"`
	CurrentBalance         *USD                         `json:"currentBalance,omitempty"`
	CurrentAnnualRate      *float64                     `json:"currentAnnualRate,omitempty"` // allow-float64: fixed nominal annual note rate as a fraction in [0,1] on the 0.000001 grid
	CurrentRemainingMonths *int                         `json:"currentRemainingMonths,omitempty"`
	CurrentMonthlyPI       *USD                         `json:"currentMonthlyPI,omitempty"`
	NewAnnualRate          float64                      `json:"newAnnualRate"` // allow-float64: fixed nominal annual note rate as a fraction in [0,1] on the 0.000001 grid
	NewTermMonths          int                          `json:"newTermMonths"`
	ClosingCostMode        string                       `json:"closingCostMode"`
	ClosingCosts           USD                          `json:"closingCosts"`
	DiscountPoints         *USD                         `json:"discountPoints,omitempty"`
	CashOutAmount          *USD                         `json:"cashOutAmount,omitempty"`
	AppraisedValue         *USD                         `json:"appraisedValue,omitempty"`
	PMIDropRule            string                       `json:"pmiDropRule,omitempty"`
	CurrentPMI             *MortgagePMIQuote            `json:"currentPMI,omitempty"`
	NewPMI                 *MortgagePMIQuote            `json:"newPMI,omitempty"`
	HorizonMonths          int                          `json:"horizonMonths"`
	AnnualOpportunityRate  *float64                     `json:"annualOpportunityRate,omitempty"` // allow-float64: effective annual investment opportunity cost discount rate as a fraction in [0,1] on the 0.000001 grid
	FederalTax             *MortgageRefinanceFederalTax `json:"federalTax,omitempty"`
	SpecialCircumstances   []string                     `json:"specialCircumstances,omitempty"`
}

func (q *MortgageRefinanceRequest) UnmarshalJSON(raw []byte) error {
	type wire struct {
		AsOf                   string                       `json:"asOf"`
		LoanID                 *string                      `json:"loanId,omitempty"`
		CurrentBalance         *USD                         `json:"currentBalance,omitempty"`
		CurrentAnnualRate      *wireDebtPayoffAPR           `json:"currentAnnualRate,omitempty"`
		CurrentRemainingMonths *int                         `json:"currentRemainingMonths,omitempty"`
		CurrentMonthlyPI       *USD                         `json:"currentMonthlyPI,omitempty"`
		NewAnnualRate          float64                      `json:"newAnnualRate"` // allow-float64: fixed nominal annual note rate as a fraction in [0,1] on the 0.000001 grid
		NewTermMonths          int                          `json:"newTermMonths"`
		ClosingCostMode        string                       `json:"closingCostMode"`
		ClosingCosts           USD                          `json:"closingCosts"`
		DiscountPoints         *USD                         `json:"discountPoints,omitempty"`
		CashOutAmount          *USD                         `json:"cashOutAmount,omitempty"`
		AppraisedValue         *USD                         `json:"appraisedValue,omitempty"`
		PMIDropRule            *string                      `json:"pmiDropRule,omitempty"`
		CurrentPMI             *MortgagePMIQuote            `json:"currentPMI,omitempty"`
		NewPMI                 *MortgagePMIQuote            `json:"newPMI,omitempty"`
		HorizonMonths          int                          `json:"horizonMonths"`
		AnnualOpportunityRate  *float64                     `json:"annualOpportunityRate,omitempty"` // allow-float64: effective annual investment opportunity cost discount rate as a fraction in [0,1] on the 0.000001 grid
		FederalTax             *MortgageRefinanceFederalTax `json:"federalTax,omitempty"`
		SpecialCircumstances   []string                     `json:"specialCircumstances,omitempty"`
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
	pmiDropRule := ""
	if w.PMIDropRule != nil {
		if *w.PMIDropRule == "" {
			return contractjson.At("pmiDropRule", errors.New("pmiDropRule must be manual or hpa_78_scheduled"))
		}
		pmiDropRule = *w.PMIDropRule
	}
	var currentRate *float64
	if w.CurrentAnnualRate != nil {
		r := float64(*w.CurrentAnnualRate)
		currentRate = &r
	}
	*q = MortgageRefinanceRequest{
		AsOf:                   w.AsOf,
		LoanID:                 loanID,
		CurrentBalance:         w.CurrentBalance,
		CurrentAnnualRate:      currentRate,
		CurrentRemainingMonths: w.CurrentRemainingMonths,
		CurrentMonthlyPI:       w.CurrentMonthlyPI,
		NewAnnualRate:          w.NewAnnualRate,
		NewTermMonths:          w.NewTermMonths,
		ClosingCostMode:        w.ClosingCostMode,
		ClosingCosts:           w.ClosingCosts,
		DiscountPoints:         w.DiscountPoints,
		CashOutAmount:          w.CashOutAmount,
		AppraisedValue:         w.AppraisedValue,
		PMIDropRule:            pmiDropRule,
		CurrentPMI:             w.CurrentPMI,
		NewPMI:                 w.NewPMI,
		HorizonMonths:          w.HorizonMonths,
		AnnualOpportunityRate:  w.AnnualOpportunityRate,
		FederalTax:             w.FederalTax,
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
// cash-flow savings, payoff-equivalent net-worth savings, optional discounted
// NPV savings (when annualOpportunityRate is supplied), and optional federal
// after-tax net-worth savings (when federalTax is supplied) at a single month.
type MortgageRefinanceSnapshot struct {
	Month                       int  `json:"month"`
	KeepCashOutlay              USD  `json:"keepCashOutlay"`
	RefinanceCashOutlay         USD  `json:"refinanceCashOutlay"`
	KeepRemainingPrincipal      USD  `json:"keepRemainingPrincipal"`
	RefinanceRemainingPrincipal USD  `json:"refinanceRemainingPrincipal"`
	CashFlowSavings             USD  `json:"cashFlowSavings"`
	NetWorthSavings             USD  `json:"netWorthSavings"`
	NPVSavings                  *USD `json:"npvSavings,omitempty"`
	AfterTaxNetWorthSavings     *USD `json:"afterTaxNetWorthSavings,omitempty"`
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
	NetCashProceeds        *USD                       `json:"netCashProceeds,omitempty"`
	NewLtvBps              *int                       `json:"newLtvBps,omitempty"`
	DerivedNewPMIMonths    *int                       `json:"derivedNewPmiMonths,omitempty"`
	Keep                   *MortgageRefinanceLoan     `json:"keep,omitempty"`
	Refinance              *MortgageRefinanceLoan     `json:"refinance,omitempty"`
	CashFlowBreakEvenMonth *int                       `json:"cashFlowBreakEvenMonth,omitempty"`
	NetWorthBreakEvenMonth *int                       `json:"netWorthBreakEvenMonth,omitempty"`
	NetWorthReversalMonth  *int                       `json:"netWorthReversalMonth,omitempty"`
	NPVBreakEvenMonth      *int                       `json:"npvBreakEvenMonth,omitempty"`
	NPVReversalMonth       *int                       `json:"npvReversalMonth,omitempty"`
	AfterTaxBreakEvenMonth *int                       `json:"afterTaxBreakEvenMonth,omitempty"`
	AfterTaxReversalMonth  *int                       `json:"afterTaxReversalMonth,omitempty"`
	AtHorizon              *MortgageRefinanceSnapshot `json:"atHorizon,omitempty"`
	AtOldPayoff            *MortgageRefinanceSnapshot `json:"atOldPayoff,omitempty"`
	AtFullPayoff           *MortgageRefinanceSnapshot `json:"atFullPayoff,omitempty"`
}

type explicitNullableInt struct {
	val *int
}

func (n explicitNullableInt) MarshalJSON() ([]byte, error) {
	if n.val == nil {
		return []byte("null"), nil
	}
	return json.Marshal(*n.val)
}

// MarshalJSON ensures complete results always emit nullable break-even/reversal
// months (including JSON null), emit nullable NPV and/or after-tax crossing
// months when requested, and omit all comparative fields on non-complete
// statuses.
func (r MortgageRefinanceResult) MarshalJSON() ([]byte, error) {
	if r.Status == "complete" {
		hasNPV := (r.AtHorizon != nil && r.AtHorizon.NPVSavings != nil) ||
			(r.AtOldPayoff != nil && r.AtOldPayoff.NPVSavings != nil) ||
			(r.AtFullPayoff != nil && r.AtFullPayoff.NPVSavings != nil) ||
			r.NPVBreakEvenMonth != nil ||
			r.NPVReversalMonth != nil
		hasAfterTax := (r.AtHorizon != nil && r.AtHorizon.AfterTaxNetWorthSavings != nil) ||
			(r.AtOldPayoff != nil && r.AtOldPayoff.AfterTaxNetWorthSavings != nil) ||
			(r.AtFullPayoff != nil && r.AtFullPayoff.AfterTaxNetWorthSavings != nil) ||
			r.AfterTaxBreakEvenMonth != nil ||
			r.AfterTaxReversalMonth != nil
		type completeWire struct {
			AsOf                   string                     `json:"asOf"`
			ClosingCostMode        string                     `json:"closingCostMode"`
			Status                 string                     `json:"status"`
			RecordedPrincipal      Balance                    `json:"recordedPrincipal"`
			NetCashProceeds        *USD                       `json:"netCashProceeds,omitempty"`
			NewLtvBps              *int                       `json:"newLtvBps,omitempty"`
			DerivedNewPMIMonths    *int                       `json:"derivedNewPmiMonths,omitempty"`
			Keep                   *MortgageRefinanceLoan     `json:"keep"`
			Refinance              *MortgageRefinanceLoan     `json:"refinance"`
			CashFlowBreakEvenMonth *int                       `json:"cashFlowBreakEvenMonth"`
			NetWorthBreakEvenMonth *int                       `json:"netWorthBreakEvenMonth"`
			NetWorthReversalMonth  *int                       `json:"netWorthReversalMonth"`
			NPVBreakEvenMonth      *explicitNullableInt       `json:"npvBreakEvenMonth,omitempty"`
			NPVReversalMonth       *explicitNullableInt       `json:"npvReversalMonth,omitempty"`
			AfterTaxBreakEvenMonth *explicitNullableInt       `json:"afterTaxBreakEvenMonth,omitempty"`
			AfterTaxReversalMonth  *explicitNullableInt       `json:"afterTaxReversalMonth,omitempty"`
			AtHorizon              *MortgageRefinanceSnapshot `json:"atHorizon"`
			AtOldPayoff            *MortgageRefinanceSnapshot `json:"atOldPayoff"`
			AtFullPayoff           *MortgageRefinanceSnapshot `json:"atFullPayoff"`
		}
		w := completeWire{
			AsOf:                   r.AsOf,
			ClosingCostMode:        r.ClosingCostMode,
			Status:                 r.Status,
			RecordedPrincipal:      r.RecordedPrincipal,
			NetCashProceeds:        r.NetCashProceeds,
			NewLtvBps:              r.NewLtvBps,
			DerivedNewPMIMonths:    r.DerivedNewPMIMonths,
			Keep:                   r.Keep,
			Refinance:              r.Refinance,
			CashFlowBreakEvenMonth: r.CashFlowBreakEvenMonth,
			NetWorthBreakEvenMonth: r.NetWorthBreakEvenMonth,
			NetWorthReversalMonth:  r.NetWorthReversalMonth,
			AtHorizon:              r.AtHorizon,
			AtOldPayoff:            r.AtOldPayoff,
			AtFullPayoff:           r.AtFullPayoff,
		}
		if hasNPV {
			w.NPVBreakEvenMonth = &explicitNullableInt{val: r.NPVBreakEvenMonth}
			w.NPVReversalMonth = &explicitNullableInt{val: r.NPVReversalMonth}
		}
		if hasAfterTax {
			w.AfterTaxBreakEvenMonth = &explicitNullableInt{val: r.AfterTaxBreakEvenMonth}
			w.AfterTaxReversalMonth = &explicitNullableInt{val: r.AfterTaxReversalMonth}
		}
		return json.Marshal(w)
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
	hasCurrentRate            bool
	currentRateMillionths     int64
	hasCurrentRemaining       bool
	currentRemainingMonths    int
	currentMonthlyPI          *USD
	currentPMI                *MortgagePMIQuote
	newRateMillionths         int64
	hasOpportunityRate        bool
	opportunityRateMillionths int64
	discountPoints            USD
	feeTotal                  USD
	hasFederalTax             bool
	federalItemizing          bool
	federalRateBps            int64
	acquisitionDebtLimit      USD
	unamortizedOldPoints      USD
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
	if q.CurrentAnnualRate != nil {
		v.currentRateMillionths, err = parseRateMillionths(*q.CurrentAnnualRate)
		if err != nil {
			return v, contractjson.At("currentAnnualRate", err)
		}
		v.hasCurrentRate = true
	} else if !hasLoan {
		return v, contractjson.At("currentAnnualRate", errors.New("currentAnnualRate is required when using currentBalance"))
	}
	if q.CurrentRemainingMonths != nil {
		if *q.CurrentRemainingMonths < 1 || *q.CurrentRemainingMonths > 600 {
			return v, contractjson.At("currentRemainingMonths", errors.New("currentRemainingMonths must be an integer from 1 to 600"))
		}
		v.currentRemainingMonths = *q.CurrentRemainingMonths
		v.hasCurrentRemaining = true
	} else if !hasLoan {
		return v, contractjson.At("currentRemainingMonths", errors.New("currentRemainingMonths is required when using currentBalance"))
	}
	if q.CurrentMonthlyPI != nil {
		if q.CurrentMonthlyPI.Cents() <= 0 {
			return v, contractjson.At("currentMonthlyPI", errors.New("currentMonthlyPI must be positive"))
		}
		v.currentMonthlyPI = q.CurrentMonthlyPI
	}
	v.newRateMillionths, err = parseRateMillionths(q.NewAnnualRate)
	if err != nil {
		return v, contractjson.At("newAnnualRate", err)
	}
	if q.NewTermMonths < 1 || q.NewTermMonths > 600 {
		return v, contractjson.At("newTermMonths", errors.New("newTermMonths must be an integer from 1 to 600"))
	}
	if q.ClosingCostMode != MortgageClosingCostModeUpfrontCash && q.ClosingCostMode != MortgageClosingCostModeRolledIn {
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
	v.discountPoints = points
	v.feeTotal, err = addMoney(q.ClosingCosts, points)
	if err != nil {
		return v, err
	}
	if q.CashOutAmount != nil && q.CashOutAmount.Cents() < 0 {
		return v, contractjson.At("cashOutAmount", errors.New("cashOutAmount must be nonnegative"))
	}
	if q.AppraisedValue != nil && q.AppraisedValue.Cents() <= 0 {
		return v, contractjson.At("appraisedValue", errors.New("appraisedValue must be positive"))
	}
	if q.PMIDropRule != "" && q.PMIDropRule != "manual" && q.PMIDropRule != "hpa_78_scheduled" {
		return v, contractjson.At("pmiDropRule", errors.New("pmiDropRule must be manual or hpa_78_scheduled"))
	}
	if q.PMIDropRule == "hpa_78_scheduled" && q.AppraisedValue == nil {
		return v, contractjson.At("appraisedValue", errors.New("appraisedValue is required when pmiDropRule is hpa_78_scheduled"))
	}
	if q.CurrentPMI != nil {
		pmiTermBound := 600
		if v.hasCurrentRemaining {
			pmiTermBound = v.currentRemainingMonths
		}
		if err := validatePMIQuote("currentPMI", q.CurrentPMI, pmiTermBound, false); err != nil {
			return v, err
		}
		v.currentPMI = q.CurrentPMI
	}
	if err := validatePMIQuote("newPMI", q.NewPMI, q.NewTermMonths, q.PMIDropRule == "hpa_78_scheduled"); err != nil {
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
	if q.FederalTax != nil {
		if q.FederalTax.MarginalRateBps < 0 || q.FederalTax.MarginalRateBps > 10000 {
			return v, contractjson.At("federalTax", contractjson.At("marginalRateBps", errors.New("marginalRateBps must be an integer from 0 to 10000")))
		}
		var capLimit USD
		if q.FederalTax.AcquisitionDebtLimit != nil {
			if q.FederalTax.AcquisitionDebtLimit.Cents() < 0 {
				return v, contractjson.At("federalTax", contractjson.At("acquisitionDebtLimit", errors.New("acquisitionDebtLimit must be nonnegative")))
			}
			capLimit = *q.FederalTax.AcquisitionDebtLimit
		} else {
			defaultLimitCents, err := specialist.DefaultMortgageAcquisitionDebtLimitCents(2026)
			if err != nil {
				return v, err
			}
			capLimit = USDFromCents(defaultLimitCents)
		}
		oldPoints := USD{}
		if q.FederalTax.UnamortizedOldPoints != nil {
			if q.FederalTax.UnamortizedOldPoints.Cents() < 0 {
				return v, contractjson.At("federalTax", contractjson.At("unamortizedOldPoints", errors.New("unamortizedOldPoints must be nonnegative")))
			}
			oldPoints = *q.FederalTax.UnamortizedOldPoints
		}
		v.hasFederalTax = true
		v.federalItemizing = q.FederalTax.Itemizing
		v.federalRateBps = int64(q.FederalTax.MarginalRateBps)
		v.acquisitionDebtLimit = capLimit
		v.unamortizedOldPoints = oldPoints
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

func validatePMIQuote(field string, quote *MortgagePMIQuote, termMonths int, allowDerivedMonths bool) error {
	if quote == nil {
		return nil
	}
	if !allowDerivedMonths && quote.monthsOmitted {
		return contractjson.At(field, contractjson.At("months", errors.New(`missing required field "months"`)))
	}
	if quote.Monthly.Cents() < 0 {
		return contractjson.At(field, contractjson.At("monthly", errors.New("monthly PMI must be nonnegative")))
	}
	if quote.Months < 0 || quote.Months > termMonths {
		return contractjson.At(field, contractjson.At("months", fmt.Errorf("PMI months must be between 0 and %d", termMonths)))
	}
	if allowDerivedMonths {
		if quote.Monthly.Cents() == 0 && quote.Months > 0 {
			return contractjson.At(field, errors.New("PMI quote cannot specify positive months with a $0.00 monthly premium"))
		}
		return nil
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
	type resolvedMortgage struct {
		principal USD
		loan      budget.LenderLoan
	}
	resolved, err := transaction(ctx, h.db.View, func(tx household.Reader) (resolvedMortgage, error) {
		p, err := budget.Records(ctx, tx)
		if err != nil {
			return resolvedMortgage{}, err
		}
		principal, loan, err := resolveSavedMortgageLoan(p, q.LoanID, q.AsOf)
		return resolvedMortgage{principal: principal, loan: loan}, err
	})
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	v, err = applySavedMortgageDefaults(v, resolved.loan, q.AsOf)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	return compareMortgageRefinance(ctx, q, v, resolved.principal, KnownBalance(resolved.principal))
}

func resolveSavedMortgageLoan(p budget.Plan, loanID, asOf string) (USD, budget.LenderLoan, error) {
	l, err := findLenderLoan(p, loanID)
	if err != nil {
		return USD{}, budget.LenderLoan{}, err
	}
	if l.Archived {
		return USD{}, budget.LenderLoan{}, contractjson.At("loanId", fmt.Errorf("lender loan %q is archived", loanID))
	}
	if asOf < l.Date {
		return USD{}, budget.LenderLoan{}, contractjson.At("asOf", errors.New("supply asOf on or after the loan opening date"))
	}
	_, remaining, err := lenderPrincipalAsOf(p, l, asOf)
	return remaining, l, err
}

// calendarMonthsBetween counts calendar-month boundaries from fromDate to toDate
// (both validated YYYY-MM-DD strings with toDate >= fromDate).
func calendarMonthsBetween(fromDate, toDate string) int {
	from, err1 := time.Parse(time.DateOnly, fromDate)
	to, err2 := time.Parse(time.DateOnly, toDate)
	if err1 != nil || err2 != nil {
		return 0
	}
	return (to.Year()-from.Year())*12 + int(to.Month()) - int(from.Month())
}

func applySavedMortgageDefaults(v validatedRefinance, l budget.LenderLoan, asOf string) (validatedRefinance, error) {
	elapsed := calendarMonthsBetween(l.Date, asOf)
	if !v.hasCurrentRate {
		if l.DefaultAPRMillionths == nil {
			return v, contractjson.At("currentAnnualRate", fmt.Errorf("lender loan %q has no saved defaultApr; supply currentAnnualRate or save defaultApr on the loan", l.ID))
		}
		v.currentRateMillionths = *l.DefaultAPRMillionths
		v.hasCurrentRate = true
	}
	if !v.hasCurrentRemaining {
		if l.OriginalTermMonths == nil {
			return v, contractjson.At("currentRemainingMonths", fmt.Errorf("lender loan %q has no saved originalTermMonths; supply currentRemainingMonths or save originalTermMonths on the loan", l.ID))
		}
		remaining := *l.OriginalTermMonths - elapsed
		if remaining <= 0 {
			return v, contractjson.At("currentRemainingMonths", fmt.Errorf("lender loan %q originalTermMonths (%d) has no remaining months after %d elapsed months through %s; supply currentRemainingMonths explicitly", l.ID, *l.OriginalTermMonths, elapsed, asOf))
		}
		v.currentRemainingMonths = remaining
		v.hasCurrentRemaining = true
	}
	if v.currentMonthlyPI == nil && l.MonthlyPI != nil {
		pi := USDFromCents(*l.MonthlyPI)
		v.currentMonthlyPI = &pi
	}
	if v.currentPMI == nil && l.PMI != nil {
		remainingPMI := l.PMI.Months - elapsed
		if remainingPMI <= 0 || l.PMI.Monthly == 0 {
			v.currentPMI = &MortgagePMIQuote{}
		} else {
			pmi := MortgagePMIQuote{
				Monthly: USDFromCents(l.PMI.Monthly),
				Months:  remainingPMI,
			}
			v.currentPMI = &pmi
		}
	}
	if err := validatePMIQuote("currentPMI", v.currentPMI, v.currentRemainingMonths, false); err != nil {
		return v, err
	}
	return v, nil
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
	principal, loan, err := resolveSavedMortgageLoan(p, q.LoanID, q.AsOf)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	v, err = applySavedMortgageDefaults(v, loan, q.AsOf)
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
	// Determine opening principals and upfront cash costs before evaluating
	// HPA 80% LTV PMI exemption for insufficient_input checks.
	cashOut := USD{}
	if q.CashOutAmount != nil {
		cashOut = *q.CashOutAmount
	}
	refiPrincipal, err := addMoney(principal, cashOut)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	refiUpfront := v.feeTotal
	if q.ClosingCostMode == MortgageClosingCostModeRolledIn {
		refiPrincipal, err = addMoney(refiPrincipal, v.feeTotal)
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		refiUpfront = USD{}
	}

	hpaDrop := q.PMIDropRule == "hpa_78_scheduled"
	hpaExemptAt80 := hpaDrop && ltvAtOrBelowPct(refiPrincipal.Cents(), q.AppraisedValue.Cents(), 80)

	// 3. insufficient_input (missing PMI quotes, current then new)
	var missing []string
	if v.currentPMI == nil {
		missing = append(missing, "/currentPMI")
	}
	if q.NewPMI == nil && !hpaExemptAt80 {
		missing = append(missing, "/newPMI")
	}
	if len(missing) > 0 {
		base.Status = "insufficient_input"
		base.Missing = missing
		return base, nil
	}

	var netCashProceeds *USD
	if cashOut.Cents() > 0 {
		proceeds, err := moneyDifference(cashOut, refiUpfront)
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		netCashProceeds = &proceeds
	}

	var newLtvBps *int
	if q.AppraisedValue != nil {
		ltv, err := computeLtvBps(refiPrincipal.Cents(), q.AppraisedValue.Cents())
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		newLtvBps = &ltv
	}

	keepSched, keepMismatch, err := simulateMortgageSchedule(ctx, principal, v.currentRateMillionths, v.currentRemainingMonths, USD{}, *v.currentPMI, v.currentMonthlyPI)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if keepMismatch {
		base.Status = "unsupported"
		base.Reasons = []string{"payment_schedule_mismatch"}
		return base, nil
	}

	var effectiveNewPMI MortgagePMIQuote
	var derivedNewPMIMonths *int
	if hpaDrop {
		derivedMonths, pmiMismatch, err := deriveHPA78PMIMonths(ctx, refiPrincipal, *q.AppraisedValue, v.newRateMillionths, q.NewTermMonths)
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		if pmiMismatch {
			base.Status = "unsupported"
			base.Reasons = []string{"payment_schedule_mismatch"}
			return base, nil
		}
		derivedNewPMIMonths = &derivedMonths
		monthly := USD{}
		if q.NewPMI != nil {
			monthly = q.NewPMI.Monthly
		}
		effectiveNewPMI = MortgagePMIQuote{Monthly: monthly, Months: derivedMonths}
	} else {
		effectiveNewPMI = *q.NewPMI
	}

	refiSched, refiMismatch, err := simulateMortgageSchedule(ctx, refiPrincipal, v.newRateMillionths, q.NewTermMonths, refiUpfront, effectiveNewPMI, nil)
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
		snap, err := refinanceSnapshotAt(m, keepSched.points, refiSched.points, cashOut)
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

	atHorizon, err := refinanceSnapshotAt(q.HorizonMonths, keepSched.points, refiSched.points, cashOut)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	atOldPayoff, err := refinanceSnapshotAt(keepSched.loan.PayoffMonth, keepSched.points, refiSched.points, cashOut)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	atFullPayoff, err := refinanceSnapshotAt(fullPayoff, keepSched.points, refiSched.points, cashOut)
	if err != nil {
		return MortgageRefinanceResult{}, err
	}
	if v.hasOpportunityRate {
		npvSeries, err := computeRefinanceNPVSeries(ctx, fullPayoff, v.opportunityRateMillionths, keepSched.points, refiSched.points, cashOut)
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
	if v.hasFederalTax {
		afterTaxSeries, err := computeRefinanceAfterTaxSeries(ctx, fullPayoff, v.currentRemainingMonths, q.NewTermMonths, v, keepSched, refiSched, cashOut)
		if err != nil {
			return MortgageRefinanceResult{}, err
		}
		var atBE, atRev *int
		for m := 1; m <= fullPayoff; m++ {
			if atBE == nil && afterTaxSeries[m].Cents() >= 0 {
				month := m
				atBE = &month
			} else if atBE != nil && atRev == nil && afterTaxSeries[m].Cents() < 0 {
				month := m
				atRev = &month
			}
		}
		base.AfterTaxBreakEvenMonth = atBE
		base.AfterTaxReversalMonth = atRev
		horizonAT := afterTaxSeries[min(q.HorizonMonths, fullPayoff)]
		oldPayoffAT := afterTaxSeries[keepSched.loan.PayoffMonth]
		fullPayoffAT := afterTaxSeries[fullPayoff]
		atHorizon.AfterTaxNetWorthSavings = &horizonAT
		atOldPayoff.AfterTaxNetWorthSavings = &oldPayoffAT
		atFullPayoff.AfterTaxNetWorthSavings = &fullPayoffAT
	}
	if err := ctx.Err(); err != nil {
		return MortgageRefinanceResult{}, err
	}

	base.Status = "complete"
	base.NetCashProceeds = netCashProceeds
	base.NewLtvBps = newLtvBps
	base.DerivedNewPMIMonths = derivedNewPMIMonths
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
	outlay      USD
	balance     USD
	cumInterest USD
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
	points = append(points, ledgerPoint{outlay: cumOutlay, balance: balance, cumInterest: USD{}})

	for m := 1; m <= termMonths; m++ {
		if err := ctx.Err(); err != nil {
			return out, false, err
		}
		if balance.Cents() == 0 {
			points = append(points, ledgerPoint{outlay: cumOutlay, balance: USD{}, cumInterest: totalInterest})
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
		points = append(points, ledgerPoint{outlay: cumOutlay, balance: balance, cumInterest: totalInterest})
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

func refinanceSnapshotAt(month int, keepPoints, refiPoints []ledgerPoint, cashOut USD) (MortgageRefinanceSnapshot, error) {
	k := keepPoints[min(month, len(keepPoints)-1)]
	r := refiPoints[min(month, len(refiPoints)-1)]

	cf, err := moneyDifference(k.outlay, r.outlay)
	if err != nil {
		return MortgageRefinanceSnapshot{}, err
	}
	// Compute netWorthSavings = (keepOutlay - refiOutlay) + cashOut + (keepBalance - refiBalance)
	// in big.Int to avoid spurious intermediate overflow while enforcing signed 64-bit cents.
	// Extracted cash-out proceeds are retained as liquid cash, keeping cash-out
	// equity-neutral at month 0 (reducing month-0 net worth only by fees/points).
	nwBig := new(big.Int).SetInt64(cf.Cents())
	nwBig.Add(nwBig, new(big.Int).SetInt64(cashOut.Cents()))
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

// ltvAtOrBelowPct checks exact principalCents/appraisedValueCents <= pct/100
// without rounding the percentage, matching internal/projection/mortgage_insurance.go.
func ltvAtOrBelowPct(principalCents, appraisedValueCents, pct int64) bool {
	lhs := new(big.Int).Mul(big.NewInt(principalCents), big.NewInt(100))
	rhs := new(big.Int).Mul(big.NewInt(appraisedValueCents), big.NewInt(pct))
	return lhs.Cmp(rhs) <= 0
}

// computeLtvBps computes round_half_up(principalCents * 10000 / appraisedValueCents).
func computeLtvBps(principalCents, appraisedValueCents int64) (int, error) {
	num := new(big.Int).Mul(big.NewInt(principalCents), big.NewInt(10000))
	den := big.NewInt(appraisedValueCents)
	twoNum := new(big.Int).Lsh(num, 1)
	twoNum.Add(twoNum, den)
	twoDen := new(big.Int).Lsh(den, 1)
	q := new(big.Int).Quo(twoNum, twoDen)
	if !q.IsInt64() || q.Int64() > math.MaxInt {
		return 0, contractjson.Invalid(errors.New("calculated LTV basis points exceed supported integer range"))
	}
	return int(q.Int64()), nil
}

// deriveHPA78PMIMonths derives the number of monthly PMI premiums billed under
// the Homeowners Protection Act (12 USC 4902(b) & (c)): 0 months when opening
// LTV is at or below 80%, otherwise months billed prior to the first scheduled
// payment whose post-payment balance reaches <= 78% of appraisedValue or passes
// the loan amortization midpoint (m > termMonths/2), matching
// internal/projection/mortgage_insurance.go.
func deriveHPA78PMIMonths(ctx context.Context, opening, appraisedValue USD, rateMillionths int64, termMonths int) (int, bool, error) {
	if ltvAtOrBelowPct(opening.Cents(), appraisedValue.Cents(), 80) {
		return 0, false, nil
	}
	monthlyPI, err := deriveMonthlyPI(opening.Cents(), rateMillionths, termMonths)
	if err != nil {
		return 0, false, err
	}
	balance := opening
	for m := 1; m <= termMonths; m++ {
		if err := ctx.Err(); err != nil {
			return 0, false, err
		}
		interest, err := monthlyInterestCents(balance.Cents(), rateMillionths)
		if err != nil {
			return 0, false, err
		}
		amountOwed, err := addMoney(balance, interest)
		if err != nil {
			return 0, false, err
		}
		if m == 1 && termMonths > 1 && monthlyPI.Cents() <= interest.Cents() {
			return 0, true, nil
		}
		if m == termMonths || amountOwed.Cents() <= monthlyPI.Cents() {
			balance = USD{}
		} else {
			principalPaid, err := moneyDifference(monthlyPI, interest)
			if err != nil {
				return 0, false, err
			}
			balance, err = moneyDifference(balance, principalPaid)
			if err != nil {
				return 0, false, err
			}
		}
		if ltvAtOrBelowPct(balance.Cents(), appraisedValue.Cents(), 78) || m > termMonths/2 {
			return m - 1, false, nil
		}
	}
	return termMonths, false, nil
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
// minus refinance outlay, plus retained month-0 cashOut proceeds) plus the
// terminal principal payoff difference at each month 0..fullPayoff using
// 192-bit big.Float effective-annual monthly weights w_t = (1 + r)^(-t/12),
// rounding each reported month once half-away-from-zero to exact USD cents.
// When r == 0, every weight is 1 and npvSavings equals netWorthSavings to the
// exact cent.
func computeRefinanceNPVSeries(ctx context.Context, fullPayoff int, opportunityRateMillionths int64, keepPoints, refiPoints []ledgerPoint, cashOut USD) ([]USD, error) {
	npvs := make([]USD, fullPayoff+1)
	if opportunityRateMillionths == 0 {
		for m := 0; m <= fullPayoff; m++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			snap, err := refinanceSnapshotAt(m, keepPoints, refiPoints, cashOut)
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
		if m == 0 && cashOut.Cents() != 0 {
			// Extracted cash-out proceeds arrive at t=0 (weight w_0 = 1), keeping
			// month-0 NPV equity-neutral and continuous with r=0 netWorthSavings.
			term.SetInt64(cashOut.Cents())
			term.Mul(&term, &weights[0])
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

// computeRefinanceAfterTaxSeries evaluates federal after-tax payoff-equivalent
// net-worth savings for months 0..fullPayoff using exact rational big.Rat
// arithmetic rounded once half-away-from-zero to whole USD cents.
//
// Under IRC §163(h)(3), each side's cumulative deductible mortgage interest is
// scaled by min(1, acquisitionDebtLimit / openingPrincipal). Under IRC §461(g),
// refinance discountPoints are amortized ratably over newTermMonths (fully
// deducted upon refinance payoff), while unamortizedOldPoints are credited in
// full at month 0 on the refinance side and amortized ratably over
// currentRemainingMonths on the keep side (fully deducted upon keep payoff).
// When itemizing is false or marginalRateBps is 0, after-tax net-worth savings
// match pre-tax net-worth savings identically at every month.
func computeRefinanceAfterTaxSeries(ctx context.Context, fullPayoff, currentRemainingMonths, newTermMonths int, v validatedRefinance, keepSched, refiSched simulatedMortgage, cashOut USD) ([]USD, error) {
	series := make([]USD, fullPayoff+1)
	if !v.federalItemizing || v.federalRateBps == 0 {
		for m := 0; m <= fullPayoff; m++ {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			snap, err := refinanceSnapshotAt(m, keepSched.points, refiSched.points, cashOut)
			if err != nil {
				return nil, err
			}
			series[m] = snap.NetWorthSavings
		}
		return series, nil
	}

	tau := big.NewRat(v.federalRateBps, 10_000)
	keepScale := deductibleInterestScale(v.acquisitionDebtLimit.Cents(), keepSched.loan.OpeningPrincipal.Cents())
	refiScale := deductibleInterestScale(v.acquisitionDebtLimit.Cents(), refiSched.loan.OpeningPrincipal.Cents())
	newPoints := big.NewRat(v.discountPoints.Cents(), 1)
	oldPoints := big.NewRat(v.unamortizedOldPoints.Cents(), 1)

	var keepDed, refiDed, term, netTax big.Rat
	var combined big.Int
	for m := 0; m <= fullPayoff; m++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		snap, err := refinanceSnapshotAt(m, keepSched.points, refiSched.points, cashOut)
		if err != nil {
			return nil, err
		}
		kPt := keepSched.points[min(m, len(keepSched.points)-1)]
		rPt := refiSched.points[min(m, len(refiSched.points)-1)]

		// Keep deductible total: scale_k * cumInterest_k + oldPoints * alpha_k(m).
		keepDed.SetInt64(kPt.cumInterest.Cents())
		keepDed.Mul(&keepDed, keepScale)
		if v.unamortizedOldPoints.Cents() > 0 && m > 0 {
			if m >= keepSched.loan.PayoffMonth {
				keepDed.Add(&keepDed, oldPoints)
			} else {
				term.SetFrac64(int64(m), int64(currentRemainingMonths))
				term.Mul(&term, oldPoints)
				keepDed.Add(&keepDed, &term)
			}
		}

		// Refinance deductible total: scale_r * cumInterest_r + newPoints * alpha_r(m) + oldPoints (credited at month 0).
		refiDed.SetInt64(rPt.cumInterest.Cents())
		refiDed.Mul(&refiDed, refiScale)
		if v.discountPoints.Cents() > 0 && m > 0 {
			if m >= refiSched.loan.PayoffMonth {
				refiDed.Add(&refiDed, newPoints)
			} else {
				term.SetFrac64(int64(m), int64(newTermMonths))
				term.Mul(&term, newPoints)
				refiDed.Add(&refiDed, &term)
			}
		}
		if v.unamortizedOldPoints.Cents() > 0 {
			refiDed.Add(&refiDed, oldPoints)
		}

		netTax.Sub(&refiDed, &keepDed)
		netTax.Mul(&netTax, tau)
		netTaxCents, err := roundHalfAwayBigRatToInt64(&netTax)
		if err != nil {
			return nil, err
		}
		combined.SetInt64(snap.NetWorthSavings.Cents())
		combined.Add(&combined, big.NewInt(netTaxCents))
		if !combined.IsInt64() {
			return nil, contractjson.Invalid(errors.New("after-tax net-worth savings exceed signed 64-bit cents"))
		}
		series[m] = USDFromCents(combined.Int64())
	}
	return series, nil
}

func deductibleInterestScale(limitCents, openingPrincipalCents int64) *big.Rat {
	if limitCents >= openingPrincipalCents {
		return big.NewRat(1, 1)
	}
	return big.NewRat(limitCents, openingPrincipalCents)
}

func roundHalfAwayBigRatToInt64(r *big.Rat) (int64, error) {
	if r.Sign() == 0 {
		return 0, nil
	}
	absNum := new(big.Int).Abs(r.Num())
	den := r.Denom()
	twoNum := new(big.Int).Lsh(absNum, 1)
	twoNum.Add(twoNum, den)
	twoDen := new(big.Int).Lsh(den, 1)
	q := new(big.Int).Quo(twoNum, twoDen)
	if r.Sign() < 0 {
		q.Neg(q)
	}
	if !q.IsInt64() {
		return 0, contractjson.Invalid(errors.New("calculated after-tax adjustment exceeds signed 64-bit cents"))
	}
	return q.Int64(), nil
}
