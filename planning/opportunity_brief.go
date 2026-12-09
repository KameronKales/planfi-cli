package planning

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/invest"
)

// OpportunityBriefRequest configures a single-snapshot read-only household
// opportunity brief across DB-native checks and optional inline overrides.
type OpportunityBriefRequest struct {
	AsOf                string                         `json:"asOf"`
	Scenario            string                         `json:"scenario,omitempty"`
	AlertMaterialityUSD *USD                           `json:"alertMaterialityUsd,omitempty"`
	QuietMode           *bool                          `json:"quietMode,omitempty"`
	IncludeSuppressed   *bool                          `json:"includeSuppressed,omitempty"`
	CashCalendar        *CashCalendarBriefOptions      `json:"cashCalendar,omitempty"`
	RothConversion      *RothConversionBriefInput      `json:"rothConversion,omitempty"`
	DebtPayoff          *DebtPayoffBriefInput          `json:"debtPayoff,omitempty"`
	MortgageRefinance   *MortgageRefinanceBriefInput   `json:"mortgageRefinance,omitempty"`
	RMD                 *RMDBriefInput                 `json:"rmd,omitempty"`
	SocialSecurity      *SocialSecurityClaimingRequest `json:"socialSecurity,omitempty"`
	Education529        *Education529ComparisonRequest `json:"education529,omitempty"`
	HSAStrategy         *HSAStrategyComparisonRequest  `json:"hsaStrategy,omitempty"`
	HealthcareBridge    *HealthcareBridgeRequest       `json:"healthcareBridge,omitempty"`
	HouseholdRisk       *HouseholdRiskBriefInput       `json:"householdRisk,omitempty"`
	GoalFeasibility     *GoalFeasibilityBriefInput     `json:"goalFeasibility,omitempty"`
}

func (q *OpportunityBriefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                string                         `json:"asOf"`
		Scenario            *string                        `json:"scenario,omitempty"`
		AlertMaterialityUSD *USD                           `json:"alertMaterialityUsd,omitempty"`
		QuietMode           *bool                          `json:"quietMode,omitempty"`
		IncludeSuppressed   *bool                          `json:"includeSuppressed,omitempty"`
		CashCalendar        *CashCalendarBriefOptions      `json:"cashCalendar,omitempty"`
		RothConversion      *RothConversionBriefInput      `json:"rothConversion,omitempty"`
		DebtPayoff          *DebtPayoffBriefInput          `json:"debtPayoff,omitempty"`
		MortgageRefinance   *MortgageRefinanceBriefInput   `json:"mortgageRefinance,omitempty"`
		RMD                 *RMDBriefInput                 `json:"rmd,omitempty"`
		SocialSecurity      *SocialSecurityClaimingRequest `json:"socialSecurity,omitempty"`
		Education529        *Education529ComparisonRequest `json:"education529,omitempty"`
		HSAStrategy         *HSAStrategyComparisonRequest  `json:"hsaStrategy,omitempty"`
		HealthcareBridge    *HealthcareBridgeRequest       `json:"healthcareBridge,omitempty"`
		HouseholdRisk       *HouseholdRiskBriefInput       `json:"householdRisk,omitempty"`
		GoalFeasibility     *GoalFeasibilityBriefInput     `json:"goalFeasibility,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	scenario := ""
	if wire.Scenario != nil {
		if err := validScenarioID(*wire.Scenario); err != nil {
			return contractjson.At("scenario", err)
		}
		scenario = *wire.Scenario
	}
	*q = OpportunityBriefRequest{
		AsOf:                wire.AsOf,
		Scenario:            scenario,
		AlertMaterialityUSD: wire.AlertMaterialityUSD,
		QuietMode:           wire.QuietMode,
		IncludeSuppressed:   wire.IncludeSuppressed,
		CashCalendar:        wire.CashCalendar,
		RothConversion:      wire.RothConversion,
		DebtPayoff:          wire.DebtPayoff,
		MortgageRefinance:   wire.MortgageRefinance,
		RMD:                 wire.RMD,
		SocialSecurity:      wire.SocialSecurity,
		Education529:        wire.Education529,
		HSAStrategy:         wire.HSAStrategy,
		HealthcareBridge:    wire.HealthcareBridge,
		HouseholdRisk:       wire.HouseholdRisk,
		GoalFeasibility:     wire.GoalFeasibility,
	}
	return nil
}

// CashCalendarBriefOptions overrides the default single-month $0.00 reserve
// floor used for the cash_calendar section.
type CashCalendarBriefOptions struct {
	ThroughMonth string `json:"throughMonth,omitempty"`
	ReserveFloor *USD   `json:"reserveFloor,omitempty"`
}

func (o *CashCalendarBriefOptions) UnmarshalJSON(raw []byte) error {
	type wire CashCalendarBriefOptions
	return contractjson.Object(raw, (*wire)(o))
}

// RothConversionBriefInput selects a saved scenario and traditional/Roth IRA
// accounts to evaluate single-year Roth conversion headroom as of AsOf.
type RothConversionBriefInput struct {
	Scenario              string   `json:"scenario"`
	SourceID              string   `json:"sourceId"`
	DestinationID         string   `json:"destinationId"`
	Month                 int      `json:"month"`
	Amounts               []USD    `json:"amounts,omitempty"`
	RequiredTaxTreatments []string `json:"requiredTaxTreatments,omitempty"`
}

func (i *RothConversionBriefInput) UnmarshalJSON(raw []byte) error {
	type wire RothConversionBriefInput
	return contractjson.Object(raw, (*wire)(i))
}

// DebtPayoffBriefInput supplies extra monthly payment and saved/inline loans
// to evaluate avalanche interest savings as of AsOf.
type DebtPayoffBriefInput struct {
	ExtraMonthlyPayment USD                        `json:"extraMonthlyPayment"`
	SavedLoans          []SavedDebtPayoffSelection `json:"savedLoans,omitempty"`
	InlineLoans         []InlineDebtPayoffLoan     `json:"inlineLoans,omitempty"`
}

func (i *DebtPayoffBriefInput) UnmarshalJSON(raw []byte) error {
	type wire DebtPayoffBriefInput
	return contractjson.Object(raw, (*wire)(i))
}

// MortgageRefinanceBriefInput supplies a saved loanId or inline currentBalance
// and refinance offer terms to evaluate horizon net-worth savings as of AsOf.
type MortgageRefinanceBriefInput struct {
	LoanID                 string            `json:"loanId,omitempty"`
	CurrentBalance         *USD              `json:"currentBalance,omitempty"`
	CurrentAnnualRate      *float64          `json:"currentAnnualRate,omitempty"` // allow-float64: fixed nominal annual note rate fraction in [0,1] on the 0.000001 grid
	CurrentRemainingMonths *int              `json:"currentRemainingMonths,omitempty"`
	CurrentMonthlyPI       *USD              `json:"currentMonthlyPI,omitempty"`
	NewAnnualRate          float64           `json:"newAnnualRate"` // allow-float64: fixed nominal annual note rate fraction in [0,1] on the 0.000001 grid
	NewTermMonths          int               `json:"newTermMonths"`
	ClosingCostMode        string            `json:"closingCostMode"`
	ClosingCosts           USD               `json:"closingCosts"`
	DiscountPoints         *USD              `json:"discountPoints,omitempty"`
	CurrentPMI             *MortgagePMIQuote `json:"currentPMI,omitempty"`
	NewPMI                 *MortgagePMIQuote `json:"newPMI,omitempty"`
	HorizonMonths          int               `json:"horizonMonths"`
	SpecialCircumstances   []string          `json:"specialCircumstances,omitempty"`
}

func (i *MortgageRefinanceBriefInput) UnmarshalJSON(raw []byte) error {
	type wire struct {
		LoanID                 *string            `json:"loanId,omitempty"`
		CurrentBalance         *USD               `json:"currentBalance,omitempty"`
		CurrentAnnualRate      *wireDebtPayoffAPR `json:"currentAnnualRate,omitempty"`
		CurrentRemainingMonths *int               `json:"currentRemainingMonths,omitempty"`
		CurrentMonthlyPI       *USD               `json:"currentMonthlyPI,omitempty"`
		NewAnnualRate          float64            `json:"newAnnualRate"` // allow-float64: fixed nominal annual note rate fraction in [0,1] on the 0.000001 grid
		NewTermMonths          int                `json:"newTermMonths"`
		ClosingCostMode        string             `json:"closingCostMode"`
		ClosingCosts           USD                `json:"closingCosts"`
		DiscountPoints         *USD               `json:"discountPoints,omitempty"`
		CurrentPMI             *MortgagePMIQuote  `json:"currentPMI,omitempty"`
		NewPMI                 *MortgagePMIQuote  `json:"newPMI,omitempty"`
		HorizonMonths          int                `json:"horizonMonths"`
		SpecialCircumstances   []string           `json:"specialCircumstances,omitempty"`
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
	var currentRate *float64
	if w.CurrentAnnualRate != nil {
		r := float64(*w.CurrentAnnualRate)
		currentRate = &r
	}
	*i = MortgageRefinanceBriefInput{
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
		CurrentPMI:             w.CurrentPMI,
		NewPMI:                 w.NewPMI,
		HorizonMonths:          w.HorizonMonths,
		SpecialCircumstances:   w.SpecialCircumstances,
	}
	return nil
}

// RMDBriefInput selects saved household retirement accounts, a saved scenario,
// and/or inline accounts to evaluate current-year RMD/QCD obligations as of AsOf.
type RMDBriefInput struct {
	ScenarioID           string                   `json:"scenarioId,omitempty"`
	OwnerID              string                   `json:"ownerId,omitempty"`
	AccountIDs           []string                 `json:"accountIds,omitempty"`
	OwnerBirthDate       string                   `json:"ownerBirthDate,omitempty"`
	Accounts             []RMDScheduleAccount     `json:"accounts,omitempty"`
	QCDElections         []RMDScheduleQCDElection `json:"qcdElections,omitempty"`
	IncludeSavedQCDs     *bool                    `json:"includeSavedQcds,omitempty"`
	SpecialCircumstances []string                 `json:"specialCircumstances,omitempty"`
}

func (i *RMDBriefInput) UnmarshalJSON(raw []byte) error {
	type wire struct {
		ScenarioID           *string                  `json:"scenarioId,omitempty"`
		OwnerID              *string                  `json:"ownerId,omitempty"`
		AccountIDs           []string                 `json:"accountIds,omitempty"`
		OwnerBirthDate       *string                  `json:"ownerBirthDate,omitempty"`
		Accounts             []RMDScheduleAccount     `json:"accounts,omitempty"`
		QCDElections         []RMDScheduleQCDElection `json:"qcdElections,omitempty"`
		IncludeSavedQCDs     *bool                    `json:"includeSavedQcds,omitempty"`
		SpecialCircumstances []string                 `json:"specialCircumstances,omitempty"`
	}
	var w wire
	if err := contractjson.Object(raw, &w); err != nil {
		return err
	}
	if w.ScenarioID != nil && *w.ScenarioID == "" {
		return contractjson.At("scenarioId", errors.New("scenarioId must be nonblank"))
	}
	if w.OwnerID != nil && *w.OwnerID == "" {
		return contractjson.At("ownerId", errors.New("ownerId must be nonblank"))
	}
	if w.OwnerBirthDate != nil && *w.OwnerBirthDate == "" {
		return contractjson.At("ownerBirthDate", errors.New("expected Gregorian date YYYY-MM-DD"))
	}
	if w.AccountIDs != nil && len(w.AccountIDs) == 0 {
		return contractjson.At("accountIds", errors.New("supply at least one saved account id"))
	}
	if w.Accounts != nil && len(w.Accounts) == 0 {
		return contractjson.At("accounts", errors.New("supply at least one retirement account"))
	}
	out := RMDBriefInput{
		AccountIDs:           w.AccountIDs,
		Accounts:             w.Accounts,
		QCDElections:         w.QCDElections,
		IncludeSavedQCDs:     w.IncludeSavedQCDs,
		SpecialCircumstances: w.SpecialCircumstances,
	}
	if w.ScenarioID != nil {
		out.ScenarioID = *w.ScenarioID
	}
	if w.OwnerID != nil {
		out.OwnerID = *w.OwnerID
	}
	if w.OwnerBirthDate != nil {
		out.OwnerBirthDate = *w.OwnerBirthDate
	}
	*i = out
	return nil
}

// HouseholdRiskBriefInput configures optional overrides for the DB-native
// household_risk section of OpportunityBrief, mirroring AssessHouseholdRiskRequest
// minus AsOf (which is inherited from the top-level OpportunityBriefRequest.AsOf).
type HouseholdRiskBriefInput struct {
	RealEstateMarketValues      map[string]USD       `json:"realEstateMarketValues,omitempty"`
	NetWorthOverrideUSD         *USD                 `json:"netWorthOverrideUsd,omitempty"`
	UmbrellaMinCoverageUSD      *USD                 `json:"umbrellaMinCoverageUsd,omitempty"`
	UmbrellaStepUSD             *USD                 `json:"umbrellaStepUsd,omitempty"`
	MinUmbrellaCoverageRatioBps *int                 `json:"minUmbrellaCoverageRatioBps,omitempty"`
	AnnualHouseholdIncomeUSD    *USD                 `json:"annualHouseholdIncomeUsd,omitempty"`
	InsuredAnnualIncomes        map[string]USD       `json:"insuredAnnualIncomes,omitempty"`
	IncomeReplacementMultiple   *int                 `json:"incomeReplacementMultiple,omitempty"`
	TargetLifeCoverageUSD       *USD                 `json:"targetLifeCoverageUsd,omitempty"`
	TermExpiryWarningMonths     *int                 `json:"termExpiryWarningMonths,omitempty"`
	SymbolPrices                map[string]UnitPrice `json:"symbolPrices,omitempty"`
	EmployerSymbols             []string             `json:"employerSymbols,omitempty"`
	ExcludeDiversifiedSymbols   []string             `json:"excludeDiversifiedSymbols,omitempty"`
	SingleStockThresholdBps     *int                 `json:"singleStockThresholdBps,omitempty"`
	EmployerEquityThresholdBps  *int                 `json:"employerEquityThresholdBps,omitempty"`
	LiquidCashOverrideUSD       *USD                 `json:"liquidCashOverrideUsd,omitempty"`
	BaselineMonthlySpendUSD     *USD                 `json:"baselineMonthlySpendUsd,omitempty"`
	ReducedMonthlySpendUSD      *USD                 `json:"reducedMonthlySpendUsd,omitempty"`
	DiscretionaryCategories     []string             `json:"discretionaryCategories,omitempty"`
	DiscretionaryCutBps         *int                 `json:"discretionaryCutBps,omitempty"`
	DiscretionaryReductionBps   *int                 `json:"discretionaryReductionBps,omitempty"`
	TargetRunwayMonths          *int                 `json:"targetRunwayMonths,omitempty"`
}

func (i HouseholdRiskBriefInput) toAssessHouseholdRiskRequest(asOf string) AssessHouseholdRiskRequest {
	return AssessHouseholdRiskRequest{
		AsOf:                        asOf,
		RealEstateMarketValues:      i.RealEstateMarketValues,
		NetWorthOverrideUSD:         i.NetWorthOverrideUSD,
		UmbrellaMinCoverageUSD:      i.UmbrellaMinCoverageUSD,
		UmbrellaStepUSD:             i.UmbrellaStepUSD,
		MinUmbrellaCoverageRatioBps: i.MinUmbrellaCoverageRatioBps,
		AnnualHouseholdIncomeUSD:    i.AnnualHouseholdIncomeUSD,
		InsuredAnnualIncomes:        i.InsuredAnnualIncomes,
		IncomeReplacementMultiple:   i.IncomeReplacementMultiple,
		TargetLifeCoverageUSD:       i.TargetLifeCoverageUSD,
		TermExpiryWarningMonths:     i.TermExpiryWarningMonths,
		SymbolPrices:                i.SymbolPrices,
		EmployerSymbols:             i.EmployerSymbols,
		ExcludeDiversifiedSymbols:   i.ExcludeDiversifiedSymbols,
		SingleStockThresholdBps:     i.SingleStockThresholdBps,
		EmployerEquityThresholdBps:  i.EmployerEquityThresholdBps,
		LiquidCashOverrideUSD:       i.LiquidCashOverrideUSD,
		BaselineMonthlySpendUSD:     i.BaselineMonthlySpendUSD,
		ReducedMonthlySpendUSD:      i.ReducedMonthlySpendUSD,
		DiscretionaryCategories:     i.DiscretionaryCategories,
		DiscretionaryCutBps:         i.DiscretionaryCutBps,
		DiscretionaryReductionBps:   i.DiscretionaryReductionBps,
		TargetRunwayMonths:          i.TargetRunwayMonths,
	}
}

func (i *HouseholdRiskBriefInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		RealEstateMarketValues      json.RawMessage `json:"realEstateMarketValues,omitempty"`
		NetWorthOverrideUSD         *USD            `json:"netWorthOverrideUsd,omitempty"`
		UmbrellaMinCoverageUSD      *USD            `json:"umbrellaMinCoverageUsd,omitempty"`
		UmbrellaStepUSD             *USD            `json:"umbrellaStepUsd,omitempty"`
		MinUmbrellaCoverageRatioBps *int            `json:"minUmbrellaCoverageRatioBps,omitempty"`
		AnnualHouseholdIncomeUSD    *USD            `json:"annualHouseholdIncomeUsd,omitempty"`
		InsuredAnnualIncomes        json.RawMessage `json:"insuredAnnualIncomes,omitempty"`
		IncomeReplacementMultiple   *int            `json:"incomeReplacementMultiple,omitempty"`
		TargetLifeCoverageUSD       *USD            `json:"targetLifeCoverageUsd,omitempty"`
		TermExpiryWarningMonths     *int            `json:"termExpiryWarningMonths,omitempty"`
		SymbolPrices                json.RawMessage `json:"symbolPrices,omitempty"`
		EmployerSymbols             json.RawMessage `json:"employerSymbols,omitempty"`
		ExcludeDiversifiedSymbols   json.RawMessage `json:"excludeDiversifiedSymbols,omitempty"`
		SingleStockThresholdBps     *int            `json:"singleStockThresholdBps,omitempty"`
		EmployerEquityThresholdBps  *int            `json:"employerEquityThresholdBps,omitempty"`
		LiquidCashOverrideUSD       *USD            `json:"liquidCashOverrideUsd,omitempty"`
		BaselineMonthlySpendUSD     *USD            `json:"baselineMonthlySpendUsd,omitempty"`
		ReducedMonthlySpendUSD      *USD            `json:"reducedMonthlySpendUsd,omitempty"`
		DiscretionaryCategories     json.RawMessage `json:"discretionaryCategories,omitempty"`
		DiscretionaryCutBps         *int            `json:"discretionaryCutBps,omitempty"`
		DiscretionaryReductionBps   *int            `json:"discretionaryReductionBps,omitempty"`
		TargetRunwayMonths          *int            `json:"targetRunwayMonths,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}

	realEstateMarketValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	insuredAnnualIncomes, err := decodeStrictMap[USD](wire.InsuredAnnualIncomes)
	if err != nil {
		return contractjson.At("insuredAnnualIncomes", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	employerSymbols, err := decodeStrictStringSlice(wire.EmployerSymbols)
	if err != nil {
		return contractjson.At("employerSymbols", err)
	}
	excludeDiversifiedSymbols, err := decodeStrictStringSlice(wire.ExcludeDiversifiedSymbols)
	if err != nil {
		return contractjson.At("excludeDiversifiedSymbols", err)
	}
	discretionaryCategories, err := decodeStrictStringSlice(wire.DiscretionaryCategories)
	if err != nil {
		return contractjson.At("discretionaryCategories", err)
	}

	decoded := HouseholdRiskBriefInput{
		RealEstateMarketValues:      realEstateMarketValues,
		NetWorthOverrideUSD:         wire.NetWorthOverrideUSD,
		UmbrellaMinCoverageUSD:      wire.UmbrellaMinCoverageUSD,
		UmbrellaStepUSD:             wire.UmbrellaStepUSD,
		MinUmbrellaCoverageRatioBps: wire.MinUmbrellaCoverageRatioBps,
		AnnualHouseholdIncomeUSD:    wire.AnnualHouseholdIncomeUSD,
		InsuredAnnualIncomes:        insuredAnnualIncomes,
		IncomeReplacementMultiple:   wire.IncomeReplacementMultiple,
		TargetLifeCoverageUSD:       wire.TargetLifeCoverageUSD,
		TermExpiryWarningMonths:     wire.TermExpiryWarningMonths,
		SymbolPrices:                symbolPrices,
		EmployerSymbols:             employerSymbols,
		ExcludeDiversifiedSymbols:   excludeDiversifiedSymbols,
		SingleStockThresholdBps:     wire.SingleStockThresholdBps,
		EmployerEquityThresholdBps:  wire.EmployerEquityThresholdBps,
		LiquidCashOverrideUSD:       wire.LiquidCashOverrideUSD,
		BaselineMonthlySpendUSD:     wire.BaselineMonthlySpendUSD,
		ReducedMonthlySpendUSD:      wire.ReducedMonthlySpendUSD,
		DiscretionaryCategories:     discretionaryCategories,
		DiscretionaryCutBps:         wire.DiscretionaryCutBps,
		DiscretionaryReductionBps:   wire.DiscretionaryReductionBps,
		TargetRunwayMonths:          wire.TargetRunwayMonths,
	}
	canon, err := decoded.toAssessHouseholdRiskRequest("2000-01-01").Canonical()
	if err != nil {
		return err
	}
	*i = HouseholdRiskBriefInput{
		RealEstateMarketValues:      canon.RealEstateMarketValues,
		NetWorthOverrideUSD:         canon.NetWorthOverrideUSD,
		UmbrellaMinCoverageUSD:      canon.UmbrellaMinCoverageUSD,
		UmbrellaStepUSD:             canon.UmbrellaStepUSD,
		MinUmbrellaCoverageRatioBps: canon.MinUmbrellaCoverageRatioBps,
		AnnualHouseholdIncomeUSD:    canon.AnnualHouseholdIncomeUSD,
		InsuredAnnualIncomes:        canon.InsuredAnnualIncomes,
		IncomeReplacementMultiple:   canon.IncomeReplacementMultiple,
		TargetLifeCoverageUSD:       canon.TargetLifeCoverageUSD,
		TermExpiryWarningMonths:     canon.TermExpiryWarningMonths,
		SymbolPrices:                canon.SymbolPrices,
		EmployerSymbols:             canon.EmployerSymbols,
		ExcludeDiversifiedSymbols:   canon.ExcludeDiversifiedSymbols,
		SingleStockThresholdBps:     canon.SingleStockThresholdBps,
		EmployerEquityThresholdBps:  canon.EmployerEquityThresholdBps,
		LiquidCashOverrideUSD:       canon.LiquidCashOverrideUSD,
		BaselineMonthlySpendUSD:     canon.BaselineMonthlySpendUSD,
		ReducedMonthlySpendUSD:      canon.ReducedMonthlySpendUSD,
		DiscretionaryCategories:     canon.DiscretionaryCategories,
		DiscretionaryCutBps:         canon.DiscretionaryCutBps,
		DiscretionaryReductionBps:   canon.DiscretionaryReductionBps,
		TargetRunwayMonths:          canon.TargetRunwayMonths,
	}
	return nil
}

// GoalFeasibilityBriefInput configures optional overrides for the DB-native
// goal_feasibility section of OpportunityBrief, mirroring
// EvaluateGoalFeasibilityRequest minus AsOf (which is inherited from the
// top-level OpportunityBriefRequest.AsOf).
type GoalFeasibilityBriefInput struct {
	PlanID                   string               `json:"planId,omitempty"`
	GoalIDs                  []string             `json:"goalIds,omitempty"`
	IncludeLifeEventIDs      []string             `json:"includeLifeEventIds,omitempty"`
	HypotheticalLifeEventIDs []string             `json:"hypotheticalLifeEventIds,omitempty"`
	AssumptionSensitivity    *GoalSensitivitySpec `json:"assumptionSensitivity,omitempty"`
	RealEstateMarketValues   map[string]USD       `json:"realEstateMarketValues,omitempty"`
	SymbolPrices             map[string]UnitPrice `json:"symbolPrices,omitempty"`
}

func (i GoalFeasibilityBriefInput) toEvaluateGoalFeasibilityRequest(asOf string) EvaluateGoalFeasibilityRequest {
	return EvaluateGoalFeasibilityRequest{
		AsOf:                     asOf,
		PlanID:                   i.PlanID,
		GoalIDs:                  i.GoalIDs,
		IncludeLifeEventIDs:      i.IncludeLifeEventIDs,
		HypotheticalLifeEventIDs: i.HypotheticalLifeEventIDs,
		AssumptionSensitivity:    i.AssumptionSensitivity,
		RealEstateMarketValues:   i.RealEstateMarketValues,
		SymbolPrices:             i.SymbolPrices,
	}
}

func (i *GoalFeasibilityBriefInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PlanID                   *string              `json:"planId,omitempty"`
		GoalIDs                  json.RawMessage      `json:"goalIds,omitempty"`
		IncludeLifeEventIDs      json.RawMessage      `json:"includeLifeEventIds,omitempty"`
		HypotheticalLifeEventIDs json.RawMessage      `json:"hypotheticalLifeEventIds,omitempty"`
		AssumptionSensitivity    *GoalSensitivitySpec `json:"assumptionSensitivity,omitempty"`
		RealEstateMarketValues   json.RawMessage      `json:"realEstateMarketValues,omitempty"`
		SymbolPrices             json.RawMessage      `json:"symbolPrices,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	planID, err := decodeOtherAssetOptionalString("planId", wire.PlanID)
	if err != nil {
		return err
	}
	var goalIDs []string
	if len(wire.GoalIDs) > 0 {
		goalIDs, err = decodeGoalStringSlice("goalIds", wire.GoalIDs)
		if err != nil {
			return err
		}
		if len(goalIDs) == 0 {
			return contractjson.At("goalIds", errors.New("goalIds must contain at least one goal ID when supplied"))
		}
	}
	var includeEventIDs []string
	if len(wire.IncludeLifeEventIDs) > 0 {
		includeEventIDs, err = decodeGoalStringSlice("includeLifeEventIds", wire.IncludeLifeEventIDs)
		if err != nil {
			return err
		}
		if len(includeEventIDs) == 0 {
			return contractjson.At("includeLifeEventIds", errors.New("includeLifeEventIds must contain at least one life event ID when supplied"))
		}
	}
	var hypEventIDs []string
	if len(wire.HypotheticalLifeEventIDs) > 0 {
		hypEventIDs, err = decodeGoalStringSlice("hypotheticalLifeEventIds", wire.HypotheticalLifeEventIDs)
		if err != nil {
			return err
		}
		if len(hypEventIDs) == 0 {
			return contractjson.At("hypotheticalLifeEventIds", errors.New("hypotheticalLifeEventIds must contain at least one life event ID when supplied"))
		}
	}
	reValues, err := decodeStrictMap[USD](wire.RealEstateMarketValues)
	if err != nil {
		return contractjson.At("realEstateMarketValues", err)
	}
	symbolPrices, err := decodeStrictMap[UnitPrice](wire.SymbolPrices)
	if err != nil {
		return contractjson.At("symbolPrices", err)
	}
	decoded := GoalFeasibilityBriefInput{
		PlanID:                   planID,
		GoalIDs:                  goalIDs,
		IncludeLifeEventIDs:      includeEventIDs,
		HypotheticalLifeEventIDs: hypEventIDs,
		AssumptionSensitivity:    wire.AssumptionSensitivity,
		RealEstateMarketValues:   reValues,
		SymbolPrices:             symbolPrices,
	}
	canon, err := decoded.toEvaluateGoalFeasibilityRequest("2000-01-01").Canonical()
	if err != nil {
		return err
	}
	*i = GoalFeasibilityBriefInput{
		PlanID:                   canon.PlanID,
		GoalIDs:                  canon.GoalIDs,
		IncludeLifeEventIDs:      canon.IncludeLifeEventIDs,
		HypotheticalLifeEventIDs: canon.HypotheticalLifeEventIDs,
		AssumptionSensitivity:    canon.AssumptionSensitivity,
		RealEstateMarketValues:   canon.RealEstateMarketValues,
		SymbolPrices:             canon.SymbolPrices,
	}
	return nil
}

// OpportunityBriefResult reports snapshot-consistent, urgency-prioritized
// household opportunities and per-section completeness without summing
// heterogeneous dollar units across domains.
type OpportunityBriefResult struct {
	AsOf                    string                       `json:"asOf"`
	SnapshotDigest          string                       `json:"snapshotDigest"`
	Sections                []OpportunitySectionSummary  `json:"sections"`
	Opportunities           []OpportunityItem            `json:"opportunities"`
	MandateApplied          *MandateHydrationInfo        `json:"mandateApplied,omitempty"`
	QuietSummary            *OpportunityQuietModeSummary `json:"quietSummary,omitempty"`
	SuppressedOpportunities []SuppressedOpportunityItem  `json:"suppressedOpportunities,omitempty"`
}

// OpportunitySuppressionReason identifies the mutually exclusive reason an
// OpportunityItem was suppressed when OpportunityBrief runs with quietMode.
type OpportunitySuppressionReason string

const (
	OpportunitySuppressionReasonResolved     OpportunitySuppressionReason = "exception_resolved"
	OpportunitySuppressionReasonAcknowledged OpportunitySuppressionReason = "exception_acknowledged"
	OpportunitySuppressionReasonSnoozed      OpportunitySuppressionReason = "exception_snoozed"
	OpportunitySuppressionReasonMateriality  OpportunitySuppressionReason = "below_materiality"
)

// OpportunityQuietModeSummary reports deterministic filtering counts when
// OpportunityBrief runs with quietMode enabled.
type OpportunityQuietModeSummary struct {
	Enabled                 bool `json:"enabled"`
	TotalBeforeFiltering    int  `json:"totalBeforeFiltering"`
	RemainingCount          int  `json:"remainingCount"`
	SuppressedCount         int  `json:"suppressedCount"`
	SuppressedBySnooze      int  `json:"suppressedBySnooze"`
	SuppressedByAcknowledge int  `json:"suppressedByAcknowledge"`
	SuppressedByResolve     int  `json:"suppressedByResolve"`
	SuppressedByMateriality int  `json:"suppressedByMateriality"`
	MaterialityThresholdUSD *USD `json:"materialityThresholdUsd,omitempty"`
}

// SuppressedOpportunityItem pairs an OpportunityItem filtered out under
// quietMode with its mutually exclusive suppression reason and optional
// exception metadata.
type SuppressedOpportunityItem struct {
	Item          OpportunityItem              `json:"item"`
	Reason        OpportunitySuppressionReason `json:"reason"`
	SnoozedUntil  string                       `json:"snoozedUntil,omitempty"`
	ExceptionNote string                       `json:"exceptionNote,omitempty"`
}

// OpportunitySectionSummary reports one domain's completeness status, count of
// emitted items, optional domain-native headline metric, and diagnostics.
type OpportunitySectionSummary struct {
	Section          string                  `json:"section"`
	Status           string                  `json:"status"`
	OpportunityCount int                     `json:"opportunityCount"`
	HeadlineMetric   *OpportunityMetric      `json:"headlineMetric,omitempty"`
	DetailOp         string                  `json:"detailOp"`
	Diagnostics      []OpportunityDiagnostic `json:"diagnostics"`
}

// OpportunityMetric pairs a domain-specific metric kind with a known/unknown USD value.
type OpportunityMetric struct {
	Kind  string  `json:"kind"`
	Value Balance `json:"value"`
}

// OpportunityDiagnostic explains why a section is incomplete, insufficient,
// unsupported, not applicable, or not yet connected.
type OpportunityDiagnostic struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// OpportunityItem describes one prioritized, quantified opportunity from an
// existing engine calculator with explicit caveats and follow-up operation name.
type OpportunityItem struct {
	ID               string            `json:"id"`
	Section          string            `json:"section"`
	Kind             string            `json:"kind"`
	PriorityTier     string            `json:"priorityTier"`
	PriorityRank     int               `json:"priorityRank"`
	Title            string            `json:"title"`
	Summary          string            `json:"summary"`
	Metric           OpportunityMetric `json:"metric"`
	Date             string            `json:"date,omitempty"`
	Caveats          []string          `json:"caveats"`
	DetailOp         string            `json:"detailOp"`
	BelowMateriality bool              `json:"belowMateriality,omitempty"`
}

type opportunityWork struct {
	item            OpportunityItem
	isOverdraft     bool
	tlhHasConflicts bool
}

type validatedOpportunityBriefInput struct {
	lookbackFrom             string
	forwardThrough           string
	asOfDate                 time.Time
	asOfUTC                  time.Time
	month                    string
	throughMonth             string
	reserveFloor             USD
	hasExplicitReserveFloor  bool
	hasExplicitAlertMaterial bool
	quietMode                bool
	includeSuppressed        bool
}

func validateOpportunityBriefRequest(req OpportunityBriefRequest) (validatedOpportunityBriefInput, error) {
	var zero validatedOpportunityBriefInput
	lookbackFrom, forwardThrough, err := screenAsOfDates(req.AsOf)
	if err != nil {
		return zero, err
	}
	asOfDate, err := time.Parse(time.DateOnly, req.AsOf)
	if err != nil || asOfDate.Year() < 1900 || asOfDate.Year() > 2199 {
		return zero, contractjson.At("asOf", errors.New("supply asOf as YYYY-MM-DD from 1900 through 2199"))
	}
	asOfUTC := time.Date(asOfDate.Year(), asOfDate.Month(), asOfDate.Day(), 12, 0, 0, 0, time.UTC)
	month := req.AsOf[:7]

	throughMonth := month
	reserveFloor := USD{}
	hasExplicitReserveFloor := false
	if req.CashCalendar != nil {
		if req.CashCalendar.ThroughMonth != "" {
			throughMonth = req.CashCalendar.ThroughMonth
		}
		if req.CashCalendar.ReserveFloor != nil {
			if req.CashCalendar.ReserveFloor.Cents() < 0 {
				return zero, contractjson.At("cashCalendar", contractjson.At("reserveFloor", errors.New("reserveFloor must be nonnegative")))
			}
			reserveFloor = *req.CashCalendar.ReserveFloor
			hasExplicitReserveFloor = true
		}
	}

	if req.AlertMaterialityUSD != nil && req.AlertMaterialityUSD.Cents() < 0 {
		return zero, contractjson.At("alertMaterialityUsd", errors.New("alertMaterialityUsd must be nonnegative"))
	}
	hasExplicitAlertMateriality := req.AlertMaterialityUSD != nil

	quietMode := req.QuietMode != nil && *req.QuietMode
	includeSuppressed := req.IncludeSuppressed != nil && *req.IncludeSuppressed
	if includeSuppressed && !quietMode {
		return zero, contractjson.At("includeSuppressed", errors.New("includeSuppressed requires quietMode to be true"))
	}

	if req.Scenario != "" {
		if err := validScenarioID(req.Scenario); err != nil {
			return zero, contractjson.At("scenario", err)
		}
	}

	if req.RothConversion != nil {
		if err := validScenarioID(req.RothConversion.Scenario); err != nil {
			return zero, contractjson.At("rothConversion", contractjson.At("scenario", err))
		}
	}

	return validatedOpportunityBriefInput{
		lookbackFrom:             lookbackFrom,
		forwardThrough:           forwardThrough,
		asOfDate:                 asOfDate,
		asOfUTC:                  asOfUTC,
		month:                    month,
		throughMonth:             throughMonth,
		reserveFloor:             reserveFloor,
		hasExplicitReserveFloor:  hasExplicitReserveFloor,
		hasExplicitAlertMaterial: hasExplicitAlertMateriality,
		quietMode:                quietMode,
		includeSuppressed:        includeSuppressed,
	}, nil
}

// OpportunityBrief evaluates all available household domains inside one
// read-only snapshot transaction and returns prioritized opportunities with
// explicit per-section completeness semantics.
func (h *Household) OpportunityBrief(ctx context.Context, req OpportunityBriefRequest) (OpportunityBriefResult, error) {
	var empty OpportunityBriefResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if _, err := validateOpportunityBriefRequest(req); err != nil {
		return empty, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (OpportunityBriefResult, error) {
		return opportunityBriefWithPathTx(ctx, tx, h.path, req)
	})
}

func opportunityBriefTx(
	ctx context.Context,
	tx household.Reader,
	req OpportunityBriefRequest,
) (OpportunityBriefResult, error) {
	return opportunityBriefWithPathTx(ctx, tx, "", req)
}

func opportunityBriefWithPathTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req OpportunityBriefRequest,
) (OpportunityBriefResult, error) {
	var empty OpportunityBriefResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if tx == nil {
		return empty, contractjson.Invalid(errors.New("household reader is required"))
	}
	v, err := validateOpportunityBriefRequest(req)
	if err != nil {
		return empty, err
	}
	lookbackFrom := v.lookbackFrom
	forwardThrough := v.forwardThrough
	asOfDate := v.asOfDate
	asOfUTC := v.asOfUTC
	month := v.month
	throughMonth := v.throughMonth
	reserveFloor := v.reserveFloor
	hasExplicitReserveFloor := v.hasExplicitReserveFloor
	hasExplicitAlertMateriality := v.hasExplicitAlertMaterial
	quietMode := v.quietMode
	includeSuppressed := v.includeSuppressed

	state, err := stateSummaryTx(tx)
	if err != nil {
		return empty, err
	}
	budgetPlan, err := budget.Records(ctx, tx)
	if err != nil {
		return empty, err
	}
	briefScenario, err := resolveBriefScenario(tx, req.Scenario, asOfUTC)
	if err != nil {
		return empty, err
	}

	var (
		mandateLoaded  bool
		mandateEnv     *VersionedEnvelope[HouseholdMandate]
		mandateFound   bool
		hydratedFields []string
	)
	resolveMandate := func() (*VersionedEnvelope[HouseholdMandate], bool, error) {
		if mandateLoaded {
			return mandateEnv, mandateFound, nil
		}
		env, ok, err := readMandateAsOfTx(tx, req.AsOf)
		if err != nil {
			return nil, false, err
		}
		mandateLoaded = true
		mandateEnv = env
		mandateFound = ok
		return mandateEnv, mandateFound, nil
	}

	effectiveReserveFloor := reserveFloor
	effectiveAlertMateriality := req.AlertMaterialityUSD
	if !hasExplicitReserveFloor || !hasExplicitAlertMateriality {
		env, ok, err := resolveMandate()
		if err != nil {
			return empty, err
		}
		if ok {
			if !hasExplicitReserveFloor {
				effectiveReserveFloor = env.Payload.CashReserveFloor
				hydratedFields = append(hydratedFields, "cashCalendar.reserveFloor")
			}
			if !hasExplicitAlertMateriality {
				m := env.Payload.AlertMaterialityUSD
				effectiveAlertMateriality = &m
				hydratedFields = append(hydratedFields, "alertMaterialityUsd")
			}
		}
	}

	sections := make([]OpportunitySectionSummary, 0, 14)
	var work []opportunityWork

	// 1. cash_calendar
	secCash, cashItems, err := briefCashCalendar(ctx, budgetPlan, month, throughMonth, effectiveReserveFloor)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secCash)
	work = append(work, cashItems...)

	// 2. bill_variance
	secBill, billItems, err := briefBillVariance(ctx, budgetPlan, month, req.AsOf)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secBill)
	work = append(work, billItems...)

	// 3. tax_loss_harvesting
	secTLH, tlhItems, err := briefTaxLossHarvesting(ctx, tx, req.AsOf, lookbackFrom, forwardThrough)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secTLH)
	work = append(work, tlhItems...)

	// 4. roth_conversion
	secRoth, rothItems, err := briefRothConversion(ctx, tx, asOfDate, asOfUTC, briefScenario, req.RothConversion)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secRoth)
	work = append(work, rothItems...)

	// 5. debt_payoff
	secDebt, debtItems, err := briefDebtPayoff(ctx, budgetPlan, req.AsOf, req.DebtPayoff)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secDebt)
	work = append(work, debtItems...)

	// 6. mortgage_refinance
	secRefi, refiItems, err := briefMortgageRefinance(ctx, budgetPlan, req.AsOf, req.MortgageRefinance)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secRefi)
	work = append(work, refiItems...)

	// 7. rmd_qcd
	secRMD, rmdItems, err := briefRMDQCD(ctx, tx, asOfDate, asOfUTC, briefScenario, req.RMD)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secRMD)
	work = append(work, rmdItems...)

	// 8. social_security
	secSS, ssItems, err := briefSocialSecurity(ctx, tx, briefScenario, req.SocialSecurity)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secSS)
	work = append(work, ssItems...)

	// 9. education_529
	sec529, eduItems, err := briefEducation529(ctx, tx, req.AsOf, asOfDate, req.Education529)
	if err != nil {
		return empty, err
	}
	sections = append(sections, sec529)
	work = append(work, eduItems...)

	// 10. hsa_strategy
	secHSA, hsaItems, err := briefHSAStrategy(ctx, tx, asOfDate, briefScenario, req.HSAStrategy)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secHSA)
	work = append(work, hsaItems...)

	// 11. healthcare_bridge
	secHB, hbItems, err := briefHealthcareBridge(ctx, tx, briefScenario, req.HealthcareBridge)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secHB)
	work = append(work, hbItems...)

	// 12. household_risk
	secRisk, riskItems, riskHydrated, err := briefHouseholdRisk(ctx, tx, req.AsOf, req.HouseholdRisk, resolveMandate)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secRisk)
	work = append(work, riskItems...)
	hydratedFields = append(hydratedFields, riskHydrated...)

	// 13. goal_feasibility
	secGoals, goalItems, err := briefGoalFeasibility(ctx, tx, dbPath, req.AsOf, req.GoalFeasibility)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secGoals)
	work = append(work, goalItems...)

	// 14. tax_year_position
	secTaxYear, taxYearItems, err := briefTaxYearPosition(ctx, tx, asOfDate.Year(), req.AsOf)
	if err != nil {
		return empty, err
	}
	sections = append(sections, secTaxYear)
	work = append(work, taxYearItems...)

	sortOpportunityWork(work)

	var (
		opportunities           []OpportunityItem
		quietSummary            *OpportunityQuietModeSummary
		suppressedOpportunities []SuppressedOpportunityItem
	)
	if !quietMode {
		opportunities = make([]OpportunityItem, len(work))
		for i, w := range work {
			item := w.item
			if effectiveAlertMateriality != nil && isOpportunityBelowMateriality(item.Metric, effectiveAlertMateriality.Cents()) {
				item.BelowMateriality = true
			}
			opportunities[i] = item
		}
	} else {
		exceptions, err := readActiveExceptionStatesTx(tx)
		if err != nil {
			return empty, err
		}
		summary := OpportunityQuietModeSummary{
			Enabled:              true,
			TotalBeforeFiltering: len(work),
		}
		if effectiveAlertMateriality != nil {
			m := *effectiveAlertMateriality
			summary.MaterialityThresholdUSD = &m
		}
		opportunities = make([]OpportunityItem, 0, len(work))
		countsBySection := make(map[string]int, len(sections))
		for _, w := range work {
			item := w.item
			if effectiveAlertMateriality != nil && isOpportunityBelowMateriality(item.Metric, effectiveAlertMateriality.Cents()) {
				item.BelowMateriality = true
			}

			var (
				reason        OpportunitySuppressionReason
				snoozedUntil  string
				exceptionNote string
			)
			if ex, ok := exceptions[item.ID]; ok {
				switch ex.Status {
				case ExceptionStatusResolved:
					reason = OpportunitySuppressionReasonResolved
					exceptionNote = ex.Note
					summary.SuppressedByResolve++
				case ExceptionStatusAcknowledged:
					reason = OpportunitySuppressionReasonAcknowledged
					exceptionNote = ex.Note
					summary.SuppressedByAcknowledge++
				case ExceptionStatusSnoozed:
					if req.AsOf < ex.SnoozedUntil {
						reason = OpportunitySuppressionReasonSnoozed
						snoozedUntil = ex.SnoozedUntil
						exceptionNote = ex.Note
						summary.SuppressedBySnooze++
					}
				}
			}
			if reason == "" && item.BelowMateriality && !w.isOverdraft {
				reason = OpportunitySuppressionReasonMateriality
				summary.SuppressedByMateriality++
			}

			if reason != "" {
				summary.SuppressedCount++
				if includeSuppressed {
					suppressedOpportunities = append(suppressedOpportunities, SuppressedOpportunityItem{
						Item:          item,
						Reason:        reason,
						SnoozedUntil:  snoozedUntil,
						ExceptionNote: exceptionNote,
					})
				}
				continue
			}

			opportunities = append(opportunities, item)
			countsBySection[item.Section]++
		}
		summary.RemainingCount = len(opportunities)
		for i := range sections {
			sections[i].OpportunityCount = countsBySection[sections[i].Section]
		}
		quietSummary = &summary
	}

	var mandateApplied *MandateHydrationInfo
	if len(hydratedFields) > 0 && mandateEnv != nil {
		slices.Sort(hydratedFields)
		mandateApplied = &MandateHydrationInfo{
			Revision:       mandateEnv.Revision,
			EffectiveAt:    mandateEnv.EffectiveAt,
			HydratedFields: hydratedFields,
		}
	}

	return OpportunityBriefResult{
		AsOf:                    req.AsOf,
		SnapshotDigest:          state.Digest,
		Sections:                sections,
		Opportunities:           opportunities,
		MandateApplied:          mandateApplied,
		QuietSummary:            quietSummary,
		SuppressedOpportunities: suppressedOpportunities,
	}, nil
}

func briefCashCalendar(ctx context.Context, p budget.Plan, month, throughMonth string, reserveFloor USD) (OpportunitySectionSummary, []opportunityWork, error) {
	cal, err := calendarFor(ctx, p, month, throughMonth, reserveFloor)
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("cashCalendar", err)
	}
	sec := OpportunitySectionSummary{
		Section:     "cash_calendar",
		DetailOp:    "budget-calendar",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if cal.Reserve == nil {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "missing_opening_cash",
			Message: "Record opening cash in Budget to project daily cash runway and reserve breaches.",
		}}
		return sec, nil, nil
	}
	firstDay := cal.Days[0].Date
	lastDay := cal.Days[len(cal.Days)-1].Date
	partial := cal.Reserve.From > firstDay || cal.Reserve.Through < lastDay
	if partial {
		sec.Status = "incomplete"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "partial_calendar_coverage",
			Message: fmt.Sprintf("Opening cash covers %s through %s of the %s..%s calendar window.", cal.Reserve.From, cal.Reserve.Through, firstDay, lastDay),
		}}
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "lowest_projected_cash",
			Value: Balance{},
		}
	} else {
		sec.Status = "ready"
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "lowest_projected_cash",
			Value: KnownBalance(cal.Reserve.LowestCash),
		}
	}

	items := make([]opportunityWork, 0, len(cal.Reserve.Breaches))
	for _, b := range cal.Reserve.Breaches {
		overdraft := b.LowestCash.Cents() < 0
		caveats := []string{}
		if overdraft {
			caveats = append(caveats, "cash_overdraft")
		}
		if b.RecoveredOn == "" {
			caveats = append(caveats, "unrecovered_in_horizon")
		}
		recovery := " (does not recover in horizon)"
		if b.RecoveredOn != "" {
			recovery = fmt.Sprintf(" (recovers %s)", b.RecoveredOn)
		}
		title := fmt.Sprintf("Reserve floor breach starting %s", b.From)
		if overdraft {
			title = fmt.Sprintf("Projected cash overdraft starting %s", b.From)
		}
		summary := fmt.Sprintf("Projected cash drops to %s (peak gap %s below %s floor) from %s through %s%s.",
			formatBriefUSD(b.LowestCash), formatBriefUSD(b.PeakGap), formatBriefUSD(reserveFloor), b.From, b.Through, recovery)
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("cash_calendar:breach:%s", b.From),
				Section:      "cash_calendar",
				Kind:         "cash_reserve_breach",
				PriorityTier: "liquidity_risk",
				PriorityRank: 1,
				Title:        title,
				Summary:      summary,
				Metric: OpportunityMetric{
					Kind:  "reserve_peak_gap",
					Value: KnownBalance(b.PeakGap),
				},
				Date:     b.From,
				Caveats:  caveats,
				DetailOp: "budget-calendar",
			},
			isOverdraft: overdraft,
		})
	}
	sec.OpportunityCount = len(items)
	return sec, items, nil
}

func briefBillVariance(ctx context.Context, p budget.Plan, month, asOf string) (OpportunitySectionSummary, []opportunityWork, error) {
	report, err := billVarianceWithPlan(ctx, p, month, asOf, true, defaultBillVarianceWindowDays)
	if err != nil {
		return OpportunitySectionSummary{}, nil, err
	}
	sec := OpportunitySectionSummary{
		Section:     "bill_variance",
		DetailOp:    "bill-variance",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if len(report.Items) == 0 {
		sec.Status = "not_applicable"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "no_scheduled_bills",
			Message: fmt.Sprintf("No scheduled Budget bills occur in %s.", month),
		}}
		return sec, nil, nil
	}
	hasDueBill := false
	for _, it := range report.Items {
		if it.ScheduledDate <= asOf {
			hasDueBill = true
			break
		}
	}
	if hasDueBill && report.EvidenceStatus == "no_bank_postings" {
		sec.Status = "insufficient_input"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "no_bank_postings_for_month",
			Message: fmt.Sprintf("No imported bank postings exist in %s through %s to reconcile due bills.", month, asOf),
		}}
		return sec, nil, nil
	}

	sec.Status = "ready"
	var items []opportunityWork
	for _, it := range report.Items {
		switch it.Status {
		case "missing_past_due":
			items = append(items, opportunityWork{
				item: OpportunityItem{
					ID:           fmt.Sprintf("bill_variance:missing:%s:%s", it.EntryID, it.ScheduledDate),
					Section:      "bill_variance",
					Kind:         "bill_missing_past_due",
					PriorityTier: "cash_flow_variance",
					PriorityRank: 3,
					Title:        fmt.Sprintf("Past-due scheduled bill: %s", it.Name),
					Summary:      fmt.Sprintf("%s (%s) scheduled for %s has no matched bank posting through %s.", it.Name, formatBriefUSD(it.Scheduled), it.ScheduledDate, asOf),
					Metric: OpportunityMetric{
						Kind:  "scheduled_bill_amount",
						Value: KnownBalance(it.Scheduled),
					},
					Date:     it.ScheduledDate,
					Caveats:  []string{},
					DetailOp: "bill-variance",
				},
			})
		case "amount_changed":
			variance, ok := it.Variance.Value()
			if !ok || variance.Cents() == 0 {
				continue
			}
			actual, _ := it.Actual.Value()
			items = append(items, opportunityWork{
				item: OpportunityItem{
					ID:           fmt.Sprintf("bill_variance:changed:%s:%s", it.EntryID, it.ScheduledDate),
					Section:      "bill_variance",
					Kind:         "bill_amount_changed",
					PriorityTier: "cash_flow_variance",
					PriorityRank: 3,
					Title:        fmt.Sprintf("Bill amount changed: %s", it.Name),
					Summary:      fmt.Sprintf("%s posted at %s vs. %s scheduled on %s (%s).", it.Name, formatBriefUSD(actual), formatBriefUSD(it.Scheduled), it.ScheduledDate, formatSignedBriefUSD(variance)),
					Metric: OpportunityMetric{
						Kind:  "bill_variance_signed",
						Value: KnownBalance(variance),
					},
					Date:     it.ScheduledDate,
					Caveats:  []string{},
					DetailOp: "bill-variance",
				},
			})
		}
	}
	sec.OpportunityCount = len(items)
	return sec, items, nil
}

func briefTaxLossHarvesting(ctx context.Context, tx household.Reader, asOf, lookbackFrom, forwardThrough string) (OpportunitySectionSummary, []opportunityWork, error) {
	res, err := screenTaxLossHarvestingTx(ctx, tx, asOf, lookbackFrom, forwardThrough, tlhScreenOptions{})
	if err != nil {
		return OpportunitySectionSummary{}, nil, err
	}
	sec := OpportunitySectionSummary{
		Section:  "tax_loss_harvesting",
		DetailOp: "screen-tax-loss-harvesting",
		HeadlineMetric: &OpportunityMetric{
			Kind:  "gross_unrealized_loss",
			Value: res.GrossLoss,
		},
		Diagnostics: []OpportunityDiagnostic{},
	}
	if res.ValuationStatus == "complete" {
		sec.Status = "ready"
	} else {
		sec.Status = "incomplete"
		seen := map[string]bool{}
		for _, issue := range res.Issues {
			if issue.Scope != "valuation" || seen[issue.Code] {
				continue
			}
			seen[issue.Code] = true
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    issue.Code,
				Message: tlhValuationDiagnosticMessage(issue.Code),
			})
		}
	}

	items := make([]opportunityWork, 0, len(res.Candidates))
	for _, c := range res.Candidates {
		loss := USDFromCents(-c.UnrealizedGainLoss.Cents())
		caveats := []string{
			"gross_loss_not_after_tax_savings",
			"saved_same_symbol_lookback_only",
		}
		hasConflicts := len(c.Conflicts) > 0
		hasIRADisallowance := false
		if hasConflicts {
			caveats = append(caveats, "wash_sale_lookback_conflict")
			for _, cf := range c.Conflicts {
				if cf.PotentialTreatment == "ira_permanent_disallowance" {
					hasIRADisallowance = true
					break
				}
			}
			if hasIRADisallowance {
				caveats = append(caveats, "ira_permanent_disallowance_risk")
			}
		}
		conflictNote := "no saved 30-day same-symbol wash-sale conflicts"
		if hasConflicts {
			conflictNote = fmt.Sprintf("%d saved 30-day wash-sale conflict(s)", len(c.Conflicts))
			if hasIRADisallowance {
				conflictNote += " including IRA permanent disallowance risk"
			}
		}
		summary := fmt.Sprintf("%s lot %s in %s has %s gross unrealized %s loss (basis %s, value %s; %s).",
			c.Symbol, c.LotID, c.AccountID, formatBriefUSD(loss), c.Term, formatBriefUSD(c.CostBasis), formatBriefUSD(c.MarketValue), conflictNote)
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("tax_loss_harvesting:lot:%s:%s", c.AccountID, c.LotID),
				Section:      "tax_loss_harvesting",
				Kind:         "tlh_harvest_candidate",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        fmt.Sprintf("Tax-loss harvest candidate: %s (%s)", c.Symbol, c.AccountID),
				Summary:      summary,
				Metric: OpportunityMetric{
					Kind:  "gross_unrealized_loss",
					Value: KnownBalance(loss),
				},
				Caveats:  caveats,
				DetailOp: "screen-tax-loss-harvesting",
			},
			tlhHasConflicts: hasConflicts,
		})
	}
	sec.OpportunityCount = len(items)
	return sec, items, nil
}

func tlhValuationDiagnosticMessage(code string) string {
	switch code {
	case "undated_account":
		return "One or more active brokerage accounts lack a dated statement on or before asOf."
	case "older_statement":
		return "One or more active brokerage accounts use a statement dated earlier than asOf."
	case "unitemized_balance":
		return "One or more active brokerage accounts have an unitemized or unknown balance."
	case "untracked_holding":
		return "One or more taxable holdings lack tracked lot records."
	case "missing_basis":
		return "One or more taxable holdings are missing cost basis."
	case "missing_quote":
		return "One or more taxable equity lots are missing a saved quote."
	case "stale_quote":
		return "One or more taxable equity lots have a quote dated earlier than asOf."
	case "future_quote":
		return "One or more taxable equity lots have a quote dated after asOf."
	default:
		return fmt.Sprintf("Tax-loss harvesting valuation is incomplete (%s).", code)
	}
}

func briefRothConversion(ctx context.Context, tx household.Reader, asOfDate, asOfUTC time.Time, sc resolvedBriefScenario, in *RothConversionBriefInput) (OpportunitySectionSummary, []opportunityWork, error) {
	if in == nil {
		return briefRothConversionAuto(ctx, asOfDate, sc)
	}
	s, err := invest.EffectiveScenario(tx, in.Scenario, asOfUTC)
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return OpportunitySectionSummary{}, nil, &locatedError{
				pointer: "/rothConversion/scenario",
				cause:   err,
			}
		}
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("rothConversion", err)
	}
	plan, err := decodeStoredPlan(s.Input)
	if err != nil {
		return OpportunitySectionSummary{}, nil, err
	}
	res, err := CompareRothConversions(ctx, RothConversionComparisonRequest{
		Plan:                  plan,
		SourceID:              in.SourceID,
		DestinationID:         in.DestinationID,
		Month:                 in.Month,
		Amounts:               in.Amounts,
		RequiredTaxTreatments: in.RequiredTaxTreatments,
		hasPlan:               true,
	})
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("rothConversion", err)
	}
	sec, items := formatRothConversionBriefResult(res, in.SourceID, in.DestinationID, nil)
	return sec, items, nil
}

func formatRothConversionBriefResult(res RothConversionComparisonResult, sourceID, destinationID string, extraCaveats []string) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "roth_conversion",
		DetailOp:    "compare-roth-conversions",
		Diagnostics: []OpportunityDiagnostic{},
	}
	switch res.Status {
	case "insufficient_input":
		sec.Status = "insufficient_input"
		for _, issue := range res.Issues {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    issue.Code,
				Message: issue.Message,
			})
		}
		return sec, nil
	case "unsupported":
		sec.Status = "unsupported"
		for _, issue := range res.Issues {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    issue.Code,
				Message: issue.Message,
			})
		}
		return sec, nil
	}

	sec.Status = "ready"
	var selected *RothConversionCandidate
	acaAlreadyAbove := false
	for idx := range res.Candidates {
		c := &res.Candidates[idx]
		if c.Status == "evaluated" && slices.Contains(c.Reasons, "all_caps") {
			selected = c
			break
		}
	}
	if selected == nil {
		marketplaceAbove := slices.ContainsFunc(res.Thresholds, func(th RothConversionThreshold) bool {
			return th.Kind == "marketplace_400_fpl" && th.Status == "already_above"
		})
		if marketplaceAbove {
			for idx := range res.Candidates {
				c := &res.Candidates[idx]
				if c.Status == "evaluated" && c.Amount.Cents() > 0 &&
					(slices.Contains(c.Reasons, "ordinary_bracket") || slices.Contains(c.Reasons, "medicare_irmaa")) {
					selected = c
					acaAlreadyAbove = true
					break
				}
			}
		}
	}

	headroom := USD{}
	if selected != nil {
		headroom = selected.Amount
	}
	sec.HeadlineMetric = &OpportunityMetric{
		Kind:  "gross_conversion_headroom",
		Value: KnownBalance(headroom),
	}
	if selected == nil || headroom.Cents() <= 0 {
		return sec, nil
	}

	caveats := []string{"excludes_state_tax_niit_preferential_gains_itemized"}
	if acaAlreadyAbove {
		caveats = append(caveats, "marketplace_400_fpl_already_above")
	}
	for _, c := range extraCaveats {
		if !slices.Contains(caveats, c) {
			caveats = append(caveats, c)
		}
	}
	taxNote := ""
	if selected.DeltaFederalIncomeTax != nil {
		taxNote = fmt.Sprintf(" (+%s est. federal tax)", formatBriefUSD(*selected.DeltaFederalIncomeTax))
	}
	item := opportunityWork{
		item: OpportunityItem{
			ID:           fmt.Sprintf("roth_conversion:headroom:%d:%s:%s", res.IncomeYear, sourceID, destinationID),
			Section:      "roth_conversion",
			Kind:         "roth_conversion_headroom",
			PriorityTier: "tax_optimization",
			PriorityRank: 4,
			Title:        fmt.Sprintf("Roth conversion headroom (%d): %s -> %s", res.IncomeYear, sourceID, destinationID),
			Summary:      fmt.Sprintf("Up to %s gross conversion headroom in %d%s from %s to %s.", formatBriefUSD(headroom), res.IncomeYear, taxNote, sourceID, destinationID),
			Metric: OpportunityMetric{
				Kind:  "gross_conversion_headroom",
				Value: KnownBalance(headroom),
			},
			Caveats:  caveats,
			DetailOp: "compare-roth-conversions",
		},
	}
	sec.OpportunityCount = 1
	return sec, []opportunityWork{item}
}

func briefDebtPayoff(ctx context.Context, p budget.Plan, asOf string, in *DebtPayoffBriefInput) (OpportunitySectionSummary, []opportunityWork, error) {
	if in == nil {
		return briefDebtPayoffAuto(ctx, p, asOf, USD{})
	}
	if len(in.SavedLoans) == 0 && len(in.InlineLoans) == 0 {
		if in.ExtraMonthlyPayment.Cents() < 0 {
			return OpportunitySectionSummary{}, nil, contractjson.At("debtPayoff", contractjson.At("extraMonthlyPayment", errors.New("extraMonthlyPayment must be nonnegative")))
		}
		return briefDebtPayoffAuto(ctx, p, asOf, in.ExtraMonthlyPayment)
	}
	res, err := compareDebtPayoffWithPlan(ctx, p, CompareDebtPayoffRequest{
		AsOf:                asOf,
		ExtraMonthlyPayment: in.ExtraMonthlyPayment,
		SavedLoans:          in.SavedLoans,
		InlineLoans:         in.InlineLoans,
	})
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("debtPayoff", err)
	}
	sec, items := formatDebtPayoffBriefResult(res)
	return sec, items, nil
}

func formatDebtPayoffBriefResult(res CompareDebtPayoffReport) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "debt_payoff",
		DetailOp:    "compare-debt-payoff",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if res.Avalanche.Status != DebtPayoffPaidOff {
		sec.Status = "incomplete"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    fmt.Sprintf("avalanche_%s", res.Avalanche.Status),
			Message: fmt.Sprintf("Avalanche strategy did not pay off all selected loans (%s).", res.Avalanche.Status),
		}}
		return sec, nil
	}
	if res.Baseline.Status != DebtPayoffPaidOff {
		sec.Status = "incomplete"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "baseline_not_paid_off",
			Message: fmt.Sprintf("Minimums-only baseline did not pay off (%s), while avalanche pays off by %s.", res.Baseline.Status, *res.Avalanche.DebtFreeMonth),
		}}
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "lifetime_interest_savings_nominal",
			Value: Balance{},
		}
		item := opportunityWork{
			item: OpportunityItem{
				ID:           "debt_payoff:avalanche",
				Section:      "debt_payoff",
				Kind:         "debt_avalanche_savings",
				PriorityTier: "debt_optimization",
				PriorityRank: 5,
				Title:        "Debt avalanche achieves payoff",
				Summary:      fmt.Sprintf("Minimums-only baseline did not pay off (%s); avalanche pays off all loans by %s (%s nominal interest).", res.Baseline.Status, *res.Avalanche.DebtFreeMonth, formatBriefUSD(*res.Avalanche.TotalInterestPaid)),
				Metric: OpportunityMetric{
					Kind:  "lifetime_interest_savings_nominal",
					Value: Balance{},
				},
				Caveats:  []string{"nominal_multi_year_interest_pre_tax"},
				DetailOp: "compare-debt-payoff",
			},
		}
		sec.OpportunityCount = 1
		return sec, []opportunityWork{item}
	}

	sec.Status = "ready"
	saved := *res.Avalanche.InterestSavedVsBaseline
	sec.HeadlineMetric = &OpportunityMetric{
		Kind:  "lifetime_interest_savings_nominal",
		Value: KnownBalance(saved),
	}
	if saved.Cents() <= 0 {
		return sec, nil
	}
	monthsSaved := 0
	if res.Avalanche.MonthsSavedVsBaseline != nil {
		monthsSaved = *res.Avalanche.MonthsSavedVsBaseline
	}
	item := opportunityWork{
		item: OpportunityItem{
			ID:           "debt_payoff:avalanche",
			Section:      "debt_payoff",
			Kind:         "debt_avalanche_savings",
			PriorityTier: "debt_optimization",
			PriorityRank: 5,
			Title:        "Debt avalanche interest savings",
			Summary:      fmt.Sprintf("Avalanche payoff saves %s in lifetime nominal interest and %d months vs. minimums (debt-free %s).", formatBriefUSD(saved), monthsSaved, *res.Avalanche.DebtFreeMonth),
			Metric: OpportunityMetric{
				Kind:  "lifetime_interest_savings_nominal",
				Value: KnownBalance(saved),
			},
			Caveats:  []string{"nominal_multi_year_interest_pre_tax"},
			DetailOp: "compare-debt-payoff",
		},
	}
	sec.OpportunityCount = 1
	return sec, []opportunityWork{item}
}

func briefMortgageRefinance(ctx context.Context, p budget.Plan, asOf string, in *MortgageRefinanceBriefInput) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "mortgage_refinance",
		DetailOp:    "compare-mortgage-refinance",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if in == nil {
		return briefMortgageRefinanceAuto(p, asOf)
	}
	resolvedLoanID := in.LoanID
	if resolvedLoanID == "" && in.CurrentBalance == nil {
		loanID, earlySec, err := resolveBriefMortgageLoanID(p, asOf)
		if err != nil {
			return OpportunitySectionSummary{}, nil, err
		}
		if earlySec != nil {
			return *earlySec, nil, nil
		}
		resolvedLoanID = loanID
	}
	res, err := compareMortgageRefinanceWithPlan(ctx, p, MortgageRefinanceRequest{
		AsOf:                   asOf,
		LoanID:                 resolvedLoanID,
		CurrentBalance:         in.CurrentBalance,
		CurrentAnnualRate:      in.CurrentAnnualRate,
		CurrentRemainingMonths: in.CurrentRemainingMonths,
		CurrentMonthlyPI:       in.CurrentMonthlyPI,
		NewAnnualRate:          in.NewAnnualRate,
		NewTermMonths:          in.NewTermMonths,
		ClosingCostMode:        in.ClosingCostMode,
		ClosingCosts:           in.ClosingCosts,
		DiscountPoints:         in.DiscountPoints,
		CurrentPMI:             in.CurrentPMI,
		NewPMI:                 in.NewPMI,
		HorizonMonths:          in.HorizonMonths,
		SpecialCircumstances:   in.SpecialCircumstances,
	})
	if err != nil {
		if errors.Is(err, household.ErrNotFound) {
			return OpportunitySectionSummary{}, nil, &locatedError{
				pointer: "/mortgageRefinance/loanId",
				cause:   err,
			}
		}
		if ptr, ok := contractjson.Pointer(err); ok && ptr == "/asOf" {
			return OpportunitySectionSummary{}, nil, err
		}
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("mortgageRefinance", err)
	}
	switch res.Status {
	case "no_outstanding_balance":
		sec.Status = "not_applicable"
		sec.Diagnostics = []OpportunityDiagnostic{{
			Code:    "no_outstanding_balance",
			Message: fmt.Sprintf("Selected mortgage has zero outstanding balance as of %s.", asOf),
		}}
		return sec, nil, nil
	case "unsupported":
		sec.Status = "unsupported"
		for _, reason := range res.Reasons {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    reason,
				Message: fmt.Sprintf("Mortgage refinance comparison is unsupported for %s.", reason),
			})
		}
		return sec, nil, nil
	case "insufficient_input":
		sec.Status = "insufficient_input"
		for _, missing := range res.Missing {
			field := strings.TrimPrefix(missing, "/")
			code := "missing_" + field
			switch missing {
			case "/currentPMI":
				code = "missing_current_pmi"
			case "/newPMI":
				code = "missing_new_pmi"
			}
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    code,
				Message: fmt.Sprintf("Supply %s to complete the mortgage refinance comparison.", field),
			})
		}
		return sec, nil, nil
	}

	sec.Status = "ready"
	nw := res.AtHorizon.NetWorthSavings
	sec.HeadlineMetric = &OpportunityMetric{
		Kind:  "horizon_net_worth_savings_nominal",
		Value: KnownBalance(nw),
	}
	if nw.Cents() <= 0 {
		return sec, nil, nil
	}
	loanKey := "inline"
	if resolvedLoanID != "" {
		loanKey = resolvedLoanID
	}
	caveats := []string{"nominal_pre_tax_excludes_opportunity_cost"}
	if res.NetWorthReversalMonth != nil {
		caveats = append(caveats, "net_worth_reverses_after_horizon")
	}
	item := opportunityWork{
		item: OpportunityItem{
			ID:           fmt.Sprintf("mortgage_refinance:%s", loanKey),
			Section:      "mortgage_refinance",
			Kind:         "mortgage_refinance_savings",
			PriorityTier: "debt_optimization",
			PriorityRank: 5,
			Title:        fmt.Sprintf("Mortgage refinance net-worth savings (%s)", loanKey),
			Summary:      fmt.Sprintf("Refinancing saves %s in nominal net worth over %d months (cash-flow savings %s).", formatBriefUSD(nw), in.HorizonMonths, formatSignedBriefUSD(res.AtHorizon.CashFlowSavings)),
			Metric: OpportunityMetric{
				Kind:  "horizon_net_worth_savings_nominal",
				Value: KnownBalance(nw),
			},
			Caveats:  caveats,
			DetailOp: "compare-mortgage-refinance",
		},
	}
	sec.OpportunityCount = 1
	return sec, []opportunityWork{item}, nil
}

func briefRMDQCD(ctx context.Context, tx household.Reader, asOfDate, asOfUTC time.Time, sc resolvedBriefScenario, in *RMDBriefInput) (OpportunitySectionSummary, []opportunityWork, error) {
	if in == nil {
		return briefRMDQCDAuto(ctx, tx, asOfDate, sc)
	}
	res, err := compareRMDScheduleWithTx(ctx, tx, RMDScheduleRequest{
		ScenarioID:           in.ScenarioID,
		OwnerID:              in.OwnerID,
		AccountIDs:           in.AccountIDs,
		OwnerBirthDate:       in.OwnerBirthDate,
		FirstCalendarYear:    asOfUTC.Year(),
		Years:                1,
		Accounts:             in.Accounts,
		QCDElections:         in.QCDElections,
		IncludeSavedQCDs:     in.IncludeSavedQCDs,
		SpecialCircumstances: in.SpecialCircumstances,
	})
	if err != nil {
		if ptr, ok := contractjson.Pointer(err); ok && ptr == "/firstCalendarYear" {
			return OpportunitySectionSummary{}, nil, &locatedError{
				pointer: "/asOf",
				cause:   err,
			}
		}
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("rmd", err)
	}
	sec, items := formatRMDQCDBriefResult(res)
	return sec, items, nil
}

func formatRMDQCDBriefResult(res RMDScheduleResult) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "rmd_qcd",
		DetailOp:    "compare-rmd-schedule",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if res.Status == "unsupported" {
		sec.Status = "unsupported"
		for _, u := range res.UnsupportedElections {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    u.Code,
				Message: u.Message,
			})
		}
		return sec, nil
	}

	sec.Status = "ready"
	grossTotal := res.Totals.WithQCD.GrossRMD
	sec.HeadlineMetric = &OpportunityMetric{
		Kind:  "required_minimum_distribution",
		Value: KnownBalance(grossTotal),
	}
	if grossTotal.Cents() <= 0 {
		return sec, nil
	}

	var items []opportunityWork
	for _, row := range res.Rows {
		gross := row.WithQCD.GrossRMD
		if gross.Cents() <= 0 {
			continue
		}
		deadline := fmt.Sprintf("%04d-12-31", row.CalendarYear)
		appliedQCD := row.WithQCD.AppliedQCD
		taxable := row.WithQCD.TaxableRMD
		caveats := []string{}
		summary := fmt.Sprintf("Required minimum distribution of %s due by %s for %s (taxable RMD %s).",
			formatBriefUSD(gross), deadline, row.AccountID, formatBriefUSD(taxable))
		if appliedQCD.Cents() > 0 {
			caveats = append(caveats, "qcd_offset_applied")
			if taxable.Cents() == 0 {
				caveats = append(caveats, "fully_satisfied_by_qcd")
			}
			summary = fmt.Sprintf("Required minimum distribution of %s due by %s for %s (%s offset by QCD; %s taxable RMD remaining).",
				formatBriefUSD(gross), deadline, row.AccountID, formatBriefUSD(appliedQCD), formatBriefUSD(taxable))
		}
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("rmd_qcd:rmd:%d:%s", row.CalendarYear, row.AccountID),
				Section:      "rmd_qcd",
				Kind:         "rmd_distribution_due",
				PriorityTier: "statutory_deadline",
				PriorityRank: 2,
				Title:        fmt.Sprintf("RMD due by %s (%s)", deadline, row.AccountID),
				Summary:      summary,
				Metric: OpportunityMetric{
					Kind:  "required_minimum_distribution",
					Value: KnownBalance(gross),
				},
				Date:     deadline,
				Caveats:  caveats,
				DetailOp: "compare-rmd-schedule",
			},
		})
	}
	sec.OpportunityCount = len(items)
	return sec, items
}

func briefSocialSecurity(ctx context.Context, tx household.Reader, sc resolvedBriefScenario, in *SocialSecurityClaimingRequest) (OpportunitySectionSummary, []opportunityWork, error) {
	if in == nil {
		return briefSocialSecurityAuto(ctx, tx, sc)
	}

	res, err := compareSocialSecurityClaimingWithTx(ctx, tx, *in)
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("socialSecurity", err)
	}
	sec, items := formatSocialSecurityBriefResult(res, nil)
	return sec, items, nil
}

func formatSocialSecurityBriefResult(res SocialSecurityClaimingResult, extraCaveats []string) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "social_security",
		DetailOp:    "compare-social-security-claiming",
		Diagnostics: []OpportunityDiagnostic{},
	}

	if res.Status == "unsupported" || res.Status == "insufficient_input" {
		sec.Status = res.Status
		type diagKey struct{ code, msg string }
		seen := make(map[diagKey]bool)
		for _, p := range res.Pairs {
			for _, r := range p.Reasons {
				k := diagKey{code: r.Code, msg: r.Message}
				if seen[k] {
					continue
				}
				seen[k] = true
				sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
					Code:    r.Code,
					Message: r.Message,
				})
			}
		}
		if len(sec.Diagnostics) == 0 {
			sec.Diagnostics = []OpportunityDiagnostic{{
				Code:    res.Status,
				Message: fmt.Sprintf("Social Security claiming evaluation returned status %q.", res.Status),
			}}
		}
		return sec, nil
	}

	if res.BestPair == nil {
		sec.Status = "not_applicable"
		return sec, nil
	}

	var (
		bestRow     *SocialSecurityClaimingRow
		earliestRow *SocialSecurityClaimingRow
	)
	for i := range res.Pairs {
		row := &res.Pairs[i]
		if row.Status != "complete" || row.PresentValue == nil {
			continue
		}
		if row.AAgeMonths == res.BestPair.AAgeMonths && row.BAgeMonths == res.BestPair.BAgeMonths {
			bestRow = row
		}
		if earliestRow == nil ||
			(row.AAgeMonths+row.BAgeMonths) < (earliestRow.AAgeMonths+earliestRow.BAgeMonths) ||
			((row.AAgeMonths+row.BAgeMonths) == (earliestRow.AAgeMonths+earliestRow.BAgeMonths) && row.AAgeMonths < earliestRow.AAgeMonths) {
			earliestRow = row
		}
	}
	if bestRow == nil || earliestRow == nil {
		sec.Status = "not_applicable"
		return sec, nil
	}

	uplift := USDFromCents(bestRow.PresentValue.Cents() - earliestRow.PresentValue.Cents())
	metric := &OpportunityMetric{
		Kind:  "claiming_pv_uplift",
		Value: KnownBalance(uplift),
	}
	sec.Status = "ready"
	sec.HeadlineMetric = metric

	if uplift.Cents() <= 0 {
		return sec, nil
	}

	caveats := make([]string, 0, len(extraCaveats))
	for _, c := range extraCaveats {
		if !slices.Contains(caveats, c) {
			caveats = append(caveats, c)
		}
	}

	sec.OpportunityCount = 1
	title := fmt.Sprintf("Optimal Social Security claiming (%dm/%dm)", bestRow.AAgeMonths, bestRow.BAgeMonths)
	summary := fmt.Sprintf("Claiming at %d/%d months adds %s present value over the earliest evaluated pair (%d/%d months).", bestRow.AAgeMonths, bestRow.BAgeMonths, formatBriefUSD(uplift), earliestRow.AAgeMonths, earliestRow.BAgeMonths)
	if bestRow.BAgeMonths == 0 {
		title = fmt.Sprintf("Optimal Social Security claiming (%dm)", bestRow.AAgeMonths)
		summary = fmt.Sprintf("Claiming at %d months adds %s present value over the earliest evaluated age (%d months).", bestRow.AAgeMonths, formatBriefUSD(uplift), earliestRow.AAgeMonths)
	}
	item := OpportunityItem{
		ID:           "social_security:optimal_claiming",
		Section:      "social_security",
		Kind:         "social_security_claiming_uplift",
		PriorityTier: "tax_optimization",
		PriorityRank: 4,
		Title:        title,
		Summary:      summary,
		Metric:       *metric,
		Caveats:      caveats,
		DetailOp:     "compare-social-security-claiming",
	}
	return sec, []opportunityWork{{item: item}}
}

func briefEducation529(ctx context.Context, tx household.Reader, asOf string, asOfDate time.Time, in *Education529ComparisonRequest) (OpportunitySectionSummary, []opportunityWork, error) {
	sec := OpportunitySectionSummary{
		Section:     "education_529",
		DetailOp:    "compare-529-funding",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if in == nil {
		return briefEducation529Auto(tx, asOf, asOfDate)
	}

	req := *in
	if req.AccountID == "" && req.OpeningBalance == nil {
		acctID, earlySec, err := resolveBrief529AccountID(tx)
		if err != nil {
			return sec, nil, err
		}
		if earlySec != nil {
			return *earlySec, nil, nil
		}
		req.AccountID = acctID
		if req.AsOf == "" {
			req.AsOf = asOf
		}
	} else if req.AccountID == "" && req.AsOf == "" {
		req.AsOf = asOf
	}
	res, err := compare529FundingWithTx(ctx, tx, req)
	if err != nil {
		return sec, nil, wrapSubRequestError("education529", err)
	}

	if res.Status == "unsupported" || res.Status == "insufficient_input" {
		sec.Status = res.Status
		for _, iss := range res.Issues {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    iss.Code,
				Message: iss.Message,
			})
		}
		if len(sec.Diagnostics) == 0 {
			sec.Diagnostics = []OpportunityDiagnostic{{
				Code:    res.Status,
				Message: fmt.Sprintf("529 education funding evaluation returned status %q.", res.Status),
			}}
		}
		return sec, nil, nil
	}

	if res.LeftoverBalance.Cents() <= 0 || res.Rollover.Status == "not_applicable" {
		sec.Status = "not_applicable"
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "rollover_transferable",
			Value: KnownBalance(USDFromCents(0)),
		}
		return sec, nil, nil
	}

	transferable, hasTransfer := res.Rollover.Transferable.Value()
	if !hasTransfer || transferable.Cents() <= 0 {
		sec.Status = "ready"
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "rollover_transferable",
			Value: res.Rollover.Transferable,
		}
		return sec, nil, nil
	}

	metric := OpportunityMetric{
		Kind:  "rollover_transferable",
		Value: KnownBalance(transferable),
	}
	summary := fmt.Sprintf("Up to %s of leftover 529 balance is eligible for a SECURE 2.0 direct Roth IRA rollover on %s.", formatBriefUSD(transferable), res.DecisionDate)
	if netCash, okNet := res.Liquidation.NetCash.Value(); okNet && res.Liquidation.Status == "complete" {
		advantage := USDFromCents(res.LeftoverBalance.Cents() - netCash.Cents())
		metric = OpportunityMetric{
			Kind:  "rollover_net_advantage",
			Value: KnownBalance(advantage),
		}
		summary = fmt.Sprintf("Rolling over %s to a Roth IRA on %s avoids %s in federal liquidation tax and 10%% penalty compared to non-qualified cash-out.", formatBriefUSD(transferable), res.DecisionDate, formatBriefUSD(advantage))
	}

	sec.Status = "ready"
	sec.HeadlineMetric = &metric
	sec.OpportunityCount = 1
	item := OpportunityItem{
		ID:           "education_529:roth_rollover",
		Section:      "education_529",
		Kind:         "education_529_roth_rollover",
		PriorityTier: "tax_optimization",
		PriorityRank: 4,
		Title:        "SECURE 2.0 529-to-Roth IRA rollover",
		Summary:      summary,
		Date:         res.DecisionDate,
		Metric:       metric,
		Caveats:      []string{},
		DetailOp:     "compare-529-funding",
	}
	return sec, []opportunityWork{{item: item}}, nil
}

func briefHSAStrategy(ctx context.Context, tx household.Reader, asOfDate time.Time, sc resolvedBriefScenario, opt *HSAStrategyComparisonRequest) (OpportunitySectionSummary, []opportunityWork, error) {
	if opt == nil {
		return briefHSAStrategyAuto(ctx, tx, asOfDate, sc)
	}

	res, err := compareHSAStrategyTx(ctx, tx, *opt)
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("hsaStrategy", err)
	}

	sec, items := formatHSAStrategyBriefResult(res, nil)
	return sec, items, nil
}

func formatHSAStrategyBriefResult(res HSAStrategyComparisonResult, extraCaveats []string) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "hsa_strategy",
		DetailOp:    "compare-hsa-strategy",
		Diagnostics: []OpportunityDiagnostic{},
	}
	if res.Status != "complete" {
		sec.Status = res.Status
		seen := make(map[string]struct{}, len(res.Issues))
		for _, iss := range res.Issues {
			key := iss.Code + "\x00" + iss.Message
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    iss.Code,
				Message: iss.Message,
			})
		}
		if len(sec.Diagnostics) == 0 {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    res.Status,
				Message: "HSA strategy comparison did not complete.",
			})
		}
		return sec, nil
	}

	sec.Status = "ready"
	if res.NetAdvantage == nil {
		return sec, nil
	}
	adv := *res.NetAdvantage
	metric := OpportunityMetric{
		Kind:  "hsa_net_advantage",
		Value: KnownBalance(adv),
	}
	sec.HeadlineMetric = &metric

	if adv.Cents() <= 0 {
		return sec, nil
	}
	caveats := make([]string, 0, 1+len(extraCaveats))
	if res.BreakEvenYear != nil {
		caveats = append(caveats, fmt.Sprintf("Invest-and-defer breaks even in year %d of the %d-year horizon.", *res.BreakEvenYear, res.HorizonYears))
	}
	for _, c := range extraCaveats {
		if !slices.Contains(caveats, c) {
			caveats = append(caveats, c)
		}
	}
	sec.OpportunityCount = 1
	item := OpportunityItem{
		ID:           "hsa_strategy:invest_and_defer",
		Section:      "hsa_strategy",
		Kind:         "hsa_invest_and_defer",
		PriorityTier: "tax_optimization",
		PriorityRank: 4,
		Title:        "HSA invest-and-defer compounding advantage",
		Summary:      fmt.Sprintf("Paying qualified medical expenses out-of-pocket and leaving the HSA invested adds %s in after-tax wealth over %d years.", formatBriefUSD(adv), res.HorizonYears),
		Metric:       metric,
		Caveats:      caveats,
		DetailOp:     "compare-hsa-strategy",
	}
	return sec, []opportunityWork{{item: item}}
}

func briefHealthcareBridge(ctx context.Context, tx household.Reader, sc resolvedBriefScenario, opt *HealthcareBridgeRequest) (OpportunitySectionSummary, []opportunityWork, error) {
	if opt == nil {
		return briefHealthcareBridgeAuto(ctx, tx, sc)
	}

	res, err := compareHealthcareBridgeTx(ctx, tx, *opt)
	if err != nil {
		return OpportunitySectionSummary{}, nil, wrapSubRequestError("healthcareBridge", err)
	}

	sec, items := formatHealthcareBridgeBriefResult(res)
	return sec, items, nil
}

func formatHealthcareBridgeBriefResult(res HealthcareBridgeResult) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "healthcare_bridge",
		DetailOp:    "compare-healthcare-bridge",
		Diagnostics: []OpportunityDiagnostic{},
	}

	if res.Status != "complete" {
		sec.Status = res.Status
		seen := make(map[string]struct{}, len(res.Issues))
		for _, iss := range res.Issues {
			key := iss.Code + "\x00" + iss.Message
			if _, dup := seen[key]; dup {
				continue
			}
			seen[key] = struct{}{}
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    iss.Code,
				Message: iss.Message,
			})
		}
		if len(sec.Diagnostics) == 0 {
			sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
				Code:    res.Status,
				Message: "Healthcare bridge comparison did not complete.",
			})
		}
		return sec, nil
	}

	sec.Status = "ready"
	var items []opportunityWork

	// Headline metric: net premium savings when COBRA comparison is present, otherwise ACA total net premium.
	if res.Comparison != nil {
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "healthcare_bridge_net_savings",
			Value: KnownBalance(res.Comparison.NetPremiumSavings),
		}
	} else if len(res.Strategies) > 0 {
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  "healthcare_bridge_net_premium",
			Value: KnownBalance(res.Strategies[0].TotalNetPremium),
		}
	}

	// Surface pre-reconciliation cash shortfall (preferring the lower-cost strategy if insufficient,
	// otherwise the largest shortfall across evaluated strategies).
	var shortfallStrat *HealthcareBridgeStrategy
	preferredKind := ""
	if res.Comparison != nil && res.Comparison.LowerNetPremiumStrategy != "tie" {
		preferredKind = res.Comparison.LowerNetPremiumStrategy
	}
	for i := range res.Strategies {
		st := &res.Strategies[i]
		if st.CashSummary == nil || st.CashSummary.Sufficient || st.CashSummary.MaxShortfall.Cents() <= 0 {
			continue
		}
		if st.Kind == preferredKind {
			shortfallStrat = st
			break
		}
		if shortfallStrat == nil || st.CashSummary.MaxShortfall.Cents() > shortfallStrat.CashSummary.MaxShortfall.Cents() {
			shortfallStrat = st
		}
	}
	if shortfallStrat != nil {
		cs := shortfallStrat.CashSummary
		shortfallDate := ""
		if len(cs.LowestCashMonth) == 7 {
			shortfallDate = cs.LowestCashMonth + "-01"
		}
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           "healthcare_bridge:cash_shortfall:" + shortfallStrat.Kind,
				Section:      "healthcare_bridge",
				Kind:         "healthcare_bridge_cash_shortfall",
				PriorityTier: "liquidity_risk",
				PriorityRank: 1,
				Title:        "Pre-reconciliation healthcare bridge cash shortfall",
				Summary:      fmt.Sprintf("Strategy %s projects a pre-reconciliation cash shortfall of %s (lowest cash %s in %s before PTC reconciliation).", shortfallStrat.Kind, formatBriefUSD(cs.MaxShortfall), formatBriefUSD(cs.LowestCash), cs.LowestCashMonth),
				Date:         shortfallDate,
				Metric: OpportunityMetric{
					Kind:  "healthcare_bridge_cash_shortfall",
					Value: KnownBalance(cs.MaxShortfall),
				},
				Caveats:  []string{"Cash flow assumes no advance PTC credits until annual tax reconciliation."},
				DetailOp: "compare-healthcare-bridge",
			},
			isOverdraft: true,
		})
	}

	// Surface COBRA-vs-ACA net premium savings and 400% FPL cliff proximity.
	var cliffCaveat string
	if res.MagiSensitivity != nil && res.MagiSensitivity.Cliff400Fpl != nil {
		c := res.MagiSensitivity.Cliff400Fpl
		cliffCaveat = fmt.Sprintf("400%% FPL cliff at %s MAGI (%s headroom; +$0.01 over cliff loses %s in ACA subsidy).", formatBriefUSD(c.ThresholdMagi), formatSignedBriefUSD(c.HeadroomFromBaseline), formatBriefUSD(c.CliffSubsidyLoss))
	}
	if res.Comparison != nil && res.Comparison.NetPremiumSavings.Cents() > 0 {
		caveats := []string{}
		if cliffCaveat != "" {
			caveats = append(caveats, cliffCaveat)
		}
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           "healthcare_bridge:savings:" + res.Comparison.LowerNetPremiumStrategy,
				Section:      "healthcare_bridge",
				Kind:         "healthcare_bridge_savings",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        "Pre-65 healthcare bridge strategy savings",
				Summary:      fmt.Sprintf("Choosing %s saves %s in net healthcare premiums over the %d-month bridge (%s to %s).", res.Comparison.LowerNetPremiumStrategy, formatBriefUSD(res.Comparison.NetPremiumSavings), res.BridgeMonths, res.CoverageStartMonth, res.MedicareStartMonth),
				Metric: OpportunityMetric{
					Kind:  "healthcare_bridge_net_savings",
					Value: KnownBalance(res.Comparison.NetPremiumSavings),
				},
				Caveats:  caveats,
				DetailOp: "compare-healthcare-bridge",
			},
		})
	} else if res.Comparison == nil && res.MagiSensitivity != nil && res.MagiSensitivity.Cliff400Fpl != nil && res.MagiSensitivity.Cliff400Fpl.CliffSubsidyLoss.Cents() > 0 {
		c := res.MagiSensitivity.Cliff400Fpl
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           "healthcare_bridge:fpl_cliff_400",
				Section:      "healthcare_bridge",
				Kind:         "healthcare_bridge_fpl_cliff",
				PriorityTier: "tax_optimization",
				PriorityRank: 4,
				Title:        "ACA 400% FPL subsidy cliff proximity",
				Summary:      cliffCaveat,
				Metric: OpportunityMetric{
					Kind:  "healthcare_bridge_cliff_loss",
					Value: KnownBalance(c.CliffSubsidyLoss),
				},
				Caveats:  []string{},
				DetailOp: "compare-healthcare-bridge",
			},
		})
	}

	sec.OpportunityCount = len(items)
	return sec, items
}

func isOpportunityBelowMateriality(metric OpportunityMetric, thresholdCents int64) bool {
	if thresholdCents <= 0 {
		return false
	}
	val, ok := metric.Value.Value()
	if !ok {
		return false
	}
	c := val.Cents()
	if c == math.MinInt64 {
		return false
	}
	if c < 0 {
		c = -c
	}
	return c < thresholdCents
}

func briefHouseholdRisk(
	ctx context.Context,
	tx household.Reader,
	asOf string,
	in *HouseholdRiskBriefInput,
	resolveMandate func() (*VersionedEnvelope[HouseholdMandate], bool, error),
) (OpportunitySectionSummary, []opportunityWork, []string, error) {
	if in == nil {
		_, activePolicies, _, err := loadRiskPoliciesAsOfTx(tx, asOf)
		if err != nil {
			return OpportunitySectionSummary{}, nil, nil, err
		}
		if len(activePolicies) == 0 {
			return OpportunitySectionSummary{
				Section:          "household_risk",
				Status:           "insufficient_input",
				OpportunityCount: 0,
				DetailOp:         "assess-household-risk",
				Diagnostics: []OpportunityDiagnostic{{
					Code:    "not_configured",
					Message: "Save an active insurance policy or supply householdRisk inputs to evaluate household risk diagnostics.",
				}},
			}, nil, nil, nil
		}
	}

	var riskReq AssessHouseholdRiskRequest
	if in != nil {
		riskReq = in.toAssessHouseholdRiskRequest(asOf)
	} else {
		riskReq = AssessHouseholdRiskRequest{AsOf: asOf}
	}
	canon, err := riskReq.Canonical()
	if err != nil {
		if in != nil {
			return OpportunitySectionSummary{}, nil, nil, wrapSubRequestError("householdRisk", err)
		}
		return OpportunitySectionSummary{}, nil, nil, err
	}

	var riskHydrated []string
	if canon.SingleStockThresholdBps == nil || canon.MinUmbrellaCoverageRatioBps == nil {
		env, ok, err := resolveMandate()
		if err != nil {
			return OpportunitySectionSummary{}, nil, nil, err
		}
		if ok {
			if canon.SingleStockThresholdBps == nil {
				v := env.Payload.MaxSingleStockBps
				canon.SingleStockThresholdBps = &v
				riskHydrated = append(riskHydrated, "householdRisk.singleStockThresholdBps")
			}
			if canon.MinUmbrellaCoverageRatioBps == nil {
				v := env.Payload.MinUmbrellaCoverageRatioBps
				canon.MinUmbrellaCoverageRatioBps = &v
				riskHydrated = append(riskHydrated, "householdRisk.minUmbrellaCoverageRatioBps")
			}
		}
	}

	res, err := assessHouseholdRiskCanonicalTx(ctx, tx, canon, nil)
	if err != nil {
		if in != nil {
			return OpportunitySectionSummary{}, nil, nil, wrapSubRequestError("householdRisk", err)
		}
		return OpportunitySectionSummary{}, nil, nil, err
	}
	sec, items := formatHouseholdRiskBriefResult(res)
	return sec, items, riskHydrated, nil
}

func formatHouseholdRiskBriefResult(res AssessHouseholdRiskResult) (OpportunitySectionSummary, []opportunityWork) {
	sec := OpportunitySectionSummary{
		Section:     "household_risk",
		DetailOp:    "assess-household-risk",
		Diagnostics: []OpportunityDiagnostic{},
	}

	var hasReady, hasIncomplete, hasInsufficient bool
	for _, st := range []string{
		res.Umbrella.Status,
		res.LifeAndExpiry.Status,
		res.Concentration.Status,
		res.JobLossRunway.Status,
	} {
		switch st {
		case RiskStatusReady:
			hasReady = true
		case RiskStatusIncomplete:
			hasIncomplete = true
		case RiskStatusInsufficientInput:
			hasInsufficient = true
		}
	}
	switch {
	case !hasIncomplete && !hasInsufficient:
		if hasReady {
			sec.Status = "ready"
		} else {
			sec.Status = "not_applicable"
		}
	case hasIncomplete || hasReady:
		sec.Status = "incomplete"
	default:
		sec.Status = "insufficient_input"
	}

	seenDiag := make(map[string]struct{}, len(res.Diagnostics))
	for _, d := range res.Diagnostics {
		if d.Severity == RiskSeverityAction {
			continue
		}
		key := d.Code + "\x00" + d.Message
		if _, dup := seenDiag[key]; dup {
			continue
		}
		seenDiag[key] = struct{}{}
		sec.Diagnostics = append(sec.Diagnostics, OpportunityDiagnostic{
			Code:    d.Code,
			Message: d.Message,
		})
	}

	var (
		items                 []opportunityWork
		headlineRunway        *OpportunityMetric
		headlineTermExpiring  *OpportunityMetric
		headlineTermDate      string
		headlineTermPolicyID  string
		headlineLifeGap       *OpportunityMetric
		headlineUmbrellaGap   *OpportunityMetric
		headlineConcentration *OpportunityMetric
	)

	// 1. Emergency runway shortfall (Rank 1 liquidity_risk, ranked after cash overdrafts/breaches).
	if res.JobLossRunway.Status == RiskStatusReady {
		if shortfall, ok := res.JobLossRunway.BaselineShortfallUSD.Value(); ok && shortfall.Cents() > 0 {
			liquidCash, _ := res.JobLossRunway.LiquidCashUSD.Value()
			targetFund, _ := res.JobLossRunway.TargetBaselineFundUSD.Value()
			fullMonths := 0
			if res.JobLossRunway.BaselineFullMonths != nil {
				fullMonths = *res.JobLossRunway.BaselineFullMonths
			}
			caveats := []string{}
			if res.JobLossRunway.MeetsReducedTarget != nil && *res.JobLossRunway.MeetsReducedTarget {
				caveats = append(caveats, "meets_reduced_discretionary_runway_target")
			}
			if len(res.JobLossRunway.LapsedEmployerSponsoredPolicies) > 0 {
				caveats = append(caveats, "employer_sponsored_coverage_lapses_on_job_loss")
			}
			metric := OpportunityMetric{
				Kind:  "emergency_runway_shortfall",
				Value: KnownBalance(shortfall),
			}
			items = append(items, opportunityWork{
				item: OpportunityItem{
					ID:           "household_risk:emergency_runway_shortfall",
					Section:      "household_risk",
					Kind:         "risk_emergency_runway_shortfall",
					PriorityTier: "liquidity_risk",
					PriorityRank: 1,
					Title:        fmt.Sprintf("Emergency runway shortfall (%d-month target)", res.JobLossRunway.TargetRunwayMonths),
					Summary:      fmt.Sprintf("Liquid deposit cash (%s) is %s short of the %d-month baseline emergency fund target (%s; %d full baseline months covered).", formatBriefUSD(liquidCash), formatBriefUSD(shortfall), res.JobLossRunway.TargetRunwayMonths, formatBriefUSD(targetFund), fullMonths),
					Metric:       metric,
					Caveats:      caveats,
					DetailOp:     "assess-household-risk",
				},
			})
			headlineRunway = &metric
		}
	}

	// 2. Term life policies expiring within warning window (Rank 6 risk_protection).
	for _, tp := range res.LifeAndExpiry.TermPolicies {
		if tp.Status != lifePolicyStatusExpiringSoon {
			continue
		}
		caveats := []string{}
		if tp.EmployerSponsored {
			caveats = append(caveats, "employer_sponsored_policy")
		}
		metric := OpportunityMetric{
			Kind:  "term_life_expiring_coverage",
			Value: KnownBalance(tp.CoverageAmountUSD),
		}
		items = append(items, opportunityWork{
			item: OpportunityItem{
				ID:           fmt.Sprintf("household_risk:term_life_expiring:%s", tp.PolicyID),
				Section:      "household_risk",
				Kind:         "risk_term_life_expiring",
				PriorityTier: "risk_protection",
				PriorityRank: 6,
				Title:        fmt.Sprintf("Term life policy expiring soon: %s", tp.PolicyID),
				Summary:      fmt.Sprintf("Term life policy %s (%s, insured %s) for %s expires on %s (%d days remaining).", tp.PolicyID, tp.Carrier, tp.InsuredEntityID, formatBriefUSD(tp.CoverageAmountUSD), tp.TermEndDate, tp.DaysRemaining),
				Metric:       metric,
				Date:         tp.TermEndDate,
				Caveats:      caveats,
				DetailOp:     "assess-household-risk",
			},
		})
		if headlineTermExpiring == nil {
			m := metric
			headlineTermExpiring = &m
			headlineTermDate = tp.TermEndDate
			headlineTermPolicyID = tp.PolicyID
		} else {
			curVal, _ := headlineTermExpiring.Value.Value()
			if tp.TermEndDate < headlineTermDate ||
				(tp.TermEndDate == headlineTermDate && tp.CoverageAmountUSD.Cents() > curVal.Cents()) ||
				(tp.TermEndDate == headlineTermDate && tp.CoverageAmountUSD.Cents() == curVal.Cents() && tp.PolicyID < headlineTermPolicyID) {
				m := metric
				headlineTermExpiring = &m
				headlineTermDate = tp.TermEndDate
				headlineTermPolicyID = tp.PolicyID
			}
		}
	}

	// 3. Life coverage gap (total gap or portability-driven employer-dependent gap, Rank 6).
	if res.LifeAndExpiry.Status == RiskStatusReady {
		totalGap, hasTotalGap := res.LifeAndExpiry.TotalLifeCoverageGapUSD.Value()
		portableGap, hasPortableGap := res.LifeAndExpiry.PortableLifeCoverageGapUSD.Value()
		targetCov, _ := res.LifeAndExpiry.TargetLifeCoverageUSD.Value()

		if hasTotalGap && totalGap.Cents() > 0 {
			caveats := []string{}
			summary := fmt.Sprintf("Total active life coverage (%s) is %s below the %s income-replacement target.", formatBriefUSD(res.LifeAndExpiry.TotalLifeCoverageUSD), formatBriefUSD(totalGap), formatBriefUSD(targetCov))
			if hasPortableGap && portableGap.Cents() > totalGap.Cents() && res.LifeAndExpiry.EmployerSponsoredLifeCoverageUSD.Cents() > 0 {
				caveats = append(caveats, "employer_dependent_life_coverage")
				summary = fmt.Sprintf("Total active life coverage (%s) is %s below the %s target (portable gap widens to %s if %s of employer-sponsored coverage lapses).", formatBriefUSD(res.LifeAndExpiry.TotalLifeCoverageUSD), formatBriefUSD(totalGap), formatBriefUSD(targetCov), formatBriefUSD(portableGap), formatBriefUSD(res.LifeAndExpiry.EmployerSponsoredLifeCoverageUSD))
			}
			metric := OpportunityMetric{
				Kind:  "life_coverage_gap",
				Value: KnownBalance(totalGap),
			}
			items = append(items, opportunityWork{
				item: OpportunityItem{
					ID:           "household_risk:life_coverage_gap",
					Section:      "household_risk",
					Kind:         "risk_life_coverage_gap",
					PriorityTier: "risk_protection",
					PriorityRank: 6,
					Title:        "Life insurance coverage gap",
					Summary:      summary,
					Metric:       metric,
					Caveats:      caveats,
					DetailOp:     "assess-household-risk",
				},
			})
			headlineLifeGap = &metric
		} else if hasPortableGap && portableGap.Cents() > 0 && res.LifeAndExpiry.EmployerSponsoredLifeCoverageUSD.Cents() > 0 {
			metric := OpportunityMetric{
				Kind:  "life_coverage_gap",
				Value: KnownBalance(portableGap),
			}
			items = append(items, opportunityWork{
				item: OpportunityItem{
					ID:           "household_risk:life_coverage_gap",
					Section:      "household_risk",
					Kind:         "risk_life_coverage_gap",
					PriorityTier: "risk_protection",
					PriorityRank: 6,
					Title:        "Portable life coverage gap (employer-dependent)",
					Summary:      fmt.Sprintf("Total active life coverage (%s) meets the %s target, but %s is employer-sponsored leaving a %s portable life coverage gap if employment ends.", formatBriefUSD(res.LifeAndExpiry.TotalLifeCoverageUSD), formatBriefUSD(targetCov), formatBriefUSD(res.LifeAndExpiry.EmployerSponsoredLifeCoverageUSD), formatBriefUSD(portableGap)),
					Metric:       metric,
					Caveats:      []string{"employer_dependent_life_coverage"},
					DetailOp:     "assess-household-risk",
				},
			})
			headlineLifeGap = &metric
		}
	}

	// 4. Umbrella liability coverage gap (Rank 6).
	if res.Umbrella.Status == RiskStatusReady {
		if recGap, ok := res.Umbrella.RecommendedGapUSD.Value(); ok && recGap.Cents() > 0 {
			netWorth, _ := res.Umbrella.NetWorthUSD.Value()
			recCov, _ := res.Umbrella.RecommendedCoverageUSD.Value()
			rawGap, _ := res.Umbrella.RawNetWorthGapUSD.Value()
			caveats := []string{}
			title := "Umbrella liability coverage gap"
			if res.Umbrella.UmbrellaCoverageUSD.Cents() == 0 {
				title = "Missing umbrella liability coverage"
				caveats = append(caveats, "missing_umbrella_policy")
			}
			if res.Umbrella.EmployerSponsoredUmbrellaCoverageUSD.Cents() > 0 {
				caveats = append(caveats, "employer_sponsored_umbrella_coverage")
			}
			metric := OpportunityMetric{
				Kind:  "umbrella_liability_gap",
				Value: KnownBalance(recGap),
			}
			items = append(items, opportunityWork{
				item: OpportunityItem{
					ID:           "household_risk:umbrella_liability_gap",
					Section:      "household_risk",
					Kind:         "risk_umbrella_liability_gap",
					PriorityTier: "risk_protection",
					PriorityRank: 6,
					Title:        title,
					Summary:      fmt.Sprintf("Active umbrella coverage (%s) is %s below the recommended %s limit for %s net worth (raw net-worth gap %s).", formatBriefUSD(res.Umbrella.UmbrellaCoverageUSD), formatBriefUSD(recGap), formatBriefUSD(recCov), formatBriefUSD(netWorth), formatBriefUSD(rawGap)),
					Metric:       metric,
					Caveats:      caveats,
					DetailOp:     "assess-household-risk",
				},
			})
			headlineUmbrellaGap = &metric
		}
	}

	// 5. Equity concentration breaches (Rank 6).
	if res.Concentration.Status == RiskStatusReady {
		emittedEmployerSymbol := false
		for _, pos := range res.Concentration.Positions {
			if !pos.BreachesSingleStockThreshold {
				continue
			}
			if pos.IsEmployerEquity {
				emittedEmployerSymbol = true
			}
			bps := 0
			if pos.ConcentrationBps != nil {
				bps = *pos.ConcentrationBps
			}
			caveats := []string{}
			if pos.IsEmployerEquity {
				caveats = append(caveats, "employer_equity_concentration")
			}
			if len(res.Concentration.UnitemizedAccountIDs) > 0 {
				caveats = append(caveats, "unitemized_investment_accounts")
			}
			summary := fmt.Sprintf("%s combined exposure (%s) is %d bps of portfolio, exceeding the %d bps single-stock threshold.", pos.Symbol, formatBriefUSD(pos.CombinedValueUSD), bps, res.Concentration.SingleStockThresholdBps)
			if pos.IsEmployerEquity && res.Concentration.BreachesEmployerEquityThreshold && res.Concentration.EmployerEquityConcentrationBps != nil {
				summary = fmt.Sprintf("%s employer equity exposure (%s) is %d bps of portfolio, exceeding the %d bps single-stock and %d bps employer-equity thresholds.", pos.Symbol, formatBriefUSD(pos.CombinedValueUSD), bps, res.Concentration.SingleStockThresholdBps, res.Concentration.EmployerEquityThresholdBps)
			}
			metric := OpportunityMetric{
				Kind:  "concentrated_equity_exposure",
				Value: KnownBalance(pos.CombinedValueUSD),
			}
			items = append(items, opportunityWork{
				item: OpportunityItem{
					ID:           fmt.Sprintf("household_risk:equity_concentration:%s", pos.Symbol),
					Section:      "household_risk",
					Kind:         "risk_equity_concentration",
					PriorityTier: "risk_protection",
					PriorityRank: 6,
					Title:        fmt.Sprintf("Concentrated equity position: %s", pos.Symbol),
					Summary:      summary,
					Metric:       metric,
					Caveats:      caveats,
					DetailOp:     "assess-household-risk",
				},
			})
			if headlineConcentration == nil {
				m := metric
				headlineConcentration = &m
			}
		}
		if res.Concentration.BreachesEmployerEquityThreshold && !emittedEmployerSymbol {
			if empVal, ok := res.Concentration.TotalEmployerEquityUSD.Value(); ok && empVal.Cents() > 0 {
				empBps := 0
				if res.Concentration.EmployerEquityConcentrationBps != nil {
					empBps = *res.Concentration.EmployerEquityConcentrationBps
				}
				caveats := []string{"employer_equity_concentration"}
				if len(res.Concentration.UnitemizedAccountIDs) > 0 {
					caveats = append(caveats, "unitemized_investment_accounts")
				}
				metric := OpportunityMetric{
					Kind:  "concentrated_equity_exposure",
					Value: KnownBalance(empVal),
				}
				items = append(items, opportunityWork{
					item: OpportunityItem{
						ID:           "household_risk:equity_concentration:employer_equity",
						Section:      "household_risk",
						Kind:         "risk_equity_concentration",
						PriorityTier: "risk_protection",
						PriorityRank: 6,
						Title:        "Concentrated employer equity exposure",
						Summary:      fmt.Sprintf("Combined employer equity exposure (%s) is %d bps of portfolio, exceeding the %d bps employer-equity threshold.", formatBriefUSD(empVal), empBps, res.Concentration.EmployerEquityThresholdBps),
						Metric:       metric,
						Caveats:      caveats,
						DetailOp:     "assess-household-risk",
					},
				})
				if headlineConcentration == nil {
					m := metric
					headlineConcentration = &m
				} else if curVal, ok := headlineConcentration.Value.Value(); !ok || empVal.Cents() > curVal.Cents() {
					m := metric
					headlineConcentration = &m
				}
			}
		}
	}

	// If any actionable item was emitted (for example, an expiring term-life policy
	// evaluated while income/cash inputs were missing), report partial completeness
	// rather than insufficient_input so insufficient_input never carries items.
	if len(items) > 0 && sec.Status == "insufficient_input" {
		sec.Status = "incomplete"
	}

	// Headline metric precedence (never summing heterogeneous risks):
	// emergency_runway_shortfall > term_life_expiring_coverage > life_coverage_gap >
	// umbrella_liability_gap > concentrated_equity_exposure,
	// or KnownBalance($0.00) when ready with zero gaps, unknown Balance{} when incomplete.
	switch {
	case headlineRunway != nil:
		sec.HeadlineMetric = headlineRunway
	case headlineTermExpiring != nil:
		sec.HeadlineMetric = headlineTermExpiring
	case headlineLifeGap != nil:
		sec.HeadlineMetric = headlineLifeGap
	case headlineUmbrellaGap != nil:
		sec.HeadlineMetric = headlineUmbrellaGap
	case headlineConcentration != nil:
		sec.HeadlineMetric = headlineConcentration
	case sec.Status == "ready":
		kind := "emergency_runway_shortfall"
		switch {
		case res.JobLossRunway.Status == RiskStatusReady:
			kind = "emergency_runway_shortfall"
		case res.LifeAndExpiry.Status == RiskStatusReady:
			kind = "life_coverage_gap"
		case res.Umbrella.Status == RiskStatusReady:
			kind = "umbrella_liability_gap"
		case res.Concentration.Status == RiskStatusReady:
			kind = "concentrated_equity_exposure"
		}
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  kind,
			Value: KnownBalance(USDFromCents(0)),
		}
	case sec.Status == "incomplete":
		kind := "emergency_runway_shortfall"
		switch {
		case riskSubDiagnosticIncomplete(res.JobLossRunway.Status):
			kind = "emergency_runway_shortfall"
		case riskSubDiagnosticIncomplete(res.LifeAndExpiry.Status):
			kind = "life_coverage_gap"
		case riskSubDiagnosticIncomplete(res.Umbrella.Status):
			kind = "umbrella_liability_gap"
		case riskSubDiagnosticIncomplete(res.Concentration.Status):
			kind = "concentrated_equity_exposure"
		}
		sec.HeadlineMetric = &OpportunityMetric{
			Kind:  kind,
			Value: Balance{},
		}
	}

	sec.OpportunityCount = len(items)
	return sec, items
}

func sortOpportunityWork(items []opportunityWork) {
	slices.SortFunc(items, func(a, b opportunityWork) int {
		if c := cmp.Compare(a.item.PriorityRank, b.item.PriorityRank); c != 0 {
			return c
		}
		switch a.item.PriorityRank {
		case 1:
			liquidityBucket := func(w opportunityWork) int {
				if w.isOverdraft {
					return 0
				}
				if w.item.Kind == "risk_emergency_runway_shortfall" {
					return 2
				}
				return 1
			}
			if c := cmp.Compare(liquidityBucket(a), liquidityBucket(b)); c != 0 {
				return c
			}
			if c := cmp.Compare(a.item.Date, b.item.Date); c != 0 {
				return c
			}
			va, _ := a.item.Metric.Value.Value()
			vb, _ := b.item.Metric.Value.Value()
			if c := cmp.Compare(vb.Cents(), va.Cents()); c != 0 {
				return c
			}
			return cmp.Compare(a.item.ID, b.item.ID)
		case 2:
			if c := cmp.Compare(a.item.Date, b.item.Date); c != 0 {
				return c
			}
			va, _ := a.item.Metric.Value.Value()
			vb, _ := b.item.Metric.Value.Value()
			if c := cmp.Compare(vb.Cents(), va.Cents()); c != 0 {
				return c
			}
			return cmp.Compare(a.item.ID, b.item.ID)
		case 3:
			rankKind := func(k string) int {
				if k == "bill_missing_past_due" {
					return 0
				}
				return 1
			}
			if c := cmp.Compare(rankKind(a.item.Kind), rankKind(b.item.Kind)); c != 0 {
				return c
			}
			if a.item.Kind == "bill_missing_past_due" {
				if c := cmp.Compare(a.item.Date, b.item.Date); c != 0 {
					return c
				}
				va, _ := a.item.Metric.Value.Value()
				vb, _ := b.item.Metric.Value.Value()
				if c := cmp.Compare(vb.Cents(), va.Cents()); c != 0 {
					return c
				}
				return cmp.Compare(a.item.ID, b.item.ID)
			}
			va, _ := a.item.Metric.Value.Value()
			vb, _ := b.item.Metric.Value.Value()
			aOver := va.Cents() > 0
			bOver := vb.Cents() > 0
			if aOver != bOver {
				if aOver {
					return -1
				}
				return 1
			}
			absCents := func(c int64) int64 {
				if c < 0 {
					return -c
				}
				return c
			}
			if c := cmp.Compare(absCents(vb.Cents()), absCents(va.Cents())); c != 0 {
				return c
			}
			if c := cmp.Compare(a.item.Date, b.item.Date); c != 0 {
				return c
			}
			return cmp.Compare(a.item.ID, b.item.ID)
		case 4:
			taxBucket := func(w opportunityWork) int {
				switch w.item.Kind {
				case "roth_conversion_headroom":
					return 0
				case "tax_year_k1_pending":
					return 3
				case "tax_year_missing_anchors":
					return 4
				}
				if !w.tlhHasConflicts {
					return 1
				}
				return 2
			}
			if c := cmp.Compare(taxBucket(a), taxBucket(b)); c != 0 {
				return c
			}
			va, oka := a.item.Metric.Value.Value()
			vb, okb := b.item.Metric.Value.Value()
			if oka != okb {
				if oka {
					return -1
				}
				return 1
			}
			if oka && okb {
				absVal := func(v int64) int64 {
					if v < 0 && v != math.MinInt64 {
						return -v
					}
					return v
				}
				if c := cmp.Compare(absVal(vb.Cents()), absVal(va.Cents())); c != 0 {
					return c
				}
			}
			return cmp.Compare(a.item.ID, b.item.ID)
		case 5:
			va, oka := a.item.Metric.Value.Value()
			vb, okb := b.item.Metric.Value.Value()
			aKnownPos := oka && va.Cents() > 0
			bKnownPos := okb && vb.Cents() > 0
			if aKnownPos != bKnownPos {
				if aKnownPos {
					return -1
				}
				return 1
			}
			if aKnownPos && bKnownPos {
				if c := cmp.Compare(vb.Cents(), va.Cents()); c != 0 {
					return c
				}
			}
			return cmp.Compare(a.item.ID, b.item.ID)
		case 6:
			riskBucket := func(kind string) int {
				switch kind {
				case "risk_term_life_expiring":
					return 0
				case "risk_life_coverage_gap":
					return 1
				case "risk_umbrella_liability_gap":
					return 2
				case "risk_equity_concentration":
					return 3
				default:
					return 4
				}
			}
			if c := cmp.Compare(riskBucket(a.item.Kind), riskBucket(b.item.Kind)); c != 0 {
				return c
			}
			if a.item.Date != b.item.Date {
				if a.item.Date == "" {
					return 1
				}
				if b.item.Date == "" {
					return -1
				}
				return cmp.Compare(a.item.Date, b.item.Date)
			}
			va, oka := a.item.Metric.Value.Value()
			vb, okb := b.item.Metric.Value.Value()
			if oka != okb {
				if oka {
					return -1
				}
				return 1
			}
			if oka && okb {
				if c := cmp.Compare(vb.Cents(), va.Cents()); c != 0 {
					return c
				}
			}
			return cmp.Compare(a.item.ID, b.item.ID)
		case 7:
			goalBucket := func(kind string) int {
				switch kind {
				case "goal_funding_shortfall":
					return 0
				case "goal_conflict":
					return 1
				case "goal_stale_assumptions":
					return 2
				default:
					return 3
				}
			}
			if c := cmp.Compare(goalBucket(a.item.Kind), goalBucket(b.item.Kind)); c != 0 {
				return c
			}
			va, oka := a.item.Metric.Value.Value()
			vb, okb := b.item.Metric.Value.Value()
			if oka != okb {
				if oka {
					return -1
				}
				return 1
			}
			if oka && okb {
				if c := cmp.Compare(vb.Cents(), va.Cents()); c != 0 {
					return c
				}
			}
			return cmp.Compare(a.item.ID, b.item.ID)
		default:
			return cmp.Compare(a.item.ID, b.item.ID)
		}
	})
}

func wrapSubRequestError(key string, err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	inner, hasPtr := contractjson.Pointer(err)
	if errors.Is(err, household.ErrNotFound) {
		return &locatedError{
			pointer: "/" + contractjson.Escape(key) + inner,
			cause:   err,
		}
	}
	if errors.Is(err, ErrInvalidInput) || hasPtr {
		return contractjson.At(key, err)
	}
	return err
}

func formatBriefUSD(u USD) string {
	neg := u.Cents() < 0
	s := u.String()
	if neg {
		s = strings.TrimPrefix(s, "-")
	}
	whole, frac, _ := strings.Cut(s, ".")
	var grouped strings.Builder
	for i, ch := range whole {
		if i > 0 && (len(whole)-i)%3 == 0 {
			grouped.WriteByte(',')
		}
		grouped.WriteRune(ch)
	}
	if neg {
		return "-$" + grouped.String() + "." + frac
	}
	return "$" + grouped.String() + "." + frac
}

func formatSignedBriefUSD(u USD) string {
	if u.Cents() > 0 {
		return "+" + formatBriefUSD(u)
	}
	return formatBriefUSD(u)
}
