package planning

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/specialist"
)

// Canonical strategy identifiers for CompareCharitableGiving.
const (
	CharitableStrategyAnnualCash                 = "annual_cash"
	CharitableStrategyAppreciatedLots            = "appreciated_lots"
	CharitableStrategyCashDAFBunching            = "cash_daf_bunching"
	CharitableStrategyAppreciatedLotsDAFBunching = "appreciated_lots_daf_bunching"
	CharitableStrategyQCD                        = "qcd"
)

// Canonical strategy ineligibility reasons for CompareCharitableGiving.
const (
	CharitableIneligibleHorizonTooShort   = "horizon_too_short_for_bunching"
	CharitableIneligibleNoAppreciatedLots = "no_appreciated_ltcg_lots"
	CharitableIneligibleNoTraditionalIRA  = "no_traditional_ira"
	CharitableIneligibleOwnerUnder70Half  = "owner_under_70_5"
	CharitableIneligibleQCDNotYetEnabled  = "qcd_not_yet_enabled"
)

const (
	charitableMinCalendarYear = 2026
	charitableMinYears        = 1
	charitableMaxYears        = 10
	charitableMaxRateBps      = 2000
	charitableMinIRAReturnBps = -10000
	charitableMaxIRAReturnBps = 10000
)

var charitableCanonicalStrategyOrder = map[string]int{
	CharitableStrategyQCD:                        0,
	CharitableStrategyAppreciatedLotsDAFBunching: 1,
	CharitableStrategyAppreciatedLots:            2,
	CharitableStrategyCashDAFBunching:            3,
	CharitableStrategyAnnualCash:                 4,
}

// CharitableGivingComparisonRequest evaluates equal-horizon (1-10 calendar year)
// charitable giving strategies under 2026+ OBBBA statutory federal tax rules.
type CharitableGivingComparisonRequest struct {
	// Planning horizon & filing parameters
	FirstCalendarYear  int      `json:"firstCalendarYear"`
	Years              int      `json:"years"`
	BunchYears         int      `json:"bunchYears,omitempty"`
	FilingStatus       string   `json:"filingStatus,omitempty"`
	TaxpayerBirthDates []string `json:"taxpayerBirthDates,omitempty"`

	// Annual income, deductions & giving target (non-negative USD, exact cents)
	AnnualGiving             USD `json:"annualGiving"`
	OrdinaryIncome           USD `json:"ordinaryIncome"`
	LongTermCapitalGains     USD `json:"longTermCapitalGains,omitempty"`
	OtherNetInvestmentIncome USD `json:"otherNetInvestmentIncome,omitempty"`
	SocialSecurityBenefits   USD `json:"socialSecurityBenefits,omitempty"`
	StateAndLocalTaxesPaid   USD `json:"stateAndLocalTaxesPaid,omitempty"`
	OtherItemizedDeductions  USD `json:"otherItemizedDeductions,omitempty"`
	PriorCashCarryforward    USD `json:"priorCashCarryforward,omitempty"`
	PriorLTCGLotCarryforward USD `json:"priorLtcgLotCarryforward,omitempty"`

	// Indexing & Medicare IRMAA assumptions
	InflationBps           int    `json:"inflationBps,omitempty"`
	GivingInflationBps     int    `json:"givingInflationBps,omitempty"`
	IncomeInflationBps     int    `json:"incomeInflationBps,omitempty"`
	HealthcareInflationBps int    `json:"healthcareInflationBps,omitempty"`
	IRMAAIndexing          string `json:"irmaaIndexing,omitempty"`
	MedicareEnrollees      *int   `json:"medicareEnrollees,omitempty"`

	// Inline appreciated LTCG security lots (standalone mode; mutually exclusive with household brokerage hydration)
	AppreciatedLots []CharitableAppreciatedLot `json:"appreciatedLots,omitempty"`

	// Inline Traditional IRA accounts for QCD modeling (standalone mode)
	TraditionalIRAs            []CharitableTraditionalIRA `json:"traditionalIras,omitempty"`
	IncludeRMDInOrdinaryIncome *bool                      `json:"includeRmdInOrdinaryIncome,omitempty"`

	// Optional read-only household hydration (requires *Household / --db)
	AsOf                          string   `json:"asOf,omitempty"`
	IncludeHouseholdBrokerageLots *bool    `json:"includeHouseholdBrokerageLots,omitempty"`
	BrokerageAccountIDs           []string `json:"brokerageAccountIds,omitempty"`
	IRAAccountIDs                 []string `json:"iraAccountIds,omitempty"`
	ScenarioID                    string   `json:"scenarioId,omitempty"`

	// Statutory boundary & unsupported-election controls
	RequiredTaxTreatments []string `json:"requiredTaxTreatments,omitempty"`
}

// UnmarshalJSON strictly decodes a CharitableGivingComparisonRequest, rejecting
// unknown or duplicate fields, nulls, missing required fields, and explicitly
// blank optional string fields with exact RFC 6901 JSON pointers.
func (r *CharitableGivingComparisonRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		FirstCalendarYear             int                        `json:"firstCalendarYear"`
		Years                         int                        `json:"years"`
		BunchYears                    *int                       `json:"bunchYears,omitempty"`
		FilingStatus                  *string                    `json:"filingStatus,omitempty"`
		TaxpayerBirthDates            []string                   `json:"taxpayerBirthDates,omitempty"`
		AnnualGiving                  USD                        `json:"annualGiving"`
		OrdinaryIncome                USD                        `json:"ordinaryIncome"`
		LongTermCapitalGains          USD                        `json:"longTermCapitalGains,omitempty"`
		OtherNetInvestmentIncome      USD                        `json:"otherNetInvestmentIncome,omitempty"`
		SocialSecurityBenefits        USD                        `json:"socialSecurityBenefits,omitempty"`
		StateAndLocalTaxesPaid        USD                        `json:"stateAndLocalTaxesPaid,omitempty"`
		OtherItemizedDeductions       USD                        `json:"otherItemizedDeductions,omitempty"`
		PriorCashCarryforward         USD                        `json:"priorCashCarryforward,omitempty"`
		PriorLTCGLotCarryforward      USD                        `json:"priorLtcgLotCarryforward,omitempty"`
		InflationBps                  int                        `json:"inflationBps,omitempty"`
		GivingInflationBps            int                        `json:"givingInflationBps,omitempty"`
		IncomeInflationBps            int                        `json:"incomeInflationBps,omitempty"`
		HealthcareInflationBps        int                        `json:"healthcareInflationBps,omitempty"`
		IRMAAIndexing                 *string                    `json:"irmaaIndexing,omitempty"`
		MedicareEnrollees             *int                       `json:"medicareEnrollees,omitempty"`
		AppreciatedLots               []CharitableAppreciatedLot `json:"appreciatedLots,omitempty"`
		TraditionalIRAs               []CharitableTraditionalIRA `json:"traditionalIras,omitempty"`
		IncludeRMDInOrdinaryIncome    *bool                      `json:"includeRmdInOrdinaryIncome,omitempty"`
		AsOf                          *string                    `json:"asOf,omitempty"`
		IncludeHouseholdBrokerageLots *bool                      `json:"includeHouseholdBrokerageLots,omitempty"`
		BrokerageAccountIDs           []string                   `json:"brokerageAccountIds,omitempty"`
		IRAAccountIDs                 []string                   `json:"iraAccountIds,omitempty"`
		ScenarioID                    *string                    `json:"scenarioId,omitempty"`
		RequiredTaxTreatments         []string                   `json:"requiredTaxTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	filingStatus := ""
	if wire.FilingStatus != nil {
		if strings.TrimSpace(*wire.FilingStatus) == "" {
			return contractjson.At("filingStatus", errors.New("filingStatus must be nonblank"))
		}
		filingStatus = *wire.FilingStatus
	}
	irmaaIndexing := ""
	if wire.IRMAAIndexing != nil {
		if strings.TrimSpace(*wire.IRMAAIndexing) == "" {
			return contractjson.At("irmaaIndexing", errors.New("irmaaIndexing must be projected_indexed or frozen_2027"))
		}
		irmaaIndexing = *wire.IRMAAIndexing
	}
	asOf := ""
	if wire.AsOf != nil {
		if strings.TrimSpace(*wire.AsOf) == "" {
			return contractjson.At("asOf", errors.New("asOf must be a valid YYYY-MM-DD date"))
		}
		asOf = *wire.AsOf
	}
	scenarioID := ""
	if wire.ScenarioID != nil {
		if strings.TrimSpace(*wire.ScenarioID) == "" {
			return contractjson.At("scenarioId", errors.New("scenarioId must be nonblank"))
		}
		scenarioID = *wire.ScenarioID
	}
	bunchYears := 0
	if wire.BunchYears != nil {
		if *wire.BunchYears < 2 {
			return contractjson.At("bunchYears", errors.New("bunchYears must be at least 2"))
		}
		bunchYears = *wire.BunchYears
	}
	*r = CharitableGivingComparisonRequest{
		FirstCalendarYear:             wire.FirstCalendarYear,
		Years:                         wire.Years,
		BunchYears:                    bunchYears,
		FilingStatus:                  filingStatus,
		TaxpayerBirthDates:            wire.TaxpayerBirthDates,
		AnnualGiving:                  wire.AnnualGiving,
		OrdinaryIncome:                wire.OrdinaryIncome,
		LongTermCapitalGains:          wire.LongTermCapitalGains,
		OtherNetInvestmentIncome:      wire.OtherNetInvestmentIncome,
		SocialSecurityBenefits:        wire.SocialSecurityBenefits,
		StateAndLocalTaxesPaid:        wire.StateAndLocalTaxesPaid,
		OtherItemizedDeductions:       wire.OtherItemizedDeductions,
		PriorCashCarryforward:         wire.PriorCashCarryforward,
		PriorLTCGLotCarryforward:      wire.PriorLTCGLotCarryforward,
		InflationBps:                  wire.InflationBps,
		GivingInflationBps:            wire.GivingInflationBps,
		IncomeInflationBps:            wire.IncomeInflationBps,
		HealthcareInflationBps:        wire.HealthcareInflationBps,
		IRMAAIndexing:                 irmaaIndexing,
		MedicareEnrollees:             wire.MedicareEnrollees,
		AppreciatedLots:               wire.AppreciatedLots,
		TraditionalIRAs:               wire.TraditionalIRAs,
		IncludeRMDInOrdinaryIncome:    wire.IncludeRMDInOrdinaryIncome,
		AsOf:                          asOf,
		IncludeHouseholdBrokerageLots: wire.IncludeHouseholdBrokerageLots,
		BrokerageAccountIDs:           wire.BrokerageAccountIDs,
		IRAAccountIDs:                 wire.IRAAccountIDs,
		ScenarioID:                    scenarioID,
		RequiredTaxTreatments:         wire.RequiredTaxTreatments,
	}
	return nil
}

// CharitableAppreciatedLot describes one inline appreciated security lot
// candidate for charitable donation.
type CharitableAppreciatedLot struct {
	ID          string         `json:"id"`
	Symbol      string         `json:"symbol,omitempty"`
	Acquired    string         `json:"acquired,omitempty"`
	Shares      *ShareQuantity `json:"shares,omitempty"`
	CostBasis   USD            `json:"costBasis"`
	MarketValue USD            `json:"marketValue"`
}

// UnmarshalJSON strictly decodes one inline appreciated lot.
func (l *CharitableAppreciatedLot) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID          string         `json:"id"`
		Symbol      *string        `json:"symbol,omitempty"`
		Acquired    *string        `json:"acquired,omitempty"`
		Shares      *ShareQuantity `json:"shares,omitempty"`
		CostBasis   USD            `json:"costBasis"`
		MarketValue USD            `json:"marketValue"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	symbol := ""
	if wire.Symbol != nil {
		if strings.TrimSpace(*wire.Symbol) == "" {
			return contractjson.At("symbol", errors.New("symbol must be nonblank"))
		}
		symbol = *wire.Symbol
	}
	acquired := ""
	if wire.Acquired != nil {
		if strings.TrimSpace(*wire.Acquired) == "" {
			return contractjson.At("acquired", errors.New("acquired must be a valid YYYY-MM-DD date"))
		}
		acquired = *wire.Acquired
	}
	*l = CharitableAppreciatedLot{
		ID:          wire.ID,
		Symbol:      symbol,
		Acquired:    acquired,
		Shares:      wire.Shares,
		CostBasis:   wire.CostBasis,
		MarketValue: wire.MarketValue,
	}
	return nil
}

// CharitableTraditionalIRA describes one inline Traditional IRA for QCD and
// RMD evaluation.
type CharitableTraditionalIRA struct {
	ID                   string `json:"id"`
	OwnerBirthDate       string `json:"ownerBirthDate"`
	PriorDecemberBalance USD    `json:"priorDecemberBalance"`
	AnnualReturnBps      int    `json:"annualReturnBps,omitempty"`
	SoleSpouseBirthDate  string `json:"soleSpouseBirthDate,omitempty"`
}

// UnmarshalJSON strictly decodes one inline Traditional IRA entry.
func (a *CharitableTraditionalIRA) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                   string  `json:"id"`
		OwnerBirthDate       string  `json:"ownerBirthDate"`
		PriorDecemberBalance USD     `json:"priorDecemberBalance"`
		AnnualReturnBps      int     `json:"annualReturnBps,omitempty"`
		SoleSpouseBirthDate  *string `json:"soleSpouseBirthDate,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	soleSpouse := ""
	if wire.SoleSpouseBirthDate != nil {
		if strings.TrimSpace(*wire.SoleSpouseBirthDate) == "" {
			return contractjson.At("soleSpouseBirthDate", errors.New("soleSpouseBirthDate must be a valid YYYY-MM-DD date"))
		}
		soleSpouse = *wire.SoleSpouseBirthDate
	}
	*a = CharitableTraditionalIRA{
		ID:                   wire.ID,
		OwnerBirthDate:       wire.OwnerBirthDate,
		PriorDecemberBalance: wire.PriorDecemberBalance,
		AnnualReturnBps:      wire.AnnualReturnBps,
		SoleSpouseBirthDate:  soleSpouse,
	}
	return nil
}

// CharitableGivingComparisonResult reports the equal-horizon baseline and ranked
// charitable giving strategies in exact integer cents.
type CharitableGivingComparisonResult struct {
	Status                string                          `json:"status"` // "complete" | "unsupported"
	FirstCalendarYear     int                             `json:"firstCalendarYear"`
	Years                 int                             `json:"years"`
	BunchYears            int                             `json:"bunchYears"`
	FilingStatus          string                          `json:"filingStatus"`
	TotalCharitableTarget USD                             `json:"totalCharitableTarget"`
	RulesBasis            CharitableRulesBasis            `json:"rulesBasis"`
	Baseline              *CharitableBaselineSummary      `json:"baseline,omitempty"`
	RecommendedStrategy   string                          `json:"recommendedStrategy,omitempty"`
	Strategies            []CharitableStrategyResult      `json:"strategies"`
	HouseholdValuation    *CharitableHouseholdValuation   `json:"householdValuation,omitempty"`
	UnsupportedElections  []CharitableUnsupportedElection `json:"unsupportedElections"`
}

// CharitableRulesBasis records the statutory or projected rule basis for every
// federal tax component applied across the comparison horizon.
type CharitableRulesBasis struct {
	RulesVersion         string `json:"rulesVersion"`
	BracketsBasis        string `json:"bracketsBasis"`
	SeniorDeductionBasis string `json:"seniorDeductionBasis"`
	SALTBasis            string `json:"saltBasis"`
	QCDLimitBasis        string `json:"qcdLimitBasis"`
	IRMAABasis           string `json:"irmaaBasis"`
	NonItemizerBasis     string `json:"nonItemizerBasis"`
}

// CharitableBaselineSummary reports multi-year baseline tax and IRMAA totals
// with zero charitable giving.
type CharitableBaselineSummary struct {
	TotalFederalTax     USD                      `json:"totalFederalTax"`
	TotalIRMAASurcharge USD                      `json:"totalIrmaaSurcharge"`
	TotalCombinedCost   USD                      `json:"totalCombinedCost"`
	Years               []CharitableBaselineYear `json:"years"`
}

// CharitableBaselineYear reports one calendar year of the no-giving baseline.
type CharitableBaselineYear struct {
	CalendarYear              int    `json:"calendarYear"`
	RMDRequired               USD    `json:"rmdRequired"`
	AGI                       USD    `json:"agi"`
	TaxableSocialSecurity     USD    `json:"taxableSocialSecurity"`
	DeductionMethod           string `json:"deductionMethod"`
	StandardPlusAgedDeduction USD    `json:"standardPlusAgedDeduction"`
	SeniorEnhancedDeduction   USD    `json:"seniorEnhancedDeduction"`
	Section68Reduction        USD    `json:"section68Reduction"`
	TotalDeductionApplied     USD    `json:"totalDeductionApplied"`
	FederalOrdinaryTax        USD    `json:"federalOrdinaryTax"`
	FederalLTCGTax            USD    `json:"federalLtcgTax"`
	NIITTax                   USD    `json:"niitTax"`
	TotalFederalTax           USD    `json:"totalFederalTax"`
	IRMAAPremiumYear          int    `json:"irmaaPremiumYear"`
	IRMAASurcharge            USD    `json:"irmaaSurcharge"`
}

// CharitableStrategyResult reports multi-year totals, exact accounting
// identities, carryforwards, and annual rows for one charitable strategy.
type CharitableStrategyResult struct {
	Strategy                           string                      `json:"strategy"`
	Eligible                           bool                        `json:"eligible"`
	IneligibleReason                   string                      `json:"ineligibleReason,omitempty"`
	Rank                               *int                        `json:"rank,omitempty"`
	TotalCharitableGiving              USD                         `json:"totalCharitableGiving"`
	TotalCashGiven                     USD                         `json:"totalCashGiven"`
	TotalAppreciatedFMVGiven           USD                         `json:"totalAppreciatedFmvGiven"`
	TotalQCDGiven                      USD                         `json:"totalQcdGiven"`
	CurrentTaxSavings                  USD                         `json:"currentTaxSavings"`
	IRMAASavings                       USD                         `json:"irmaaSavings"`
	AvoidedCapitalGainsTax             USD                         `json:"avoidedCapitalGainsTax"`
	AvoidedEmbeddedIRATax              USD                         `json:"avoidedEmbeddedIraTax"`
	TotalTaxBenefit                    USD                         `json:"totalTaxBenefit"`
	NetAfterTaxCost                    USD                         `json:"netAfterTaxCost"`
	EffectiveTaxSavingsRateBps         int                         `json:"effectiveTaxSavingsRateBps"`
	TotalFloorDisallowed               USD                         `json:"totalFloorDisallowed"`
	TotalFloorPermanentlyLost          USD                         `json:"totalFloorPermanentlyLost"`
	TotalSection68Reduction            USD                         `json:"totalSection68Reduction"`
	CarryforwardConsumedWithoutBenefit USD                         `json:"carryforwardConsumedWithoutBenefit"`
	EndingCashCarryforward             USD                         `json:"endingCashCarryforward"`
	EndingLTCGLotCarryforward          USD                         `json:"endingLtcgLotCarryforward"`
	Years                              []CharitableStrategyYearRow `json:"years"`
}

// CharitableStrategyYearRow reports one calendar year of charitable giving,
// federal deductions, taxes, carryforward flows, and selected lots.
type CharitableStrategyYearRow struct {
	CalendarYear                       int                     `json:"calendarYear"`
	TotalGift                          USD                     `json:"totalGift"`
	CashGift                           USD                     `json:"cashGift"`
	AppreciatedFMVGift                 USD                     `json:"appreciatedFmvGift"`
	AppreciatedCostBasis               USD                     `json:"appreciatedCostBasis"`
	AppreciatedUnrealizedGain          USD                     `json:"appreciatedUnrealizedGain"`
	QCDApplied                         USD                     `json:"qcdApplied"`
	QCDAppliedToRMD                    USD                     `json:"qcdAppliedToRmd"`
	QCDBeyondRMD                       USD                     `json:"qcdBeyondRmd"`
	RMDRequired                        USD                     `json:"rmdRequired"`
	AGI                                USD                     `json:"agi"`
	TaxableSocialSecurity              USD                     `json:"taxableSocialSecurity"`
	DeductionMethod                    string                  `json:"deductionMethod"`
	StandardPlusAgedDeduction          USD                     `json:"standardPlusAgedDeduction"`
	NonItemizerCashDeduction           USD                     `json:"nonItemizerCashDeduction"`
	SeniorEnhancedDeduction            USD                     `json:"seniorEnhancedDeduction"`
	AGIFloorAmount                     USD                     `json:"agiFloorAmount"`
	ItemizedCharitableAllowed          USD                     `json:"itemizedCharitableAllowed"`
	Section68Reduction                 USD                     `json:"section68Reduction"`
	TotalDeductionApplied              USD                     `json:"totalDeductionApplied"`
	FederalOrdinaryTax                 USD                     `json:"federalOrdinaryTax"`
	FederalLTCGTax                     USD                     `json:"federalLtcgTax"`
	NIITTax                            USD                     `json:"niitTax"`
	TotalFederalTax                    USD                     `json:"totalFederalTax"`
	IRMAAPremiumYear                   int                     `json:"irmaaPremiumYear"`
	IRMAASurcharge                     USD                     `json:"irmaaSurcharge"`
	CurrentTaxSavings                  USD                     `json:"currentTaxSavings"`
	IRMAASavings                       USD                     `json:"irmaaSavings"`
	AvoidedCapitalGainsTax             USD                     `json:"avoidedCapitalGainsTax"`
	AvoidedEmbeddedIRATax              USD                     `json:"avoidedEmbeddedIraTax"`
	CarryforwardUsed                   USD                     `json:"carryforwardUsed"`
	CarryforwardConsumedWithoutBenefit USD                     `json:"carryforwardConsumedWithoutBenefit"`
	CarryforwardGenerated              USD                     `json:"carryforwardGenerated"`
	EndingCarryforward                 USD                     `json:"endingCarryforward"`
	SelectedLots                       []CharitableSelectedLot `json:"selectedLots,omitempty"`
}

// CharitableSelectedLot records one whole or partial appreciated long-term lot
// selected for donation in a strategy year.
type CharitableSelectedLot struct {
	AccountID      string         `json:"accountId,omitempty"`
	LotID          string         `json:"lotId"`
	Symbol         string         `json:"symbol,omitempty"`
	Acquired       string         `json:"acquired,omitempty"`
	Shares         *ShareQuantity `json:"shares,omitempty"`
	Partial        bool           `json:"partial"`
	CostBasis      USD            `json:"costBasis"`
	MarketValue    USD            `json:"marketValue"`
	UnrealizedGain USD            `json:"unrealizedGain"`
	GainRatioBps   int            `json:"gainRatioBps"`
}

// CharitableHouseholdValuation reports household brokerage quote completeness
// and hydrated IRA count when invoked via (*Household).CompareCharitableGiving.
type CharitableHouseholdValuation struct {
	AsOf                   string                          `json:"asOf,omitempty"`
	ValuationStatus        string                          `json:"valuationStatus"` // "complete" | "incomplete" | "not_requested"
	EligibleAppreciatedFMV Balance                         `json:"eligibleAppreciatedFmv"`
	HydratedIRACount       int                             `json:"hydratedIraCount"`
	Diagnostics            []CharitableHouseholdDiagnostic `json:"diagnostics"`
}

// CharitableHouseholdDiagnostic records one account, lot, quote, or scenario
// diagnostic produced during read-only household hydration.
type CharitableHouseholdDiagnostic struct {
	Scope     string `json:"scope"`
	Code      string `json:"code"`
	AccountID string `json:"accountId,omitempty"`
	LotID     string `json:"lotId,omitempty"`
	Symbol    string `json:"symbol,omitempty"`
	Message   string `json:"message"`
}

// CharitableUnsupportedElection identifies one declared or statutory boundary
// that prevents a complete charitable giving comparison.
type CharitableUnsupportedElection struct {
	Code    string `json:"code"`
	Pointer string `json:"pointer"`
	Message string `json:"message"`
}

type charitableLotCandidate struct {
	accountID            string
	id                   string
	symbol               string
	acquired             string
	acquiredDate         time.Time
	hasAcquired          bool
	shares               *ShareQuantity
	basisCents           int64
	fmvCents             int64
	alreadyPartiallyUsed bool
}

type charitableCarryforwardVintage struct {
	originYear int
	remaining  int64
}

type charitableYearContext struct {
	index                 int
	calendarYear          int
	giftDate              time.Time
	rules                 specialist.TaxRulesYear
	eligibleSeniors       int
	annualTargetCents     int64
	ordinaryIncomeCents   int64
	ltcgCents             int64
	otherNIICents         int64
	ssBenefitsCents       int64
	saltPaidCents         int64
	otherItemizedCents    int64
	baselineFederalTax    int64
	baselineIRMAASurcharg int64
}

// CompareCharitableGiving evaluates equal-horizon (1-10 calendar year)
// charitable giving strategies in-process without opening a household store.
func CompareCharitableGiving(ctx context.Context, req CharitableGivingComparisonRequest) (CharitableGivingComparisonResult, error) {
	var empty CharitableGivingComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	if err := validateCharitableHydrationExclusivity(req); err != nil {
		return empty, err
	}
	if req.IncludeHouseholdBrokerageLots != nil && *req.IncludeHouseholdBrokerageLots {
		return empty, contractjson.At("includeHouseholdBrokerageLots", errors.New("household brokerage hydration requires a household; use (*Household).CompareCharitableGiving"))
	}
	if len(req.BrokerageAccountIDs) > 0 {
		return empty, contractjson.At("brokerageAccountIds", errors.New("household brokerage account hydration requires a household; use (*Household).CompareCharitableGiving"))
	}
	if len(req.IRAAccountIDs) > 0 {
		return empty, contractjson.At("iraAccountIds", errors.New("household IRA account hydration requires a household; use (*Household).CompareCharitableGiving"))
	}
	if req.ScenarioID != "" {
		return empty, contractjson.At("scenarioId", errors.New("saved scenario references require a household; use (*Household).CompareCharitableGiving"))
	}
	lots, err := buildInlineCharitableLots(req.AppreciatedLots)
	if err != nil {
		return empty, err
	}
	return compareCharitableGivingCore(ctx, req, lots, nil)
}

func validateCharitableHydrationExclusivity(req CharitableGivingComparisonRequest) error {
	wantsHouseholdLots := (req.IncludeHouseholdBrokerageLots != nil && *req.IncludeHouseholdBrokerageLots) || len(req.BrokerageAccountIDs) > 0
	if len(req.AppreciatedLots) > 0 && wantsHouseholdLots {
		return contractjson.At("appreciatedLots", errors.New("supply either inline appreciatedLots or household brokerage lot hydration, not both"))
	}
	return nil
}

func buildInlineCharitableLots(inline []CharitableAppreciatedLot) ([]charitableLotCandidate, error) {
	if len(inline) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(inline))
	out := make([]charitableLotCandidate, 0, len(inline))
	for i, lot := range inline {
		id := strings.TrimSpace(lot.ID)
		if id == "" || id != lot.ID {
			return nil, contractjson.At("appreciatedLots", contractjson.At(strconv.Itoa(i), contractjson.At("id", errors.New("lot id must be nonblank without surrounding whitespace"))))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At("appreciatedLots", contractjson.At(strconv.Itoa(i), contractjson.At("id", fmt.Errorf("duplicate lot id %q", id))))
		}
		seen[id] = struct{}{}
		var acquiredDate time.Time
		hasAcquired := false
		if lot.Acquired != "" {
			d, ok := parseGregorianDate(lot.Acquired)
			if !ok {
				return nil, contractjson.At("appreciatedLots", contractjson.At(strconv.Itoa(i), contractjson.At("acquired", errors.New("acquired must be a valid YYYY-MM-DD date"))))
			}
			acquiredDate = d
			hasAcquired = true
		}
		var sharesCopy *ShareQuantity
		if lot.Shares != nil {
			if lot.Shares.cmp(ShareQuantity{}) <= 0 {
				return nil, contractjson.At("appreciatedLots", contractjson.At(strconv.Itoa(i), contractjson.At("shares", errors.New("shares must be positive"))))
			}
			q := *lot.Shares
			sharesCopy = &q
		}
		if lot.CostBasis.Cents() < 0 {
			return nil, contractjson.At("appreciatedLots", contractjson.At(strconv.Itoa(i), contractjson.At("costBasis", errors.New("costBasis must be nonnegative"))))
		}
		if lot.MarketValue.Cents() <= lot.CostBasis.Cents() {
			return nil, contractjson.At("appreciatedLots", contractjson.At(strconv.Itoa(i), contractjson.At("marketValue", errors.New("marketValue must exceed costBasis (positive unrealized gain required)"))))
		}
		out = append(out, charitableLotCandidate{
			id:           id,
			symbol:       strings.TrimSpace(lot.Symbol),
			acquired:     lot.Acquired,
			acquiredDate: acquiredDate,
			hasAcquired:  hasAcquired,
			shares:       sharesCopy,
			basisCents:   lot.CostBasis.Cents(),
			fmvCents:     lot.MarketValue.Cents(),
		})
	}
	return out, nil
}

func validateCharitableCoreRequest(req CharitableGivingComparisonRequest) (effectiveBunchYears int, asOfDate time.Time, hasAsOf bool, err error) {
	if req.FirstCalendarYear < charitableMinCalendarYear {
		return 0, time.Time{}, false, contractjson.At("firstCalendarYear", fmt.Errorf("firstCalendarYear must be >= %d", charitableMinCalendarYear))
	}
	if req.Years < charitableMinYears || req.Years > charitableMaxYears {
		return 0, time.Time{}, false, contractjson.At("years", fmt.Errorf("years must be between %d and %d", charitableMinYears, charitableMaxYears))
	}
	if req.BunchYears != 0 {
		if req.Years < 2 {
			return 0, time.Time{}, false, contractjson.At("bunchYears", errors.New("bunchYears requires years >= 2"))
		}
		if req.BunchYears < 2 || req.BunchYears > req.Years {
			return 0, time.Time{}, false, contractjson.At("bunchYears", fmt.Errorf("bunchYears must be between 2 and %d", req.Years))
		}
		effectiveBunchYears = req.BunchYears
	} else if req.Years >= 2 {
		effectiveBunchYears = req.Years
	} else {
		effectiveBunchYears = 2
	}

	maxFilers, ok := charitableMaxFilersForStatus(req.FilingStatus)
	if !ok {
		return 0, time.Time{}, false, contractjson.At("filingStatus", errors.New("filingStatus must be single, married_joint, married_separate, or head_of_household"))
	}
	if len(req.TaxpayerBirthDates) > maxFilers {
		return 0, time.Time{}, false, contractjson.At("taxpayerBirthDates", fmt.Errorf("supply at most %d taxpayer birth date(s) for %s", maxFilers, req.FilingStatus))
	}
	for i, d := range req.TaxpayerBirthDates {
		if _, valid := parseGregorianDate(d); !valid {
			return 0, time.Time{}, false, contractjson.At("taxpayerBirthDates", contractjson.At(strconv.Itoa(i), errors.New("birth date must be a valid YYYY-MM-DD date")))
		}
	}

	if req.AnnualGiving.Cents() <= 0 {
		return 0, time.Time{}, false, contractjson.At("annualGiving", errors.New("annualGiving must be positive"))
	}
	nonNegUSD := []struct {
		field string
		val   USD
	}{
		{"ordinaryIncome", req.OrdinaryIncome},
		{"longTermCapitalGains", req.LongTermCapitalGains},
		{"otherNetInvestmentIncome", req.OtherNetInvestmentIncome},
		{"socialSecurityBenefits", req.SocialSecurityBenefits},
		{"stateAndLocalTaxesPaid", req.StateAndLocalTaxesPaid},
		{"otherItemizedDeductions", req.OtherItemizedDeductions},
		{"priorCashCarryforward", req.PriorCashCarryforward},
		{"priorLtcgLotCarryforward", req.PriorLTCGLotCarryforward},
	}
	for _, check := range nonNegUSD {
		if check.val.Cents() < 0 {
			return 0, time.Time{}, false, contractjson.At(check.field, fmt.Errorf("%s must be nonnegative", check.field))
		}
	}

	bpsChecks := []struct {
		field string
		val   int
	}{
		{"inflationBps", req.InflationBps},
		{"givingInflationBps", req.GivingInflationBps},
		{"incomeInflationBps", req.IncomeInflationBps},
		{"healthcareInflationBps", req.HealthcareInflationBps},
	}
	for _, check := range bpsChecks {
		if check.val < 0 || check.val > charitableMaxRateBps {
			return 0, time.Time{}, false, contractjson.At(check.field, fmt.Errorf("%s must be between 0 and %d", check.field, charitableMaxRateBps))
		}
	}

	if req.IRMAAIndexing != "" && req.IRMAAIndexing != specialist.IRMAABasisProjectedIndexed && req.IRMAAIndexing != "frozen_2027" {
		return 0, time.Time{}, false, contractjson.At("irmaaIndexing", errors.New("irmaaIndexing must be projected_indexed or frozen_2027"))
	}
	if req.MedicareEnrollees != nil && (*req.MedicareEnrollees < 0 || *req.MedicareEnrollees > maxFilers) {
		return 0, time.Time{}, false, contractjson.At("medicareEnrollees", fmt.Errorf("medicareEnrollees must be between 0 and %d for %s", maxFilers, req.FilingStatus))
	}

	seenIRAs := make(map[string]struct{}, len(req.TraditionalIRAs))
	for i, ira := range req.TraditionalIRAs {
		id := strings.TrimSpace(ira.ID)
		if id == "" || id != ira.ID {
			return 0, time.Time{}, false, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("id", errors.New("IRA id must be nonblank without surrounding whitespace"))))
		}
		if _, dup := seenIRAs[id]; dup {
			return 0, time.Time{}, false, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("id", fmt.Errorf("duplicate IRA id %q", id))))
		}
		seenIRAs[id] = struct{}{}
		if _, valid := parseGregorianDate(ira.OwnerBirthDate); !valid {
			return 0, time.Time{}, false, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("ownerBirthDate", errors.New("ownerBirthDate must be a valid YYYY-MM-DD date"))))
		}
		if ira.PriorDecemberBalance.Cents() < 0 {
			return 0, time.Time{}, false, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("priorDecemberBalance", errors.New("priorDecemberBalance must be nonnegative"))))
		}
		if ira.AnnualReturnBps < charitableMinIRAReturnBps || ira.AnnualReturnBps > charitableMaxIRAReturnBps {
			return 0, time.Time{}, false, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("annualReturnBps", fmt.Errorf("annualReturnBps must be between %d and %d", charitableMinIRAReturnBps, charitableMaxIRAReturnBps))))
		}
		if ira.SoleSpouseBirthDate != "" {
			if _, valid := parseGregorianDate(ira.SoleSpouseBirthDate); !valid {
				return 0, time.Time{}, false, contractjson.At("traditionalIras", contractjson.At(strconv.Itoa(i), contractjson.At("soleSpouseBirthDate", errors.New("soleSpouseBirthDate must be a valid YYYY-MM-DD date"))))
			}
		}
	}

	if req.AsOf != "" {
		d, valid := parseGregorianDate(req.AsOf)
		if !valid {
			return 0, time.Time{}, false, contractjson.At("asOf", errors.New("asOf must be a valid YYYY-MM-DD date"))
		}
		asOfDate = d
		hasAsOf = true
	}
	for i, id := range req.BrokerageAccountIDs {
		if strings.TrimSpace(id) == "" {
			return 0, time.Time{}, false, contractjson.At("brokerageAccountIds", contractjson.At(strconv.Itoa(i), errors.New("brokerage account id must be nonblank")))
		}
	}
	for i, id := range req.IRAAccountIDs {
		if strings.TrimSpace(id) == "" {
			return 0, time.Time{}, false, contractjson.At("iraAccountIds", contractjson.At(strconv.Itoa(i), errors.New("IRA account id must be nonblank")))
		}
	}
	for i, treatment := range req.RequiredTaxTreatments {
		if strings.TrimSpace(treatment) == "" {
			return 0, time.Time{}, false, contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), errors.New("requiredTaxTreatments entry must be nonblank")))
		}
	}

	return effectiveBunchYears, asOfDate, hasAsOf, nil
}

func charitableMaxFilersForStatus(filingStatus string) (int, bool) {
	switch filingStatus {
	case "single", "married_separate", "head_of_household":
		return 1, true
	case "married_joint":
		return 2, true
	default:
		return 0, false
	}
}

func compareCharitableGivingCore(
	ctx context.Context,
	req CharitableGivingComparisonRequest,
	lots []charitableLotCandidate,
	householdValuation *CharitableHouseholdValuation,
) (CharitableGivingComparisonResult, error) {
	var empty CharitableGivingComparisonResult
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	effectiveBunchYears, asOfDate, hasAsOf, err := validateCharitableCoreRequest(req)
	if err != nil {
		return empty, err
	}

	yearCtxs := make([]charitableYearContext, req.Years)
	var totalCharitableTarget int64
	for t := 0; t < req.Years; t++ {
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		calYear := req.FirstCalendarYear + t
		rules, err := specialist.ResolveTaxRulesYear(calYear, req.FilingStatus, req.InflationBps)
		if err != nil {
			return empty, err
		}
		eligibleSeniors, err := specialist.EligibleSeniorCount(calYear, req.TaxpayerBirthDates)
		if err != nil {
			return empty, err
		}
		annualTarget, err := specialist.ScaleCentsHalfUp(req.AnnualGiving.Cents(), req.GivingInflationBps, t)
		if err != nil {
			return empty, err
		}
		ordIncome, err := specialist.ScaleCentsHalfUp(req.OrdinaryIncome.Cents(), req.IncomeInflationBps, t)
		if err != nil {
			return empty, err
		}
		ltcgIncome, err := specialist.ScaleCentsHalfUp(req.LongTermCapitalGains.Cents(), req.IncomeInflationBps, t)
		if err != nil {
			return empty, err
		}
		otherNII, err := specialist.ScaleCentsHalfUp(req.OtherNetInvestmentIncome.Cents(), req.IncomeInflationBps, t)
		if err != nil {
			return empty, err
		}
		ssBenefits, err := specialist.ScaleCentsHalfUp(req.SocialSecurityBenefits.Cents(), req.IncomeInflationBps, t)
		if err != nil {
			return empty, err
		}
		saltPaid, err := specialist.ScaleCentsHalfUp(req.StateAndLocalTaxesPaid.Cents(), req.IncomeInflationBps, t)
		if err != nil {
			return empty, err
		}
		otherItemized, err := specialist.ScaleCentsHalfUp(req.OtherItemizedDeductions.Cents(), req.IncomeInflationBps, t)
		if err != nil {
			return empty, err
		}
		var ok bool
		totalCharitableTarget, ok = addCheckedInt64(totalCharitableTarget, annualTarget)
		if !ok {
			return empty, errors.New("total charitable target exceeds supported USD range")
		}

		giftDate := time.Date(calYear, time.December, 31, 0, 0, 0, 0, time.UTC)
		if hasAsOf {
			giftDate = asOfDate.AddDate(t, 0, 0)
		}

		yearCtxs[t] = charitableYearContext{
			index:               t,
			calendarYear:        calYear,
			giftDate:            giftDate,
			rules:               rules,
			eligibleSeniors:     eligibleSeniors,
			annualTargetCents:   annualTarget,
			ordinaryIncomeCents: ordIncome,
			ltcgCents:           ltcgIncome,
			otherNIICents:       otherNII,
			ssBenefitsCents:     ssBenefits,
			saltPaidCents:       saltPaid,
			otherItemizedCents:  otherItemized,
		}
	}

	firstRules := yearCtxs[0].rules
	lastRules := yearCtxs[len(yearCtxs)-1].rules
	rulesBasis := CharitableRulesBasis{
		RulesVersion:         specialist.TaxRulesInfo().RulesVersion,
		BracketsBasis:        lastRules.BracketsBasis,
		SeniorDeductionBasis: firstRules.SeniorDeductionBasis,
		SALTBasis:            lastRules.SALTBasis,
		QCDLimitBasis:        lastRules.QCDLimitBasis,
		IRMAABasis:           specialist.IRMAABasisNotApplicable,
		NonItemizerBasis:     specialist.TaxRuleBasisStatutoryUnindexed,
	}

	baseline, err := computeCharitableBaseline(yearCtxs)
	if err != nil {
		return empty, err
	}

	annualSchedule := make([]int64, req.Years)
	for t := range yearCtxs {
		annualSchedule[t] = yearCtxs[t].annualTargetCents
	}
	bunchedSchedule := buildBunchedSchedule(annualSchedule, effectiveBunchYears)

	annualCash, err := evaluateCharitableGiftStrategy(
		CharitableStrategyAnnualCash,
		req,
		yearCtxs,
		annualSchedule,
		nil,
		false,
		true,
	)
	if err != nil {
		return empty, err
	}

	appreciatedLotsRes, err := evaluateAppreciatedLotsStrategy(
		CharitableStrategyAppreciatedLots,
		req,
		yearCtxs,
		annualSchedule,
		lots,
		false,
	)
	if err != nil {
		return empty, err
	}

	var cashDAFRes CharitableStrategyResult
	if req.Years < 2 {
		cashDAFRes = ineligibleCharitableStrategy(CharitableStrategyCashDAFBunching, CharitableIneligibleHorizonTooShort)
	} else {
		cashDAFRes, err = evaluateCharitableGiftStrategy(
			CharitableStrategyCashDAFBunching,
			req,
			yearCtxs,
			bunchedSchedule,
			nil,
			true,
			false,
		)
		if err != nil {
			return empty, err
		}
	}

	var lotsDAFRes CharitableStrategyResult
	if req.Years < 2 {
		lotsDAFRes = ineligibleCharitableStrategy(CharitableStrategyAppreciatedLotsDAFBunching, CharitableIneligibleHorizonTooShort)
	} else {
		lotsDAFRes, err = evaluateAppreciatedLotsStrategy(
			CharitableStrategyAppreciatedLotsDAFBunching,
			req,
			yearCtxs,
			bunchedSchedule,
			lots,
			true,
		)
		if err != nil {
			return empty, err
		}
	}

	qcdRes := evaluateCharitableQCDStub(req)

	strategies := rankCharitableStrategies([]CharitableStrategyResult{
		annualCash,
		appreciatedLotsRes,
		cashDAFRes,
		lotsDAFRes,
		qcdRes,
	})

	recommended := ""
	if len(strategies) > 0 && strategies[0].Eligible {
		recommended = strategies[0].Strategy
	}

	return CharitableGivingComparisonResult{
		Status:                "complete",
		FirstCalendarYear:     req.FirstCalendarYear,
		Years:                 req.Years,
		BunchYears:            effectiveBunchYears,
		FilingStatus:          req.FilingStatus,
		TotalCharitableTarget: USDFromCents(totalCharitableTarget),
		RulesBasis:            rulesBasis,
		Baseline:              &baseline,
		RecommendedStrategy:   recommended,
		Strategies:            strategies,
		HouseholdValuation:    householdValuation,
		UnsupportedElections:  []CharitableUnsupportedElection{},
	}, nil
}

func evaluateCharitableQCDStub(req CharitableGivingComparisonRequest) CharitableStrategyResult {
	reason := CharitableIneligibleNoTraditionalIRA
	if len(req.TraditionalIRAs) > 0 {
		reason = CharitableIneligibleQCDNotYetEnabled
	}
	return ineligibleCharitableStrategy(CharitableStrategyQCD, reason)
}

func ineligibleCharitableStrategy(strategy, reason string) CharitableStrategyResult {
	return CharitableStrategyResult{
		Strategy:         strategy,
		Eligible:         false,
		IneligibleReason: reason,
		Years:            []CharitableStrategyYearRow{},
	}
}

func buildBunchedSchedule(annual []int64, bunchYears int) []int64 {
	out := make([]int64, len(annual))
	if bunchYears < 2 || len(annual) < 2 {
		return out
	}
	for t := 0; t < len(annual); t += bunchYears {
		end := min(t+bunchYears, len(annual))
		var sum int64
		for k := t; k < end; k++ {
			sum += annual[k]
		}
		out[t] = sum
	}
	return out
}

func computeCharitableBaseline(yearCtxs []charitableYearContext) (CharitableBaselineSummary, error) {
	rows := make([]CharitableBaselineYear, len(yearCtxs))
	var totalTax, totalIRMAA int64
	for i := range yearCtxs {
		yc := &yearCtxs[i]
		agi, ok := addCheckedInt64(yc.ordinaryIncomeCents, yc.ltcgCents)
		if !ok {
			return CharitableBaselineSummary{}, errors.New("baseline AGI exceeds supported USD range")
		}
		magi := agi
		saltCap, err := yc.rules.EffectiveSALTCapCents(magi)
		if err != nil {
			return CharitableBaselineSummary{}, err
		}
		deductibleSALT := min(yc.saltPaidCents, saltCap)
		grossItemized, ok := addCheckedInt64(deductibleSALT, yc.otherItemizedCents)
		if !ok {
			return CharitableBaselineSummary{}, errors.New("baseline itemized deductions exceed supported USD range")
		}
		ded, err := yc.rules.DeductionWithSeniorAndItemizedCents(agi, magi, yc.eligibleSeniors, grossItemized, 0)
		if err != nil {
			return CharitableBaselineSummary{}, err
		}
		ordTaxable, ltcgTaxable, err := yc.rules.DeductionSplitCents(yc.ordinaryIncomeCents, yc.ltcgCents, ded.TotalDeductionCents)
		if err != nil {
			return CharitableBaselineSummary{}, err
		}
		ordTax, err := yc.rules.OrdinaryTaxCents(ordTaxable)
		if err != nil {
			return CharitableBaselineSummary{}, err
		}
		ltcgTax, err := yc.rules.LTCGTaxCents(ordTaxable, ltcgTaxable)
		if err != nil {
			return CharitableBaselineSummary{}, err
		}
		nii, ok := addCheckedInt64(yc.ltcgCents, yc.otherNIICents)
		if !ok {
			return CharitableBaselineSummary{}, errors.New("baseline net investment income exceeds supported USD range")
		}
		niitTax, err := yc.rules.NIITTaxCents(magi, nii)
		if err != nil {
			return CharitableBaselineSummary{}, err
		}
		yearFedTax, ok := addCheckedInt64(ordTax, ltcgTax)
		if !ok {
			return CharitableBaselineSummary{}, errors.New("baseline federal tax exceeds supported USD range")
		}
		yearFedTax, ok = addCheckedInt64(yearFedTax, niitTax)
		if !ok {
			return CharitableBaselineSummary{}, errors.New("baseline federal tax exceeds supported USD range")
		}

		yc.baselineFederalTax = yearFedTax
		yc.baselineIRMAASurcharg = 0

		totalTax, ok = addCheckedInt64(totalTax, yearFedTax)
		if !ok {
			return CharitableBaselineSummary{}, errors.New("baseline total federal tax exceeds supported USD range")
		}
		rows[i] = CharitableBaselineYear{
			CalendarYear:              yc.calendarYear,
			AGI:                       USDFromCents(agi),
			DeductionMethod:           ded.Method,
			StandardPlusAgedDeduction: USDFromCents(ded.StandardPlusAgedCents),
			SeniorEnhancedDeduction:   USDFromCents(ded.SeniorEnhancedDeductionCents),
			Section68Reduction:        USDFromCents(ded.Section68ReductionCents),
			TotalDeductionApplied:     USDFromCents(ded.TotalDeductionCents),
			FederalOrdinaryTax:        USDFromCents(ordTax),
			FederalLTCGTax:            USDFromCents(ltcgTax),
			NIITTax:                   USDFromCents(niitTax),
			TotalFederalTax:           USDFromCents(yearFedTax),
			IRMAAPremiumYear:          yc.calendarYear + 2,
		}
	}
	combined, ok := addCheckedInt64(totalTax, totalIRMAA)
	if !ok {
		return CharitableBaselineSummary{}, errors.New("baseline combined cost exceeds supported USD range")
	}
	return CharitableBaselineSummary{
		TotalFederalTax:     USDFromCents(totalTax),
		TotalIRMAASurcharge: USDFromCents(totalIRMAA),
		TotalCombinedCost:   USDFromCents(combined),
		Years:               rows,
	}, nil
}

func evaluateAppreciatedLotsStrategy(
	strategy string,
	req CharitableGivingComparisonRequest,
	yearCtxs []charitableYearContext,
	schedule []int64,
	lots []charitableLotCandidate,
	isDAF bool,
) (CharitableStrategyResult, error) {
	if len(lots) == 0 {
		return ineligibleCharitableStrategy(strategy, CharitableIneligibleNoAppreciatedLots), nil
	}
	res, err := evaluateCharitableGiftStrategy(strategy, req, yearCtxs, schedule, lots, isDAF, !isDAF)
	if err != nil {
		return CharitableStrategyResult{}, err
	}
	if res.TotalAppreciatedFMVGiven.Cents() == 0 {
		return ineligibleCharitableStrategy(strategy, CharitableIneligibleNoAppreciatedLots), nil
	}
	return res, nil
}

func evaluateCharitableGiftStrategy(
	strategy string,
	req CharitableGivingComparisonRequest,
	yearCtxs []charitableYearContext,
	schedule []int64,
	lots []charitableLotCandidate,
	isDAF bool,
	allowCashNonItemizer bool,
) (CharitableStrategyResult, error) {
	pool := cloneCharitableLots(lots)

	var cashCF, propCF []charitableCarryforwardVintage
	if req.PriorCashCarryforward.Cents() > 0 {
		cashCF = append(cashCF, charitableCarryforwardVintage{
			originYear: req.FirstCalendarYear - 1,
			remaining:  req.PriorCashCarryforward.Cents(),
		})
	}
	if req.PriorLTCGLotCarryforward.Cents() > 0 {
		propCF = append(propCF, charitableCarryforwardVintage{
			originYear: req.FirstCalendarYear - 1,
			remaining:  req.PriorLTCGLotCarryforward.Cents(),
		})
	}

	rows := make([]CharitableStrategyYearRow, len(yearCtxs))
	var (
		totalGiving                  int64
		totalCashGiven               int64
		totalAppreciatedFMV          int64
		totalCurrentTaxSavings       int64
		totalIRMAASavings            int64
		totalAvoidedCapGains         int64
		totalFloorDisallowed         int64
		totalFloorPermanentlyLost    int64
		totalSection68Reduction      int64
		totalCFConsumedWithoutBenefi int64
	)

	for i := range yearCtxs {
		yc := yearCtxs[i]
		target := schedule[i]

		// Expire any carryforward vintages older than CharitableCarryforwardYears before use.
		cashCF = pruneExpiredCarryforwards(cashCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, false)
		propCF = pruneExpiredCarryforwards(propCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, false)

		var (
			selectedLots      []CharitableSelectedLot
			appreciatedFMV    int64
			appreciatedBasis  int64
			appreciatedGain   int64
			cashGift          int64
			nonItemizerCash   int64
			agiFloorDisplayed int64
		)
		if target > 0 {
			if len(pool) > 0 {
				var err error
				selectedLots, appreciatedFMV, appreciatedBasis, appreciatedGain, err = selectAppreciatedLots(pool, yc.giftDate, target)
				if err != nil {
					return CharitableStrategyResult{}, err
				}
			}
			cashGift = target - appreciatedFMV
		}
		if allowCashNonItemizer && !isDAF {
			nonItemizerCash = cashGift
		}

		agi, ok := addCheckedInt64(yc.ordinaryIncomeCents, yc.ltcgCents)
		if !ok {
			return CharitableStrategyResult{}, errors.New("AGI exceeds supported USD range")
		}
		magi := agi

		priorCashTotal := sumCarryforwardPool(cashCF)
		priorPropTotal := sumCarryforwardPool(propCF)

		charAllow, err := yc.rules.CharitableItemizedAllowanceCents(
			agi,
			cashGift,
			appreciatedFMV,
			priorCashTotal,
			priorPropTotal,
		)
		if err != nil {
			return CharitableStrategyResult{}, err
		}

		saltCap, err := yc.rules.EffectiveSALTCapCents(magi)
		if err != nil {
			return CharitableStrategyResult{}, err
		}
		deductibleSALT := min(yc.saltPaidCents, saltCap)
		grossItemized, ok := addCheckedInt64(deductibleSALT, yc.otherItemizedCents)
		if !ok {
			return CharitableStrategyResult{}, errors.New("itemized deductions exceed supported USD range")
		}
		grossItemized, ok = addCheckedInt64(grossItemized, charAllow.TotalAllowedCents)
		if !ok {
			return CharitableStrategyResult{}, errors.New("itemized deductions exceed supported USD range")
		}

		ded, err := yc.rules.DeductionWithSeniorAndItemizedCents(
			agi,
			magi,
			yc.eligibleSeniors,
			grossItemized,
			nonItemizerCash,
		)
		if err != nil {
			return CharitableStrategyResult{}, err
		}

		ordTaxable, ltcgTaxable, err := yc.rules.DeductionSplitCents(yc.ordinaryIncomeCents, yc.ltcgCents, ded.TotalDeductionCents)
		if err != nil {
			return CharitableStrategyResult{}, err
		}
		ordTax, err := yc.rules.OrdinaryTaxCents(ordTaxable)
		if err != nil {
			return CharitableStrategyResult{}, err
		}
		ltcgTax, err := yc.rules.LTCGTaxCents(ordTaxable, ltcgTaxable)
		if err != nil {
			return CharitableStrategyResult{}, err
		}
		nii, ok := addCheckedInt64(yc.ltcgCents, yc.otherNIICents)
		if !ok {
			return CharitableStrategyResult{}, errors.New("net investment income exceeds supported USD range")
		}
		niitTax, err := yc.rules.NIITTaxCents(magi, nii)
		if err != nil {
			return CharitableStrategyResult{}, err
		}
		yearFedTax, ok := addCheckedInt64(ordTax, ltcgTax)
		if !ok {
			return CharitableStrategyResult{}, errors.New("federal tax exceeds supported USD range")
		}
		yearFedTax, ok = addCheckedInt64(yearFedTax, niitTax)
		if !ok {
			return CharitableStrategyResult{}, errors.New("federal tax exceeds supported USD range")
		}

		var avoidedCapGains int64
		if appreciatedGain > 0 {
			avoidedCapGains, err = computeAvoidedCapitalGainsTaxCents(
				yc.rules,
				yc.ordinaryIncomeCents,
				yc.ltcgCents,
				nii,
				magi,
				ded.TotalDeductionCents,
				ltcgTax,
				niitTax,
				appreciatedGain,
			)
			if err != nil {
				return CharitableStrategyResult{}, err
			}
		}

		// Apply FIFO carryforward consumption and generation.
		// Under Treas. Reg. §1.170A-10(a)(2), taking the standard deduction in a
		// carryover year still consumes prior carryforwards as if the taxpayer
		// had itemized, yielding zero deduction benefit.
		cashCF = consumeCarryforwardFIFO(cashCF, charAllow.PriorCashCarryforwardUsedCents)
		propCF = consumeCarryforwardFIFO(propCF, charAllow.PriorPropertyCarryforwardUsedCents)

		priorConsumed := charAllow.PriorCashCarryforwardUsedCents + charAllow.PriorPropertyCarryforwardUsedCents
		var (
			itemizedCharitableAllowed int64
			cfUsed                    int64
			cfConsumedWithoutBenefit  int64
		)
		if ded.Method == "itemized" {
			itemizedCharitableAllowed = charAllow.TotalAllowedCents
			cfUsed = priorConsumed
			if cashGift > 0 || appreciatedFMV > 0 {
				agiFloorDisplayed = charAllow.AGIFloorCents
			}
			totalFloorDisallowed += charAllow.FloorDisallowedCents
			totalFloorPermanentlyLost += charAllow.FloorPermanentlyLostCents
			totalSection68Reduction += ded.Section68ReductionCents
		} else {
			cfConsumedWithoutBenefit = priorConsumed
			totalCFConsumedWithoutBenefi += cfConsumedWithoutBenefit
		}

		if charAllow.NewCashCarryforwardCents > 0 {
			cashCF = append(cashCF, charitableCarryforwardVintage{
				originYear: yc.calendarYear,
				remaining:  charAllow.NewCashCarryforwardCents,
			})
		}
		if charAllow.NewPropertyCarryforwardCents > 0 {
			propCF = append(propCF, charitableCarryforwardVintage{
				originYear: yc.calendarYear,
				remaining:  charAllow.NewPropertyCarryforwardCents,
			})
		}
		cfGenerated := charAllow.NewCashCarryforwardCents + charAllow.NewPropertyCarryforwardCents

		// Drop vintages that cannot be carried into calendarYear+1 (expired after 5th succeeding year).
		cashCF = pruneExpiredCarryforwards(cashCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, true)
		propCF = pruneExpiredCarryforwards(propCF, yc.calendarYear, yc.rules.CharitableCarryforwardYears, true)
		endingCF := sumCarryforwardPool(cashCF) + sumCarryforwardPool(propCF)

		yearCurrentTaxSavings := yc.baselineFederalTax - yearFedTax
		yearIRMAASavings := yc.baselineIRMAASurcharg

		totalGiving += target
		totalCashGiven += cashGift
		totalAppreciatedFMV += appreciatedFMV
		totalCurrentTaxSavings += yearCurrentTaxSavings
		totalIRMAASavings += yearIRMAASavings
		totalAvoidedCapGains += avoidedCapGains

		rows[i] = CharitableStrategyYearRow{
			CalendarYear:                       yc.calendarYear,
			TotalGift:                          USDFromCents(target),
			CashGift:                           USDFromCents(cashGift),
			AppreciatedFMVGift:                 USDFromCents(appreciatedFMV),
			AppreciatedCostBasis:               USDFromCents(appreciatedBasis),
			AppreciatedUnrealizedGain:          USDFromCents(appreciatedGain),
			AGI:                                USDFromCents(agi),
			DeductionMethod:                    ded.Method,
			StandardPlusAgedDeduction:          USDFromCents(ded.StandardPlusAgedCents),
			NonItemizerCashDeduction:           USDFromCents(ded.NonItemizerCashDeductionCents),
			SeniorEnhancedDeduction:            USDFromCents(ded.SeniorEnhancedDeductionCents),
			AGIFloorAmount:                     USDFromCents(agiFloorDisplayed),
			ItemizedCharitableAllowed:          USDFromCents(itemizedCharitableAllowed),
			Section68Reduction:                 USDFromCents(ded.Section68ReductionCents),
			TotalDeductionApplied:              USDFromCents(ded.TotalDeductionCents),
			FederalOrdinaryTax:                 USDFromCents(ordTax),
			FederalLTCGTax:                     USDFromCents(ltcgTax),
			NIITTax:                            USDFromCents(niitTax),
			TotalFederalTax:                    USDFromCents(yearFedTax),
			IRMAAPremiumYear:                   yc.calendarYear + 2,
			CurrentTaxSavings:                  USDFromCents(yearCurrentTaxSavings),
			IRMAASavings:                       USDFromCents(yearIRMAASavings),
			AvoidedCapitalGainsTax:             USDFromCents(avoidedCapGains),
			CarryforwardUsed:                   USDFromCents(cfUsed),
			CarryforwardConsumedWithoutBenefit: USDFromCents(cfConsumedWithoutBenefit),
			CarryforwardGenerated:              USDFromCents(cfGenerated),
			EndingCarryforward:                 USDFromCents(endingCF),
			SelectedLots:                       selectedLots,
		}
	}

	var avoidedEmbeddedIRA int64
	totalBenefit := totalCurrentTaxSavings + totalIRMAASavings + totalAvoidedCapGains + avoidedEmbeddedIRA
	netAfterTaxCost := totalGiving - totalBenefit
	effectiveRateBps, err := roundRatioBps(totalBenefit, totalGiving)
	if err != nil {
		return CharitableStrategyResult{}, err
	}

	return CharitableStrategyResult{
		Strategy:                           strategy,
		Eligible:                           true,
		TotalCharitableGiving:              USDFromCents(totalGiving),
		TotalCashGiven:                     USDFromCents(totalCashGiven),
		TotalAppreciatedFMVGiven:           USDFromCents(totalAppreciatedFMV),
		TotalQCDGiven:                      USDFromCents(0),
		CurrentTaxSavings:                  USDFromCents(totalCurrentTaxSavings),
		IRMAASavings:                       USDFromCents(totalIRMAASavings),
		AvoidedCapitalGainsTax:             USDFromCents(totalAvoidedCapGains),
		AvoidedEmbeddedIRATax:              USDFromCents(avoidedEmbeddedIRA),
		TotalTaxBenefit:                    USDFromCents(totalBenefit),
		NetAfterTaxCost:                    USDFromCents(netAfterTaxCost),
		EffectiveTaxSavingsRateBps:         effectiveRateBps,
		TotalFloorDisallowed:               USDFromCents(totalFloorDisallowed),
		TotalFloorPermanentlyLost:          USDFromCents(totalFloorPermanentlyLost),
		TotalSection68Reduction:            USDFromCents(totalSection68Reduction),
		CarryforwardConsumedWithoutBenefit: USDFromCents(totalCFConsumedWithoutBenefi),
		EndingCashCarryforward:             USDFromCents(sumCarryforwardPool(cashCF)),
		EndingLTCGLotCarryforward:          USDFromCents(sumCarryforwardPool(propCF)),
		Years:                              rows,
	}, nil
}

func computeAvoidedCapitalGainsTaxCents(
	rules specialist.TaxRulesYear,
	ordinaryGrossCents int64,
	baselineLTCGCents int64,
	baselineNIICents int64,
	magiCents int64,
	totalDeductionCents int64,
	strategyLTCGTaxCents int64,
	strategyNIITTaxCents int64,
	donatedGainCents int64,
) (int64, error) {
	ltcgWithSale, ok := addCheckedInt64(baselineLTCGCents, donatedGainCents)
	if !ok {
		return 0, errors.New("capital gain comparison exceeds supported USD range")
	}
	ordTaxableSale, ltcgTaxableSale, err := rules.DeductionSplitCents(ordinaryGrossCents, ltcgWithSale, totalDeductionCents)
	if err != nil {
		return 0, err
	}
	ltcgTaxSale, err := rules.LTCGTaxCents(ordTaxableSale, ltcgTaxableSale)
	if err != nil {
		return 0, err
	}
	magiWithSale, ok := addCheckedInt64(magiCents, donatedGainCents)
	if !ok {
		return 0, errors.New("MAGI comparison exceeds supported USD range")
	}
	niiWithSale, ok := addCheckedInt64(baselineNIICents, donatedGainCents)
	if !ok {
		return 0, errors.New("NII comparison exceeds supported USD range")
	}
	niitTaxSale, err := rules.NIITTaxCents(magiWithSale, niiWithSale)
	if err != nil {
		return 0, err
	}
	return (ltcgTaxSale - strategyLTCGTaxCents) + (niitTaxSale - strategyNIITTaxCents), nil
}

func cloneCharitableLots(lots []charitableLotCandidate) []charitableLotCandidate {
	if len(lots) == 0 {
		return nil
	}
	out := make([]charitableLotCandidate, len(lots))
	for i, l := range lots {
		copyLot := l
		if l.shares != nil {
			q := *l.shares
			copyLot.shares = &q
		}
		out[i] = copyLot
	}
	return out
}

func selectAppreciatedLots(
	pool []charitableLotCandidate,
	giftDate time.Time,
	targetCents int64,
) (selected []CharitableSelectedLot, totalFMV, totalBasis, totalGain int64, err error) {
	if targetCents <= 0 || len(pool) == 0 {
		return nil, 0, 0, 0, nil
	}
	eligibleIndices := make([]int, 0, len(pool))
	for idx := range pool {
		lot := &pool[idx]
		if lot.fmvCents <= 0 || lot.fmvCents <= lot.basisCents {
			continue
		}
		// IRC §1222(3): holding period must be strictly > 1 year.
		if lot.hasAcquired && !lot.acquiredDate.AddDate(1, 0, 0).Before(giftDate) {
			continue
		}
		eligibleIndices = append(eligibleIndices, idx)
	}
	if len(eligibleIndices) == 0 {
		return nil, 0, 0, 0, nil
	}

	// Deterministic highest-gain-ratio ordering using exact big.Int cross-multiplication.
	slices.SortFunc(eligibleIndices, func(aIdx, bIdx int) int {
		a := pool[aIdx]
		b := pool[bIdx]
		gainA := a.fmvCents - a.basisCents
		gainB := b.fmvCents - b.basisCents
		lhs := new(big.Int).Mul(big.NewInt(gainA), big.NewInt(b.fmvCents))
		rhs := new(big.Int).Mul(big.NewInt(gainB), big.NewInt(a.fmvCents))
		if c := rhs.Cmp(lhs); c != 0 { // higher gain ratio first
			return c
		}
		if c := cmp.Compare(gainB, gainA); c != 0 { // larger dollar gain first
			return c
		}
		if a.acquired != b.acquired {
			if a.acquired == "" {
				return 1
			}
			if b.acquired == "" {
				return -1
			}
			if c := cmp.Compare(a.acquired, b.acquired); c != 0 { // older acquisition date first
				return c
			}
		}
		if c := cmp.Compare(a.accountID, b.accountID); c != 0 {
			return c
		}
		return cmp.Compare(a.id, b.id)
	})

	remaining := targetCents
	for _, idx := range eligibleIndices {
		if remaining <= 0 {
			break
		}
		lot := &pool[idx]
		var (
			donatedFMV    int64
			donatedBasis  int64
			donatedShares *ShareQuantity
			partial       bool
		)
		if lot.fmvCents <= remaining {
			donatedFMV = lot.fmvCents
			donatedBasis = lot.basisCents
			if lot.shares != nil {
				q := *lot.shares
				donatedShares = &q
			}
			partial = lot.alreadyPartiallyUsed
			lot.fmvCents = 0
			lot.basisCents = 0
			lot.shares = nil
		} else {
			donatedFMV = remaining
			donatedBasis, err = scaleInt64RatioHalfAway(lot.basisCents, donatedFMV, lot.fmvCents)
			if err != nil {
				return nil, 0, 0, 0, err
			}
			if donatedBasis > lot.basisCents {
				donatedBasis = lot.basisCents
			}
			if donatedBasis > donatedFMV {
				donatedBasis = donatedFMV
			}
			if lot.shares != nil {
				sliced, remShares, sliceErr := sliceShareQuantityProportional(*lot.shares, donatedFMV, lot.fmvCents)
				if sliceErr != nil {
					return nil, 0, 0, 0, sliceErr
				}
				donatedShares = &sliced
				lot.shares = &remShares
			}
			lot.fmvCents -= donatedFMV
			lot.basisCents -= donatedBasis
			lot.alreadyPartiallyUsed = true
			partial = true
		}
		donatedGain := donatedFMV - donatedBasis
		gainRatioBps, err := roundRatioBps(donatedGain, donatedFMV)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		selected = append(selected, CharitableSelectedLot{
			AccountID:      lot.accountID,
			LotID:          lot.id,
			Symbol:         lot.symbol,
			Acquired:       lot.acquired,
			Shares:         donatedShares,
			Partial:        partial,
			CostBasis:      USDFromCents(donatedBasis),
			MarketValue:    USDFromCents(donatedFMV),
			UnrealizedGain: USDFromCents(donatedGain),
			GainRatioBps:   gainRatioBps,
		})
		totalFMV += donatedFMV
		totalBasis += donatedBasis
		totalGain += donatedGain
		remaining -= donatedFMV
	}
	return selected, totalFMV, totalBasis, totalGain, nil
}

func sliceShareQuantityProportional(held ShareQuantity, donatedFMV, lotFMV int64) (donated, remaining ShareQuantity, err error) {
	num := new(big.Int).Mul(held.units(), big.NewInt(donatedFMV))
	den := big.NewInt(lotFMV)
	donatedUnits, err := roundDivBigHalfAway(num, den)
	if err != nil {
		return ShareQuantity{}, ShareQuantity{}, err
	}
	heldUnits := held.units()
	if donatedUnits.Cmp(heldUnits) > 0 {
		donatedUnits.Set(heldUnits)
	}
	donated, err = shareQuantityFromUnits(donatedUnits)
	if err != nil {
		return ShareQuantity{}, ShareQuantity{}, err
	}
	return donated, held.remaining(donated), nil
}

func shareQuantityFromUnits(units *big.Int) (ShareQuantity, error) {
	if units.Sign() < 0 {
		return ShareQuantity{}, errors.New("negative share quantity")
	}
	whole, micros := new(big.Int).QuoRem(units, big.NewInt(sharesPerUnit), new(big.Int))
	if !whole.IsInt64() {
		return ShareQuantity{}, errors.New("share quantity exceeds supported range")
	}
	return ShareQuantity{whole: whole.Int64(), micros: int32(micros.Int64())}, nil
}

func consumeCarryforwardFIFO(pool []charitableCarryforwardVintage, amount int64) []charitableCarryforwardVintage {
	if amount <= 0 || len(pool) == 0 {
		return pool
	}
	rem := amount
	out := pool[:0]
	for _, v := range pool {
		if rem > 0 {
			used := min(v.remaining, rem)
			v.remaining -= used
			rem -= used
		}
		if v.remaining > 0 {
			out = append(out, v)
		}
	}
	return out
}

func pruneExpiredCarryforwards(pool []charitableCarryforwardVintage, calendarYear, maxYears int, endOfYear bool) []charitableCarryforwardVintage {
	if len(pool) == 0 {
		return pool
	}
	checkYear := calendarYear
	if endOfYear {
		checkYear = calendarYear + 1
	}
	out := pool[:0]
	for _, v := range pool {
		if v.remaining > 0 && checkYear-v.originYear <= maxYears {
			out = append(out, v)
		}
	}
	return out
}

func sumCarryforwardPool(pool []charitableCarryforwardVintage) int64 {
	var total int64
	for _, v := range pool {
		total += v.remaining
	}
	return total
}

func rankCharitableStrategies(strategies []CharitableStrategyResult) []CharitableStrategyResult {
	slices.SortFunc(strategies, func(a, b CharitableStrategyResult) int {
		if a.Eligible != b.Eligible {
			if a.Eligible {
				return -1
			}
			return 1
		}
		if a.Eligible {
			if c := cmp.Compare(b.TotalTaxBenefit.Cents(), a.TotalTaxBenefit.Cents()); c != 0 {
				return c
			}
			aCashBenefit := a.CurrentTaxSavings.Cents() + a.IRMAASavings.Cents()
			bCashBenefit := b.CurrentTaxSavings.Cents() + b.IRMAASavings.Cents()
			if c := cmp.Compare(bCashBenefit, aCashBenefit); c != 0 {
				return c
			}
		}
		return cmp.Compare(charitableCanonicalStrategyOrder[a.Strategy], charitableCanonicalStrategyOrder[b.Strategy])
	})
	rank := 1
	for i := range strategies {
		if strategies[i].Eligible {
			r := rank
			strategies[i].Rank = &r
			rank++
		} else {
			strategies[i].Rank = nil
		}
	}
	return strategies
}

func scaleInt64RatioHalfAway(value, num, den int64) (int64, error) {
	if den <= 0 {
		return 0, fmt.Errorf("invalid denominator %d", den)
	}
	product := new(big.Int).Mul(big.NewInt(value), big.NewInt(num))
	rounded, err := roundDivBigHalfAway(product, big.NewInt(den))
	if err != nil {
		return 0, err
	}
	if !rounded.IsInt64() {
		return 0, errors.New("scaled amount exceeds int64 range")
	}
	return rounded.Int64(), nil
}

func roundRatioBps(num, den int64) (int, error) {
	if den <= 0 {
		return 0, fmt.Errorf("invalid ratio denominator %d", den)
	}
	scaled := new(big.Int).Mul(big.NewInt(num), big.NewInt(10000))
	rounded, err := roundDivBigHalfAway(scaled, big.NewInt(den))
	if err != nil {
		return 0, err
	}
	if !rounded.IsInt64() || rounded.Int64() > math.MaxInt || rounded.Int64() < math.MinInt {
		return 0, errors.New("basis-point ratio exceeds int range")
	}
	return int(rounded.Int64()), nil
}

func roundDivBigHalfAway(num, den *big.Int) (*big.Int, error) {
	if den == nil || den.Sign() <= 0 {
		return nil, errors.New("divisor must be positive")
	}
	if num.Sign() == 0 {
		return new(big.Int), nil
	}
	neg := num.Sign() < 0
	absNum := new(big.Int).Abs(num)
	q, r := new(big.Int).QuoRem(absNum, den, new(big.Int))
	if new(big.Int).Lsh(r, 1).Cmp(den) >= 0 {
		q.Add(q, big.NewInt(1))
	}
	if neg {
		q.Neg(q)
	}
	return q, nil
}
