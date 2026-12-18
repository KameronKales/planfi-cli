package planning

import (
	"bytes"
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/budget"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/quotes"
)

const (
	// Risk diagnostic status values shared across AssessHouseholdRisk sub-diagnostics.
	RiskStatusReady             = "ready"
	RiskStatusIncomplete        = "incomplete"
	RiskStatusInsufficientInput = "insufficient_input"
	RiskStatusNotApplicable     = "not_applicable"

	// Risk diagnostic domain names used for canonical sorting and filtering.
	RiskDomainPolicy        = "policy"
	RiskDomainUmbrella      = "umbrella"
	RiskDomainLife          = "life"
	RiskDomainConcentration = "concentration"
	RiskDomainRunway        = "runway"

	// Risk diagnostic severity levels.
	RiskSeverityInfo    = "info"
	RiskSeverityWarning = "warning"
	RiskSeverityAction  = "action"

	// Default and valid bounds for AssessHouseholdRiskRequest parameters.
	DefaultUmbrellaMinCoverageCents int64 = 100_000_000 // $1,000,000.00
	DefaultUmbrellaStepCents        int64 = 100_000_000 // $1,000,000.00
	DefaultUmbrellaCoverageRatioBps       = 10000       // 1.00x net worth
	MinUmbrellaCoverageRatioBps           = 0
	MaxUmbrellaCoverageRatioBps           = HouseholdMandateMaxRatioBps // 10.00x net worth

	DefaultIncomeReplacementMultiple = 10
	MinIncomeReplacementMultiple     = 1
	MaxIncomeReplacementMultiple     = 30

	DefaultTermExpiryWarningMonths = 24
	MinTermExpiryWarningMonths     = 1
	MaxTermExpiryWarningMonths     = 120

	DefaultSingleStockThresholdBps    = 1000 // 10.00%
	DefaultEmployerEquityThresholdBps = 1500 // 15.00%
	MinConcentrationThresholdBps      = 1
	MaxConcentrationThresholdBps      = 10000

	DefaultDiscretionaryCutBps       = 10000 // 100.00% when DiscretionaryCategories set
	MinDiscretionaryCutBps           = 0
	MaxDiscretionaryCutBps           = 10000
	DefaultDiscretionaryReductionBps = 2000 // 20.00% fallback uniform cut
	MinDiscretionaryReductionBps     = 0
	MaxDiscretionaryReductionBps     = 9999

	DefaultTargetRunwayMonths = 6
	MinTargetRunwayMonths     = 1
	MaxTargetRunwayMonths     = 36
)

// AssessHouseholdRiskRequest configures a single-snapshot read-only household
// risk assessment as of AsOf across umbrella liability, term-life expiry and
// portability, portfolio/employer concentration, and job-loss emergency runway.
type AssessHouseholdRiskRequest struct {
	AsOf                        string               `json:"asOf"`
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

// UnmarshalJSON strictly decodes an AssessHouseholdRiskRequest JSON object,
// rejecting unknown fields, duplicate keys (including within maps), missing
// required fields, and null values/elements with RFC 6901 JSON Pointer errors.
func (r *AssessHouseholdRiskRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                        string          `json:"asOf"`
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

	decoded := AssessHouseholdRiskRequest{
		AsOf:                        wire.AsOf,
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
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all AssessHouseholdRiskRequest invariants without mutating r.
func (r AssessHouseholdRiskRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with normalized symbols,
// deduplicated canonical slices, and cloned maps/pointers.
func (r AssessHouseholdRiskRequest) Canonical() (AssessHouseholdRiskRequest, error) {
	if err := validateInsurancePolicyCivilDate("asOf", r.AsOf); err != nil {
		return AssessHouseholdRiskRequest{}, contractjson.At("asOf", err)
	}

	realEstateValues, err := validateRiskSlugUSDMap("realEstateMarketValues", r.RealEstateMarketValues)
	if err != nil {
		return AssessHouseholdRiskRequest{}, err
	}

	if r.NetWorthOverrideUSD != nil && r.NetWorthOverrideUSD.Cents() < 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("netWorthOverrideUsd", errors.New("netWorthOverrideUsd must be greater than or equal to $0.00"))
	}
	if r.UmbrellaMinCoverageUSD != nil && r.UmbrellaMinCoverageUSD.Cents() < 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("umbrellaMinCoverageUsd", errors.New("umbrellaMinCoverageUsd must be greater than or equal to $0.00"))
	}
	if r.UmbrellaStepUSD != nil && r.UmbrellaStepUSD.Cents() <= 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("umbrellaStepUsd", errors.New("umbrellaStepUsd must be strictly greater than $0.00"))
	}
	if err := validateOptionalIntRange("minUmbrellaCoverageRatioBps", r.MinUmbrellaCoverageRatioBps, MinUmbrellaCoverageRatioBps, MaxUmbrellaCoverageRatioBps); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}

	if r.AnnualHouseholdIncomeUSD != nil && r.AnnualHouseholdIncomeUSD.Cents() < 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("annualHouseholdIncomeUsd", errors.New("annualHouseholdIncomeUsd must be greater than or equal to $0.00"))
	}
	insuredIncomes, err := validateRiskSlugUSDMap("insuredAnnualIncomes", r.InsuredAnnualIncomes)
	if err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	if r.AnnualHouseholdIncomeUSD != nil && len(r.InsuredAnnualIncomes) > 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("insuredAnnualIncomes", errors.New("supply either annualHouseholdIncomeUsd or insuredAnnualIncomes, not both"))
	}

	if err := validateOptionalIntRange("incomeReplacementMultiple", r.IncomeReplacementMultiple, MinIncomeReplacementMultiple, MaxIncomeReplacementMultiple); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	if r.TargetLifeCoverageUSD != nil && r.TargetLifeCoverageUSD.Cents() < 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("targetLifeCoverageUsd", errors.New("targetLifeCoverageUsd must be greater than or equal to $0.00"))
	}
	if err := validateOptionalIntRange("termExpiryWarningMonths", r.TermExpiryWarningMonths, MinTermExpiryWarningMonths, MaxTermExpiryWarningMonths); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}

	symbolPrices, err := validateRiskSymbolPrices(r.SymbolPrices)
	if err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	employerSymbols, err := validateRiskSymbolList("employerSymbols", r.EmployerSymbols)
	if err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	excludeDiversifiedSymbols, err := validateRiskSymbolList("excludeDiversifiedSymbols", r.ExcludeDiversifiedSymbols)
	if err != nil {
		return AssessHouseholdRiskRequest{}, err
	}

	if err := validateOptionalIntRange("singleStockThresholdBps", r.SingleStockThresholdBps, MinConcentrationThresholdBps, MaxConcentrationThresholdBps); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	if err := validateOptionalIntRange("employerEquityThresholdBps", r.EmployerEquityThresholdBps, MinConcentrationThresholdBps, MaxConcentrationThresholdBps); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}

	if r.LiquidCashOverrideUSD != nil && r.LiquidCashOverrideUSD.Cents() < 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("liquidCashOverrideUsd", errors.New("liquidCashOverrideUsd must be greater than or equal to $0.00"))
	}
	if r.BaselineMonthlySpendUSD != nil && r.BaselineMonthlySpendUSD.Cents() <= 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("baselineMonthlySpendUsd", errors.New("baselineMonthlySpendUsd must be strictly greater than $0.00"))
	}
	if r.ReducedMonthlySpendUSD != nil && r.ReducedMonthlySpendUSD.Cents() <= 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("reducedMonthlySpendUsd", errors.New("reducedMonthlySpendUsd must be strictly greater than $0.00"))
	}
	if r.BaselineMonthlySpendUSD != nil && r.ReducedMonthlySpendUSD != nil &&
		r.ReducedMonthlySpendUSD.Cents() > r.BaselineMonthlySpendUSD.Cents() {
		return AssessHouseholdRiskRequest{}, contractjson.At("reducedMonthlySpendUsd", errors.New("reducedMonthlySpendUsd cannot exceed baselineMonthlySpendUsd"))
	}

	discretionaryCategories, err := validateRiskDiscretionaryCategories(r.DiscretionaryCategories)
	if err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	if r.ReducedMonthlySpendUSD != nil && len(r.DiscretionaryCategories) > 0 {
		return AssessHouseholdRiskRequest{}, contractjson.At("discretionaryCategories", errors.New("supply either reducedMonthlySpendUsd or discretionaryCategories, not both"))
	}

	if err := validateOptionalIntRange("discretionaryCutBps", r.DiscretionaryCutBps, MinDiscretionaryCutBps, MaxDiscretionaryCutBps); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	if err := validateOptionalIntRange("discretionaryReductionBps", r.DiscretionaryReductionBps, MinDiscretionaryReductionBps, MaxDiscretionaryReductionBps); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}
	if err := validateOptionalIntRange("targetRunwayMonths", r.TargetRunwayMonths, MinTargetRunwayMonths, MaxTargetRunwayMonths); err != nil {
		return AssessHouseholdRiskRequest{}, err
	}

	return AssessHouseholdRiskRequest{
		AsOf:                        r.AsOf,
		RealEstateMarketValues:      realEstateValues,
		NetWorthOverrideUSD:         cloneUSDPtr(r.NetWorthOverrideUSD),
		UmbrellaMinCoverageUSD:      cloneUSDPtr(r.UmbrellaMinCoverageUSD),
		UmbrellaStepUSD:             cloneUSDPtr(r.UmbrellaStepUSD),
		MinUmbrellaCoverageRatioBps: cloneIntPtr(r.MinUmbrellaCoverageRatioBps),
		AnnualHouseholdIncomeUSD:    cloneUSDPtr(r.AnnualHouseholdIncomeUSD),
		InsuredAnnualIncomes:        insuredIncomes,
		IncomeReplacementMultiple:   cloneIntPtr(r.IncomeReplacementMultiple),
		TargetLifeCoverageUSD:       cloneUSDPtr(r.TargetLifeCoverageUSD),
		TermExpiryWarningMonths:     cloneIntPtr(r.TermExpiryWarningMonths),
		SymbolPrices:                symbolPrices,
		EmployerSymbols:             employerSymbols,
		ExcludeDiversifiedSymbols:   excludeDiversifiedSymbols,
		SingleStockThresholdBps:     cloneIntPtr(r.SingleStockThresholdBps),
		EmployerEquityThresholdBps:  cloneIntPtr(r.EmployerEquityThresholdBps),
		LiquidCashOverrideUSD:       cloneUSDPtr(r.LiquidCashOverrideUSD),
		BaselineMonthlySpendUSD:     cloneUSDPtr(r.BaselineMonthlySpendUSD),
		ReducedMonthlySpendUSD:      cloneUSDPtr(r.ReducedMonthlySpendUSD),
		DiscretionaryCategories:     discretionaryCategories,
		DiscretionaryCutBps:         cloneIntPtr(r.DiscretionaryCutBps),
		DiscretionaryReductionBps:   cloneIntPtr(r.DiscretionaryReductionBps),
		TargetRunwayMonths:          cloneIntPtr(r.TargetRunwayMonths),
	}, nil
}

func (r AssessHouseholdRiskRequest) effectiveUmbrellaMinCoverageUSD() USD {
	if r.UmbrellaMinCoverageUSD != nil {
		return *r.UmbrellaMinCoverageUSD
	}
	return USDFromCents(DefaultUmbrellaMinCoverageCents)
}

func (r AssessHouseholdRiskRequest) effectiveUmbrellaStepUSD() USD {
	if r.UmbrellaStepUSD != nil {
		return *r.UmbrellaStepUSD
	}
	return USDFromCents(DefaultUmbrellaStepCents)
}

func (r AssessHouseholdRiskRequest) effectiveMinUmbrellaCoverageRatioBps() int {
	if r.MinUmbrellaCoverageRatioBps != nil {
		return *r.MinUmbrellaCoverageRatioBps
	}
	return DefaultUmbrellaCoverageRatioBps
}

func (r AssessHouseholdRiskRequest) effectiveIncomeReplacementMultiple() int {
	if r.IncomeReplacementMultiple != nil {
		return *r.IncomeReplacementMultiple
	}
	return DefaultIncomeReplacementMultiple
}

func (r AssessHouseholdRiskRequest) effectiveTermExpiryWarningMonths() int {
	if r.TermExpiryWarningMonths != nil {
		return *r.TermExpiryWarningMonths
	}
	return DefaultTermExpiryWarningMonths
}

func (r AssessHouseholdRiskRequest) effectiveSingleStockThresholdBps() int {
	if r.SingleStockThresholdBps != nil {
		return *r.SingleStockThresholdBps
	}
	return DefaultSingleStockThresholdBps
}

func (r AssessHouseholdRiskRequest) effectiveEmployerEquityThresholdBps() int {
	if r.EmployerEquityThresholdBps != nil {
		return *r.EmployerEquityThresholdBps
	}
	return DefaultEmployerEquityThresholdBps
}

func (r AssessHouseholdRiskRequest) effectiveDiscretionaryCutBps() int {
	if r.DiscretionaryCutBps != nil {
		return *r.DiscretionaryCutBps
	}
	return DefaultDiscretionaryCutBps
}

func (r AssessHouseholdRiskRequest) effectiveDiscretionaryReductionBps() int {
	if r.DiscretionaryReductionBps != nil {
		return *r.DiscretionaryReductionBps
	}
	return DefaultDiscretionaryReductionBps
}

func (r AssessHouseholdRiskRequest) effectiveTargetRunwayMonths() int {
	if r.TargetRunwayMonths != nil {
		return *r.TargetRunwayMonths
	}
	return DefaultTargetRunwayMonths
}

// AssessHouseholdRiskResult is the v1 deterministic single-snapshot output of
// (*Household).AssessHouseholdRisk. Complete is true iff none of the four
// sub-diagnostics has status "incomplete" or "insufficient_input".
type AssessHouseholdRiskResult struct {
	AsOf           string                     `json:"asOf"`
	Complete       bool                       `json:"complete"`
	PolicySummary  RiskPolicyInventorySummary `json:"policySummary"`
	Umbrella       UmbrellaRiskDiagnostic     `json:"umbrella"`
	LifeAndExpiry  LifeCoverageDiagnostic     `json:"lifeAndExpiry"`
	Concentration  ConcentrationDiagnostic    `json:"concentration"`
	JobLossRunway  JobLossRunwayDiagnostic    `json:"jobLossRunway"`
	Diagnostics    []RiskDiagnostic           `json:"diagnostics"`
	MandateApplied *MandateHydrationInfo      `json:"mandateApplied,omitempty"`
}

func (r *AssessHouseholdRiskResult) UnmarshalJSON(raw []byte) error {
	type wire AssessHouseholdRiskResult
	return contractjson.Object(raw, (*wire)(r))
}

// RiskPolicyInventorySummary summarizes active in-force and expired insurance
// policies as of the assessment date, separating portable from employer-sponsored
// coverage and Budget-linked from unlinked annual premiums.
type RiskPolicyInventorySummary struct {
	ActivePolicyCount                int `json:"activePolicyCount"`
	PortablePolicyCount              int `json:"portablePolicyCount"`
	EmployerSponsoredPolicyCount     int `json:"employerSponsoredPolicyCount"`
	ExpiredPolicyCount               int `json:"expiredPolicyCount"`
	TotalAnnualPremiumUSD            USD `json:"totalAnnualPremiumUsd"`
	LinkedAnnualPremiumUSD           USD `json:"linkedAnnualPremiumUsd"`
	UnlinkedPortableAnnualPremiumUSD USD `json:"unlinkedPortableAnnualPremiumUsd"`
}

func (s *RiskPolicyInventorySummary) UnmarshalJSON(raw []byte) error {
	type wire RiskPolicyInventorySummary
	return contractjson.Object(raw, (*wire)(s))
}

// UmbrellaRiskDiagnostic evaluates excess liability umbrella coverage against
// observed household net worth as of AsOf.
type UmbrellaRiskDiagnostic struct {
	Status                               string           `json:"status"`
	NetWorthUSD                          Balance          `json:"netWorthUsd"`
	KnownNetWorthUSD                     USD              `json:"knownNetWorthUsd"`
	UmbrellaCoverageUSD                  USD              `json:"umbrellaCoverageUsd"`
	PortableUmbrellaCoverageUSD          USD              `json:"portableUmbrellaCoverageUsd"`
	EmployerSponsoredUmbrellaCoverageUSD USD              `json:"employerSponsoredUmbrellaCoverageUsd"`
	RecommendedCoverageUSD               Balance          `json:"recommendedCoverageUsd"`
	RawNetWorthGapUSD                    Balance          `json:"rawNetWorthGapUsd"`
	RecommendedGapUSD                    Balance          `json:"recommendedGapUsd"`
	CoverageRatioBps                     *int             `json:"coverageRatioBps,omitempty"`
	UnvaluedPropertyIDs                  []string         `json:"unvaluedPropertyIds,omitempty"`
	Diagnostics                          []RiskDiagnostic `json:"diagnostics"`
}

func (u *UmbrellaRiskDiagnostic) UnmarshalJSON(raw []byte) error {
	type wire UmbrellaRiskDiagnostic
	return contractjson.Object(raw, (*wire)(u))
}

// LifePolicyExpiryDetail reports expiry classification for one term-life policy
// relative to the civil month-end clamped warning cutoff date.
type LifePolicyExpiryDetail struct {
	PolicyID          string `json:"policyId"`
	Carrier           string `json:"carrier"`
	InsuredEntityID   string `json:"insuredEntityId"`
	EmployerSponsored bool   `json:"employerSponsored"`
	CoverageAmountUSD USD    `json:"coverageAmountUsd"`
	TermEndDate       string `json:"termEndDate"`
	Status            string `json:"status"`
	DaysRemaining     int    `json:"daysRemaining"`
}

func (d *LifePolicyExpiryDetail) UnmarshalJSON(raw []byte) error {
	type wire LifePolicyExpiryDetail
	return contractjson.Object(raw, (*wire)(d))
}

// InsuredLifeCoverageDetail reports per-insured income-replacement targets,
// portable vs. employer-sponsored life coverage gaps, and disability totals
// when InsuredAnnualIncomes is supplied.
type InsuredLifeCoverageDetail struct {
	InsuredEntityID                             string `json:"insuredEntityId"`
	AnnualIncomeUSD                             USD    `json:"annualIncomeUsd"`
	TargetLifeCoverageUSD                       USD    `json:"targetLifeCoverageUsd"`
	PortableLifeCoverageUSD                     USD    `json:"portableLifeCoverageUsd"`
	EmployerSponsoredLifeCoverageUSD            USD    `json:"employerSponsoredLifeCoverageUsd"`
	TotalLifeCoverageUSD                        USD    `json:"totalLifeCoverageUsd"`
	TotalLifeCoverageGapUSD                     USD    `json:"totalLifeCoverageGapUsd"`
	PortableLifeCoverageGapUSD                  USD    `json:"portableLifeCoverageGapUsd"`
	PortableDisabilityAnnualBenefitUSD          USD    `json:"portableDisabilityAnnualBenefitUsd"`
	EmployerSponsoredDisabilityAnnualBenefitUSD USD    `json:"employerSponsoredDisabilityAnnualBenefitUsd"`
	TotalDisabilityAnnualBenefitUSD             USD    `json:"totalDisabilityAnnualBenefitUsd"`
}

func (d *InsuredLifeCoverageDetail) UnmarshalJSON(raw []byte) error {
	type wire InsuredLifeCoverageDetail
	return contractjson.Object(raw, (*wire)(d))
}

// LifeCoverageDiagnostic evaluates term-life expiry windows, household and
// per-insured income-replacement coverage gaps, and portable vs.
// employer-sponsored life and disability exposure.
type LifeCoverageDiagnostic struct {
	Status                                      string                      `json:"status"`
	IncomeSource                                string                      `json:"incomeSource"`
	AnnualIncomeUSD                             Balance                     `json:"annualIncomeUsd"`
	IncomeReplacementMultiple                   int                         `json:"incomeReplacementMultiple"`
	TermExpiryWarningMonths                     int                         `json:"termExpiryWarningMonths"`
	ExpiryCutoffDate                            string                      `json:"expiryCutoffDate"`
	PortableLifeCoverageUSD                     USD                         `json:"portableLifeCoverageUsd"`
	EmployerSponsoredLifeCoverageUSD            USD                         `json:"employerSponsoredLifeCoverageUsd"`
	TotalLifeCoverageUSD                        USD                         `json:"totalLifeCoverageUsd"`
	TargetLifeCoverageUSD                       Balance                     `json:"targetLifeCoverageUsd"`
	TotalLifeCoverageGapUSD                     Balance                     `json:"totalLifeCoverageGapUsd"`
	PortableLifeCoverageGapUSD                  Balance                     `json:"portableLifeCoverageGapUsd"`
	PortableDisabilityAnnualBenefitUSD          USD                         `json:"portableDisabilityAnnualBenefitUsd"`
	EmployerSponsoredDisabilityAnnualBenefitUSD USD                         `json:"employerSponsoredDisabilityAnnualBenefitUsd"`
	TotalDisabilityAnnualBenefitUSD             USD                         `json:"totalDisabilityAnnualBenefitUsd"`
	TermPolicies                                []LifePolicyExpiryDetail    `json:"termPolicies"`
	ByInsured                                   []InsuredLifeCoverageDetail `json:"byInsured,omitempty"`
	Diagnostics                                 []RiskDiagnostic            `json:"diagnostics"`
}

func (l *LifeCoverageDiagnostic) UnmarshalJSON(raw []byte) error {
	type wire LifeCoverageDiagnostic
	return contractjson.Object(raw, (*wire)(l))
}

// ConcentrationPosition summarizes combined brokerage and unsettled employer
// equity-grant exposure for one normalized ticker symbol.
type ConcentrationPosition struct {
	Symbol                       string `json:"symbol"`
	BrokerageValueUSD            USD    `json:"brokerageValueUsd"`
	GrantValueUSD                USD    `json:"grantValueUsd"`
	CombinedValueUSD             USD    `json:"combinedValueUsd"`
	ConcentrationBps             *int   `json:"concentrationBps,omitempty"`
	IsEmployerEquity             bool   `json:"isEmployerEquity"`
	IsDiversified                bool   `json:"isDiversified"`
	BreachesSingleStockThreshold bool   `json:"breachesSingleStockThreshold"`
}

func (p *ConcentrationPosition) UnmarshalJSON(raw []byte) error {
	type wire ConcentrationPosition
	return contractjson.Object(raw, (*wire)(p))
}

// ConcentrationDiagnostic evaluates exact-bps single-stock and employer-equity
// portfolio concentration across brokerage holdings and unsettled equity grants
// without double-counting settled shares.
type ConcentrationDiagnostic struct {
	Status                          string                  `json:"status"`
	SingleStockThresholdBps         int                     `json:"singleStockThresholdBps"`
	EmployerEquityThresholdBps      int                     `json:"employerEquityThresholdBps"`
	TotalBrokerageAssetsUSD         Balance                 `json:"totalBrokerageAssetsUsd"`
	KnownBrokerageAssetsUSD         USD                     `json:"knownBrokerageAssetsUsd"`
	TotalEmployerGrantExposureUSD   Balance                 `json:"totalEmployerGrantExposureUsd"`
	TotalPortfolioDenominatorUSD    Balance                 `json:"totalPortfolioDenominatorUsd"`
	TotalEmployerEquityUSD          Balance                 `json:"totalEmployerEquityUsd"`
	EmployerEquityConcentrationBps  *int                    `json:"employerEquityConcentrationBps,omitempty"`
	BreachesEmployerEquityThreshold bool                    `json:"breachesEmployerEquityThreshold"`
	SettledGrantSharesExcluded      ShareQuantity           `json:"settledGrantSharesExcluded"`
	UnitemizedAccountIDs            []string                `json:"unitemizedAccountIds,omitempty"`
	MissingBalanceAccountIDs        []string                `json:"missingBalanceAccountIds,omitempty"`
	MissingQuoteSymbols             []string                `json:"missingQuoteSymbols,omitempty"`
	Positions                       []ConcentrationPosition `json:"positions"`
	Diagnostics                     []RiskDiagnostic        `json:"diagnostics"`
}

func (c *ConcentrationDiagnostic) UnmarshalJSON(raw []byte) error {
	type wire ConcentrationDiagnostic
	return contractjson.Object(raw, (*wire)(c))
}

// LapsedEmployerPolicy identifies one active employer-sponsored insurance policy
// that terminates on job loss or job change.
type LapsedEmployerPolicy struct {
	PolicyID          string              `json:"policyId"`
	Kind              InsurancePolicyKind `json:"kind"`
	Carrier           string              `json:"carrier"`
	InsuredEntityID   string              `json:"insuredEntityId"`
	CoverageAmountUSD USD                 `json:"coverageAmountUsd"`
}

func (p *LapsedEmployerPolicy) UnmarshalJSON(raw []byte) error {
	type wire LapsedEmployerPolicy
	return contractjson.Object(raw, (*wire)(p))
}

// JobLossRunwayDiagnostic evaluates liquid-cash emergency runway in exact cents
// under baseline and reduced-discretionary spending, plus active employer-sponsored
// policies that lapse upon job loss.
type JobLossRunwayDiagnostic struct {
	Status                                   string                 `json:"status"`
	TargetRunwayMonths                       int                    `json:"targetRunwayMonths"`
	LiquidCashUSD                            Balance                `json:"liquidCashUsd"`
	BaselineMonthlySpendUSD                  Balance                `json:"baselineMonthlySpendUsd"`
	ReducedMonthlySpendUSD                   Balance                `json:"reducedMonthlySpendUsd"`
	ReductionBasis                           string                 `json:"reductionBasis,omitempty"`
	BaselineFullMonths                       *int                   `json:"baselineFullMonths,omitempty"`
	BaselineRunwayMonthsHundredths           *int                   `json:"baselineRunwayMonthsHundredths,omitempty"`
	TargetBaselineFundUSD                    Balance                `json:"targetBaselineFundUsd"`
	BaselineShortfallUSD                     Balance                `json:"baselineShortfallUsd"`
	MeetsBaselineTarget                      *bool                  `json:"meetsBaselineTarget,omitempty"`
	ReducedFullMonths                        *int                   `json:"reducedFullMonths,omitempty"`
	ReducedRunwayMonthsHundredths            *int                   `json:"reducedRunwayMonthsHundredths,omitempty"`
	TargetReducedFundUSD                     Balance                `json:"targetReducedFundUsd"`
	ReducedShortfallUSD                      Balance                `json:"reducedShortfallUsd"`
	MeetsReducedTarget                       *bool                  `json:"meetsReducedTarget,omitempty"`
	LapsedEmployerSponsoredPolicies          []LapsedEmployerPolicy `json:"lapsedEmployerSponsoredPolicies"`
	LapsedEmployerLifeCoverageUSD            USD                    `json:"lapsedEmployerLifeCoverageUsd"`
	LapsedEmployerDisabilityAnnualBenefitUSD USD                    `json:"lapsedEmployerDisabilityAnnualBenefitUsd"`
	Diagnostics                              []RiskDiagnostic       `json:"diagnostics"`
}

func (j *JobLossRunwayDiagnostic) UnmarshalJSON(raw []byte) error {
	type wire JobLossRunwayDiagnostic
	return contractjson.Object(raw, (*wire)(j))
}

// RiskDiagnostic records one deterministic breach, completeness gap, or
// informational notice emitted by AssessHouseholdRisk. Top-level diagnostics
// are sorted canonically by (domain, code, subjectRef).
type RiskDiagnostic struct {
	Domain     string `json:"domain"`
	Severity   string `json:"severity"`
	Code       string `json:"code"`
	SubjectRef string `json:"subjectRef,omitempty"`
	Message    string `json:"message"`
}

func (d *RiskDiagnostic) UnmarshalJSON(raw []byte) error {
	type wire RiskDiagnostic
	return contractjson.Object(raw, (*wire)(d))
}

func sortRiskDiagnostics(diags []RiskDiagnostic) {
	slices.SortFunc(diags, func(a, b RiskDiagnostic) int {
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Code, b.Code); c != 0 {
			return c
		}
		if c := cmp.Compare(a.SubjectRef, b.SubjectRef); c != 0 {
			return c
		}
		return cmp.Compare(a.Message, b.Message)
	})
}

func computeRiskBps(partCents, totalCents int64) (int, error) {
	if totalCents <= 0 {
		return 0, contractjson.Invalid(errors.New("denominator must be positive"))
	}
	num := new(big.Int).Mul(big.NewInt(partCents), big.NewInt(10000))
	bps64, err := roundHalfAwayFromZero(num, big.NewInt(totalCents))
	if err != nil {
		return 0, err
	}
	return int(bps64), nil
}

func validateOptionalIntRange(field string, value *int, minVal, maxVal int) error {
	if value == nil {
		return nil
	}
	if *value < minVal || *value > maxVal {
		return contractjson.At(field, fmt.Errorf("%s must be between %d and %d", field, minVal, maxVal))
	}
	return nil
}

func validateRiskSlugUSDMap(field string, input map[string]USD) (map[string]USD, error) {
	if len(input) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make(map[string]USD, len(input))
	for _, k := range keys {
		if !equitySlugRe.MatchString(k) {
			return nil, contractjson.At(field, contractjson.At(k, errors.New("key must match ^[a-z0-9][a-z0-9._-]{0,63}$")))
		}
		v := input[k]
		if v.Cents() < 0 {
			return nil, contractjson.At(field, contractjson.At(k, errors.New("amount must be greater than or equal to $0.00")))
		}
		out[k] = v
	}
	return out, nil
}

func validateRiskSymbolPrices(input map[string]UnitPrice) (map[string]UnitPrice, error) {
	if len(input) == 0 {
		return nil, nil
	}
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	out := make(map[string]UnitPrice, len(input))
	for _, rawKey := range keys {
		sym, err := quotes.NormalizeSymbol(rawKey)
		if err != nil {
			return nil, contractjson.At("symbolPrices", contractjson.At(rawKey, err))
		}
		if _, dup := out[sym]; dup {
			return nil, contractjson.At("symbolPrices", contractjson.At(rawKey, fmt.Errorf("duplicate symbol %q after normalization", sym)))
		}
		price := input[rawKey]
		r, err := unitPriceRat(price)
		if err != nil || r.Sign() <= 0 {
			return nil, contractjson.At("symbolPrices", contractjson.At(rawKey, errors.New("price must be strictly greater than $0.00")))
		}
		out[sym] = price
	}
	return out, nil
}

func validateRiskSymbolList(field string, items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for i, raw := range items {
		sym, err := quotes.NormalizeSymbol(raw)
		if err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[sym]; dup {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate symbol %q", sym)))
		}
		seen[sym] = struct{}{}
		out = append(out, sym)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func validateRiskDiscretionaryCategories(items []string) ([]string, error) {
	if len(items) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))
	for i, cat := range items {
		if !budget.ValidEnvelopeID(cat) {
			return nil, contractjson.At("discretionaryCategories", contractjson.At(strconv.Itoa(i), errors.New("category must be a valid budget envelope ID")))
		}
		if _, dup := seen[cat]; dup {
			return nil, contractjson.At("discretionaryCategories", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate category %q", cat)))
		}
		seen[cat] = struct{}{}
		out = append(out, cat)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func cloneUSDPtr(p *USD) *USD {
	if p == nil {
		return nil
	}
	cp := *p
	return &cp
}

func decodeStrictMap[V any](raw json.RawMessage) (map[string]V, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil || tok != json.Delim('{') {
		return nil, contractjson.Invalid(errors.New("expected a JSON object"))
	}
	out := map[string]V{}
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, contractjson.Invalid(err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, contractjson.Invalid(errors.New("expected a JSON object key"))
		}
		if _, dup := out[key]; dup {
			return nil, contractjson.At(key, fmt.Errorf("duplicate field %q", key))
		}
		var valRaw json.RawMessage
		if err := dec.Decode(&valRaw); err != nil {
			return nil, contractjson.At(key, err)
		}
		if strings.TrimSpace(string(valRaw)) == "null" {
			return nil, contractjson.At(key, fmt.Errorf("%s cannot be null", key))
		}
		var val V
		if err := json.Unmarshal(valRaw, &val); err != nil {
			return nil, contractjson.At(key, err)
		}
		out[key] = val
	}
	if _, err := dec.Token(); err != nil {
		return nil, contractjson.Invalid(err)
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, contractjson.Invalid(errors.New("expected one JSON object"))
	}
	return out, nil
}

func decodeStrictStringSlice(raw json.RawMessage) ([]string, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, contractjson.Invalid(errors.New("expected a JSON array of strings"))
	}
	out := make([]string, len(items))
	for i, item := range items {
		if strings.TrimSpace(string(item)) == "null" {
			return nil, contractjson.At(strconv.Itoa(i), errors.New("element cannot be null"))
		}
		var s string
		if err := json.Unmarshal(item, &s); err != nil {
			return nil, contractjson.At(strconv.Itoa(i), errors.New("expected a JSON string"))
		}
		out[i] = s
	}
	return out, nil
}
