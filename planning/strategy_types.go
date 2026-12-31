package planning

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// StrategyMaxIDBytes is the inclusive maximum ASCII byte length for
	// canonical action, strategy, account, and entity identifiers.
	StrategyMaxIDBytes = 64

	// StrategyMaxRefBytes is the inclusive maximum ASCII byte length for
	// generic resourceRef and bucketRef identifiers.
	StrategyMaxRefBytes = 128

	// StrategyMaxTitleBytes is the inclusive maximum UTF-8 byte length for
	// trimmed action titles and strategy names.
	StrategyMaxTitleBytes = 160

	// StrategyMaxSummaryBytes is the inclusive maximum UTF-8 byte length for
	// trimmed action summaries, strategy descriptions, and limit descriptions.
	StrategyMaxSummaryBytes = 1024

	// StrategyMaxCaveatBytes is the inclusive maximum UTF-8 byte length for
	// each provenance caveat string.
	StrategyMaxCaveatBytes = 512

	// StrategyMinCivilYear is the inclusive lower bound for civil years in
	// strategy dates and tax-year fields.
	StrategyMinCivilYear = 1900

	// StrategyMaxCivilYear is the inclusive upper bound for civil years in
	// strategy dates and tax-year fields.
	StrategyMaxCivilYear = 2199

	// StrategyMinHorizonMonths is the inclusive lower bound for ActionHorizon.HorizonMonths.
	StrategyMinHorizonMonths = 1

	// StrategyMaxHorizonMonths is the inclusive upper bound (60 years) for
	// ActionHorizon.HorizonMonths.
	StrategyMaxHorizonMonths = 720

	// StrategyMaxActionsPerRequest is the maximum number of actions accepted in
	// a single composite strategy evaluation request.
	StrategyMaxActionsPerRequest = 128

	// StrategyMaxStrategiesPerRequest is the maximum number of composite
	// strategies accepted in a single evaluation request.
	StrategyMaxStrategiesPerRequest = 32

	// StrategyMaxActionsPerStrategy is the maximum number of action IDs in a
	// single CompositeStrategy.
	StrategyMaxActionsPerStrategy = 64

	// Well-known household-hydrated resourceRef tokens for the generic resource ledger.
	StrategyResourceHouseholdCash          = "household-cash"
	StrategyResourceMonthlySavingsCapacity = "monthly-savings-capacity"
	StrategyResourceLoanPrincipalPrefix    = "loan-principal:"

	// Supported statutoryRuleId keys resolved from internal/specialist/tax-rules-<year>.json.
	StatutoryRuleElectiveDeferral401k               = "elective_deferral_401k"
	StatutoryRuleDefinedContributionAnnualAdditions = "defined_contribution_annual_additions"
	StatutoryRuleIRAContributionLimit               = "ira_contribution_limit"
	StatutoryRuleHSAContributionLimit               = "hsa_contribution_limit"
	StatutoryRuleAnnualGiftExclusion                = "annual_gift_exclusion"
	StatutoryRuleQCDAnnualLimit                     = "qcd_annual_limit"

	// Closed eligibilityFlags tokens on ActionTaxEffects.
	TaxEligibilityFlagRothIRAContribution         = "roth_ira_contribution"
	TaxEligibilityFlagTraditionalIRADeductible    = "traditional_ira_deductible_contribution"
	TaxEligibilityFlagTraditionalIRANondeductible = "traditional_ira_nondeductible_contribution"
	TaxEligibilityFlagPretax401kCatchup           = "pretax_401k_catchup_contribution"

	// Closed HSA coverage tier tokens on EvaluateCompositeStrategiesRequest.HSACoverageTier.
	StrategyHSACoverageSelfOnly = "self_only"
	StrategyHSACoverageFamily   = "family"

	// Closed requiredTaxTreatments tokens for excluded tax regimes.
	StrategyTaxTreatmentStateTax = "state_tax"
	StrategyTaxTreatmentIRMAA    = "irmaa"
	StrategyTaxTreatmentNIIT     = "niit"
	StrategyTaxTreatmentAMT      = "amt"

	// Canonical constraint violation / warning codes shared across Wave 2 evaluators.
	StrategyViolationMissingActionDependency     = "missing_action_dependency"
	StrategyViolationMutuallyExclusiveActions    = "mutually_exclusive_actions"
	StrategyViolationActionDependencyCycle       = "action_dependency_cycle"
	StrategyViolationResourceOverallocated       = "resource_overallocated"
	StrategyViolationMandateCashReserveBreach    = "mandate_cash_reserve_breach"
	StrategyViolationMandateCashReserveBelowTgt  = "mandate_cash_reserve_below_target"
	StrategyViolationMonthlySavingsCapacity      = "monthly_savings_capacity_exceeded"
	StrategyViolationDebtOverpayment             = "debt_overpayment"
	StrategyViolationContributionLimitExceeded   = "contribution_limit_exceeded"
	StrategyViolationBucketLimitExceeded         = "bucket_limit_exceeded"
	StrategyViolationMandateSingleStockBreach    = "mandate_single_stock_breach"
	StrategyViolationMandateAllocationBandBreach = "mandate_allocation_band_breach"
	StrategyViolationGoalPriorityInversion       = "goal_priority_inversion"

	strategySecretScanMaxBytes = 8192
)

var (
	strategyIDRe   = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`)
	strategyKindRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	strategyRefRe  = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$`)
	strategyYMRe   = regexp.MustCompile(`^[0-9]{4}-(0[1-9]|1[0-2])$`)
)

// DefaultStrategyRankingBasis returns the canonical deterministic sort basis
// surfaced in EvaluateCompositeStrategiesResult.RankingBasis (never labeling
// rank #1 as "recommended").
func DefaultStrategyRankingBasis() []string {
	return []string{
		"feasible_desc",
		"blocking_violations_asc",
		"goal_shortfall_reduction_desc",
		"net_worth_impact_desc",
		"strategy_id_asc",
	}
}

// DefaultExcludedTaxRegimes returns the unconditional excluded tax regimes
// reported on every TaxInteractionSummary per ADR-0009.
func DefaultExcludedTaxRegimes() []string {
	return []string{
		"amt_excluded",
		"irmaa_surcharge_excluded",
		"niit_excluded",
		"state_and_local_tax_excluded",
	}
}

// StrategyEffectTiming identifies whether a generic resource effect or limit
// applies upfront or on a recurring monthly cadence.
type StrategyEffectTiming string

const (
	StrategyTimingUpfront StrategyEffectTiming = "upfront"
	StrategyTimingMonthly StrategyEffectTiming = "monthly"
)

// IsValid reports whether t is upfront or monthly.
func (t StrategyEffectTiming) IsValid() bool {
	return t == StrategyTimingUpfront || t == StrategyTimingMonthly
}

// StrategyEffectDirection identifies whether a generic resource effect debits
// or credits the referenced resource.
type StrategyEffectDirection string

const (
	StrategyDirectionDebit  StrategyEffectDirection = "debit"
	StrategyDirectionCredit StrategyEffectDirection = "credit"
)

// IsValid reports whether d is debit or credit.
func (d StrategyEffectDirection) IsValid() bool {
	return d == StrategyDirectionDebit || d == StrategyDirectionCredit
}

// StrategyAuthorizationRequirement declares declarative human-review metadata
// on CandidateFinancialAction/v1. A4 never executes actions and never issues
// authorization artifacts (INV-0009-06).
type StrategyAuthorizationRequirement string

const (
	StrategyAuthExplicitHumanApproval StrategyAuthorizationRequirement = "explicit_human_approval"
	StrategyAuthInformationalOnly     StrategyAuthorizationRequirement = "informational_only"
)

// IsValid reports whether r is explicit_human_approval or informational_only.
func (r StrategyAuthorizationRequirement) IsValid() bool {
	return r == StrategyAuthExplicitHumanApproval || r == StrategyAuthInformationalOnly
}

// StrategyCompleteness reports top-level completeness for strategy extraction
// or evaluation results.
type StrategyCompleteness string

const (
	StrategyCompletenessComplete StrategyCompleteness = "complete"
	StrategyCompletenessPartial  StrategyCompleteness = "partial"
)

// IsValid reports whether c is complete or partial.
func (c StrategyCompleteness) IsValid() bool {
	return c == StrategyCompletenessComplete || c == StrategyCompletenessPartial
}

// StrategySubCompleteness reports completeness on a sub-domain ledger or summary.
type StrategySubCompleteness string

const (
	StrategySubCompletenessComplete      StrategySubCompleteness = "complete"
	StrategySubCompletenessIncomplete    StrategySubCompleteness = "incomplete"
	StrategySubCompletenessNotApplicable StrategySubCompleteness = "not_applicable"
)

// IsValid reports whether c is complete, incomplete, or not_applicable.
func (c StrategySubCompleteness) IsValid() bool {
	return c == StrategySubCompletenessComplete || c == StrategySubCompletenessIncomplete || c == StrategySubCompletenessNotApplicable
}

// StrategyAllocationBandBreachSeverity controls whether HouseholdMandate
// AllocationTargets band breaches block strategy feasibility. Per ADR-0009,
// v1 defaults to blocking_on_worsen.
type StrategyAllocationBandBreachSeverity string

const (
	StrategyAllocationBreachBlockingOnWorsen StrategyAllocationBandBreachSeverity = "blocking_on_worsen"
	StrategyAllocationBreachWarningOnly      StrategyAllocationBandBreachSeverity = "warning_only"
	StrategyAllocationBreachAlwaysBlocking   StrategyAllocationBandBreachSeverity = "always_blocking"
)

// IsValid reports whether s is a supported allocation-band breach severity.
func (s StrategyAllocationBandBreachSeverity) IsValid() bool {
	switch s {
	case StrategyAllocationBreachBlockingOnWorsen,
		StrategyAllocationBreachWarningOnly,
		StrategyAllocationBreachAlwaysBlocking:
		return true
	default:
		return false
	}
}

// StrategyViolationSeverity classifies a constraint finding as blocking or warning.
type StrategyViolationSeverity string

const (
	StrategyViolationSeverityBlocking StrategyViolationSeverity = "blocking"
	StrategyViolationSeverityWarning  StrategyViolationSeverity = "warning"
)

// IsValid reports whether s is blocking or warning.
func (s StrategyViolationSeverity) IsValid() bool {
	return s == StrategyViolationSeverityBlocking || s == StrategyViolationSeverityWarning
}

// IsValidStatutoryRuleID reports whether ruleID is one of the 6 supported
// statutory contribution/exclusion keys resolved from tax-rules-<year>.json.
func IsValidStatutoryRuleID(ruleID string) bool {
	switch ruleID {
	case StatutoryRuleElectiveDeferral401k,
		StatutoryRuleDefinedContributionAnnualAdditions,
		StatutoryRuleIRAContributionLimit,
		StatutoryRuleHSAContributionLimit,
		StatutoryRuleAnnualGiftExclusion,
		StatutoryRuleQCDAnnualLimit:
		return true
	default:
		return false
	}
}

// IsValidTaxEligibilityFlag reports whether flag is one of the closed
// eligibilityFlags tokens accepted on ActionTaxEffects.
func IsValidTaxEligibilityFlag(flag string) bool {
	switch flag {
	case TaxEligibilityFlagRothIRAContribution,
		TaxEligibilityFlagTraditionalIRADeductible,
		TaxEligibilityFlagTraditionalIRANondeductible,
		TaxEligibilityFlagPretax401kCatchup:
		return true
	default:
		return false
	}
}

// IsValidStrategyRequiredTaxTreatment reports whether token is a recognized
// excluded tax regime token accepted in requiredTaxTreatments.
func IsValidStrategyRequiredTaxTreatment(token string) bool {
	switch token {
	case StrategyTaxTreatmentStateTax,
		StrategyTaxTreatmentIRMAA,
		StrategyTaxTreatmentNIIT,
		StrategyTaxTreatmentAMT:
		return true
	default:
		return false
	}
}

// IsValidStrategyHSACoverageTier reports whether tier is self_only or family.
func IsValidStrategyHSACoverageTier(tier string) bool {
	return tier == StrategyHSACoverageSelfOnly || tier == StrategyHSACoverageFamily
}

// ValidateStrategyID checks that id is 1..64 ASCII bytes matching
// ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$.
func ValidateStrategyID(id string) error {
	if len(id) == 0 || len(id) > StrategyMaxIDBytes || !strategyIDRe.MatchString(id) {
		return contractjson.Invalid(fmt.Errorf("id must be 1..%d ASCII characters matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$", StrategyMaxIDBytes))
	}
	return nil
}

// ValidateStrategyRef checks that ref is 1..128 ASCII bytes matching
// ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$.
func ValidateStrategyRef(ref string) error {
	if len(ref) == 0 || len(ref) > StrategyMaxRefBytes || !strategyRefRe.MatchString(ref) {
		return contractjson.Invalid(fmt.Errorf("reference must be 1..%d ASCII characters matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,127}$", StrategyMaxRefBytes))
	}
	return nil
}

// ValidateStrategyKind checks that an optional descriptive kind label matches
// ^[a-z0-9][a-z0-9._-]{0,63}$. Kind is metadata only and never drives
// constraint evaluation (INV-0009-01).
func ValidateStrategyKind(kind string) error {
	if kind == "" {
		return nil
	}
	if len(kind) > StrategyMaxIDBytes || !strategyKindRe.MatchString(kind) {
		return contractjson.Invalid(fmt.Errorf("kind must be 1..%d ASCII characters matching ^[a-z0-9][a-z0-9._-]{0,63}$", StrategyMaxIDBytes))
	}
	return nil
}

func validateStrategyCivilDate(date string) error {
	t, err := parseStrictISODate(date)
	if err != nil {
		return contractjson.Invalid(err)
	}
	if t.Year() < StrategyMinCivilYear || t.Year() > StrategyMaxCivilYear {
		return contractjson.Invalid(fmt.Errorf("date year must be between %d and %d", StrategyMinCivilYear, StrategyMaxCivilYear))
	}
	return nil
}

func validateStrategyYearMonth(ym string) error {
	if !strategyYMRe.MatchString(ym) {
		return contractjson.Invalid(errors.New("expected YYYY-MM"))
	}
	year, err := strconv.Atoi(ym[:4])
	if err != nil || year < StrategyMinCivilYear || year > StrategyMaxCivilYear {
		return contractjson.Invalid(fmt.Errorf("year must be between %d and %d", StrategyMinCivilYear, StrategyMaxCivilYear))
	}
	return nil
}

func validateStrategyTaxYear(year int) error {
	if year < StrategyMinCivilYear || year > StrategyMaxCivilYear {
		return contractjson.Invalid(fmt.Errorf("taxYear must be between %d and %d", StrategyMinCivilYear, StrategyMaxCivilYear))
	}
	return nil
}

func validateStrategyTextField(field, raw string, required bool, maxBytes int) (string, error) {
	if raw == "" {
		if required {
			return "", contractjson.At(field, fmt.Errorf("%s must be nonblank", field))
		}
		return "", nil
	}
	if !utf8.ValidString(raw) {
		return "", contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
	}
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) == 0 {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank", field))
	}
	if len(trimmed) > maxBytes {
		return "", contractjson.At(field, fmt.Errorf("%s must be at most %d UTF-8 bytes", field, maxBytes))
	}
	if len(trimmed) <= strategySecretScanMaxBytes {
		if err := ValidateNoSecretMaterial(field, trimmed); err != nil {
			return "", err
		}
	}
	return trimmed, nil
}

func validateStrategyOptionalDigest(field, value string) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) || strings.IndexFunc(value, unicode.IsControl) >= 0 || strings.TrimSpace(value) != value {
		return contractjson.At(field, fmt.Errorf("%s must not contain whitespace or control characters", field))
	}
	if len(value) > StrategyMaxRefBytes {
		return contractjson.At(field, fmt.Errorf("%s must be at most %d bytes", field, StrategyMaxRefBytes))
	}
	if suffix, ok := strings.CutPrefix(value, "sha256:"); ok && ValidateDocumentSHA256(suffix) == nil {
		return nil
	}
	if ValidateDocumentSHA256(value) == nil {
		return nil
	}
	return contractjson.At(field, fmt.Errorf("%s must be 64 lowercase hex characters or sha256:<64 lowercase hex>", field))
}

func decodeStrategyOptionalString(field string, ptr *string) (string, error) {
	if ptr == nil {
		return "", nil
	}
	if *ptr == "" {
		return "", contractjson.At(field, fmt.Errorf("%s must be nonblank when supplied (omit instead)", field))
	}
	return *ptr, nil
}

func canonicalizeStrategySortedIDs(field string, ids []string) ([]string, error) {
	if len(ids) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if err := ValidateStrategyID(id); err != nil {
			return nil, contractjson.At(field, contractjson.At(idx, err))
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func canonicalizeStrategyUniqueIDsPreservingOrder(field string, ids []string, maxCount int) ([]string, error) {
	if len(ids) > maxCount {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d entries", field, maxCount))
	}
	if len(ids) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(ids))
	out := make([]string, 0, len(ids))
	for i, id := range ids {
		idx := strconv.Itoa(i)
		if err := ValidateStrategyID(id); err != nil {
			return nil, contractjson.At(field, contractjson.At(idx, err))
		}
		if _, dup := seen[id]; dup {
			return nil, contractjson.At(field, contractjson.At(idx, fmt.Errorf("duplicate id %q", id)))
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	return slices.Clip(out), nil
}

func canonicalizeStrategyStringSlice(field string, values []string, maxItemBytes int) ([]string, error) {
	if len(values) == 0 {
		return []string{}, nil
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for i, raw := range values {
		idx := strconv.Itoa(i)
		trimmed, err := validateStrategyTextField(idx, raw, true, maxItemBytes)
		if err != nil {
			return nil, contractjson.At(field, err)
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		out = append(out, trimmed)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func decodeStrategyStructSlice[T any](raw json.RawMessage) ([]T, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, contractjson.Invalid(errors.New("expected a JSON array"))
	}
	out := make([]T, len(items))
	for i, item := range items {
		idx := strconv.Itoa(i)
		if strings.TrimSpace(string(item)) == "null" {
			return nil, contractjson.At(idx, errors.New("element cannot be null"))
		}
		if err := json.Unmarshal(item, &out[i]); err != nil {
			return nil, contractjson.At(idx, err)
		}
	}
	return out, nil
}

// ActionResourceEffect encodes one generic single-dollar resource debit or
// credit applied by a CandidateFinancialAction.
type ActionResourceEffect struct {
	ResourceRef   string                  `json:"resourceRef"`
	Amount        USD                     `json:"amount"`
	Timing        StrategyEffectTiming    `json:"timing"`
	Direction     StrategyEffectDirection `json:"direction"`
	EffectiveDate string                  `json:"effectiveDate,omitempty"`
}

// UnmarshalJSON strictly decodes and validates ActionResourceEffect.
func (e *ActionResourceEffect) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ResourceRef   string                  `json:"resourceRef"`
		Amount        USD                     `json:"amount"`
		Timing        StrategyEffectTiming    `json:"timing"`
		Direction     StrategyEffectDirection `json:"direction"`
		EffectiveDate *string                 `json:"effectiveDate,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effDate, err := decodeStrategyOptionalString("effectiveDate", wire.EffectiveDate)
	if err != nil {
		return err
	}
	decoded := ActionResourceEffect{
		ResourceRef:   wire.ResourceRef,
		Amount:        wire.Amount,
		Timing:        wire.Timing,
		Direction:     wire.Direction,
		EffectiveDate: effDate,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*e = canon
	return nil
}

// Validate checks ActionResourceEffect invariants without mutating e.
func (e ActionResourceEffect) Validate() error {
	_, err := e.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of ActionResourceEffect.
func (e ActionResourceEffect) Canonical() (ActionResourceEffect, error) {
	if err := ValidateStrategyRef(e.ResourceRef); err != nil {
		return ActionResourceEffect{}, contractjson.At("resourceRef", err)
	}
	if e.Amount.Cents() <= 0 {
		return ActionResourceEffect{}, contractjson.At("amount", errors.New("amount must be strictly positive (> $0.00)"))
	}
	if !e.Timing.IsValid() {
		return ActionResourceEffect{}, contractjson.At("timing", errors.New("timing must be upfront or monthly"))
	}
	if !e.Direction.IsValid() {
		return ActionResourceEffect{}, contractjson.At("direction", errors.New("direction must be debit or credit"))
	}
	if e.EffectiveDate != "" {
		if err := validateStrategyCivilDate(e.EffectiveDate); err != nil {
			return ActionResourceEffect{}, contractjson.At("effectiveDate", err)
		}
	}
	return e, nil
}

func compareActionResourceEffects(a, b ActionResourceEffect) int {
	if c := cmp.Compare(a.ResourceRef, b.ResourceRef); c != 0 {
		return c
	}
	if c := cmp.Compare(string(a.Timing), string(b.Timing)); c != 0 {
		return c
	}
	if c := cmp.Compare(string(a.Direction), string(b.Direction)); c != 0 {
		return c
	}
	if c := cmp.Compare(a.EffectiveDate, b.EffectiveDate); c != 0 {
		return c
	}
	return cmp.Compare(a.Amount.Cents(), b.Amount.Cents())
}

// ActionBucketEffect encodes one generic annual or time-bounded contribution /
// exclusion bucket consumption applied by a CandidateFinancialAction.
type ActionBucketEffect struct {
	BucketRef           string `json:"bucketRef"`
	TaxYear             int    `json:"taxYear"`
	Amount              USD    `json:"amount"`
	EffectiveDate       string `json:"effectiveDate,omitempty"`
	StatutoryRuleID     string `json:"statutoryRuleId,omitempty"`
	SubjectEntityID     string `json:"subjectEntityId,omitempty"`
	BeneficiaryEntityID string `json:"beneficiaryEntityId,omitempty"`
}

// UnmarshalJSON strictly decodes and validates ActionBucketEffect.
func (e *ActionBucketEffect) UnmarshalJSON(raw []byte) error {
	var wire struct {
		BucketRef           string  `json:"bucketRef"`
		TaxYear             int     `json:"taxYear"`
		Amount              USD     `json:"amount"`
		EffectiveDate       *string `json:"effectiveDate,omitempty"`
		StatutoryRuleID     *string `json:"statutoryRuleId,omitempty"`
		SubjectEntityID     *string `json:"subjectEntityId,omitempty"`
		BeneficiaryEntityID *string `json:"beneficiaryEntityId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effDate, err := decodeStrategyOptionalString("effectiveDate", wire.EffectiveDate)
	if err != nil {
		return err
	}
	ruleID, err := decodeStrategyOptionalString("statutoryRuleId", wire.StatutoryRuleID)
	if err != nil {
		return err
	}
	subjectID, err := decodeStrategyOptionalString("subjectEntityId", wire.SubjectEntityID)
	if err != nil {
		return err
	}
	beneficiaryID, err := decodeStrategyOptionalString("beneficiaryEntityId", wire.BeneficiaryEntityID)
	if err != nil {
		return err
	}
	decoded := ActionBucketEffect{
		BucketRef:           wire.BucketRef,
		TaxYear:             wire.TaxYear,
		Amount:              wire.Amount,
		EffectiveDate:       effDate,
		StatutoryRuleID:     ruleID,
		SubjectEntityID:     subjectID,
		BeneficiaryEntityID: beneficiaryID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*e = canon
	return nil
}

// Validate checks ActionBucketEffect invariants without mutating e.
func (e ActionBucketEffect) Validate() error {
	_, err := e.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of ActionBucketEffect.
func (e ActionBucketEffect) Canonical() (ActionBucketEffect, error) {
	if err := ValidateStrategyRef(e.BucketRef); err != nil {
		return ActionBucketEffect{}, contractjson.At("bucketRef", err)
	}
	if err := validateStrategyTaxYear(e.TaxYear); err != nil {
		return ActionBucketEffect{}, contractjson.At("taxYear", err)
	}
	if e.Amount.Cents() <= 0 {
		return ActionBucketEffect{}, contractjson.At("amount", errors.New("amount must be strictly positive (> $0.00)"))
	}
	if e.EffectiveDate != "" {
		if err := validateStrategyCivilDate(e.EffectiveDate); err != nil {
			return ActionBucketEffect{}, contractjson.At("effectiveDate", err)
		}
	}
	if e.StatutoryRuleID != "" && !IsValidStatutoryRuleID(e.StatutoryRuleID) {
		return ActionBucketEffect{}, contractjson.At("statutoryRuleId", fmt.Errorf("unsupported statutoryRuleId %q", e.StatutoryRuleID))
	}
	if e.SubjectEntityID != "" {
		if err := ValidateStrategyID(e.SubjectEntityID); err != nil {
			return ActionBucketEffect{}, contractjson.At("subjectEntityId", err)
		}
	}
	if e.BeneficiaryEntityID != "" {
		if err := ValidateStrategyID(e.BeneficiaryEntityID); err != nil {
			return ActionBucketEffect{}, contractjson.At("beneficiaryEntityId", err)
		}
	}
	return e, nil
}

func compareActionBucketEffects(a, b ActionBucketEffect) int {
	if c := cmp.Compare(a.BucketRef, b.BucketRef); c != 0 {
		return c
	}
	if c := cmp.Compare(a.TaxYear, b.TaxYear); c != 0 {
		return c
	}
	if c := cmp.Compare(a.StatutoryRuleID, b.StatutoryRuleID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.SubjectEntityID, b.SubjectEntityID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.BeneficiaryEntityID, b.BeneficiaryEntityID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.EffectiveDate, b.EffectiveDate); c != 0 {
		return c
	}
	return cmp.Compare(a.Amount.Cents(), b.Amount.Cents())
}

// ActionTaxEffects encodes generic federal taxable income deltas, optional
// cash-tax funding resource routing, and closed eligibility flags.
type ActionTaxEffects struct {
	TaxYear                     int      `json:"taxYear,omitempty"`
	OrdinaryIncomeDelta         Balance  `json:"ordinaryIncomeDelta"`
	LTCGDelta                   Balance  `json:"ltcgDelta"`
	TaxPaidFromResourceRef      string   `json:"taxPaidFromResourceRef,omitempty"`
	StandaloneEstimatedTaxDelta Balance  `json:"standaloneEstimatedTaxDelta"`
	EligibilityFlags            []string `json:"eligibilityFlags,omitempty"`
}

// UnmarshalJSON strictly decodes and validates ActionTaxEffects.
func (t *ActionTaxEffects) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TaxYear                     *int            `json:"taxYear,omitempty"`
		OrdinaryIncomeDelta         *Balance        `json:"ordinaryIncomeDelta,omitempty"`
		LTCGDelta                   *Balance        `json:"ltcgDelta,omitempty"`
		TaxPaidFromResourceRef      *string         `json:"taxPaidFromResourceRef,omitempty"`
		StandaloneEstimatedTaxDelta *Balance        `json:"standaloneEstimatedTaxDelta,omitempty"`
		EligibilityFlags            json.RawMessage `json:"eligibilityFlags,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var taxYear int
	if wire.TaxYear != nil {
		if *wire.TaxYear == 0 {
			return contractjson.At("taxYear", fmt.Errorf("taxYear must be between %d and %d", StrategyMinCivilYear, StrategyMaxCivilYear))
		}
		taxYear = *wire.TaxYear
	}
	var ordDelta, ltcgDelta, standaloneDelta Balance
	if wire.OrdinaryIncomeDelta != nil {
		ordDelta = *wire.OrdinaryIncomeDelta
	}
	if wire.LTCGDelta != nil {
		ltcgDelta = *wire.LTCGDelta
	}
	if wire.StandaloneEstimatedTaxDelta != nil {
		standaloneDelta = *wire.StandaloneEstimatedTaxDelta
	}
	paidFrom, err := decodeStrategyOptionalString("taxPaidFromResourceRef", wire.TaxPaidFromResourceRef)
	if err != nil {
		return err
	}
	var flags []string
	if len(wire.EligibilityFlags) > 0 {
		flags, err = decodeStrictStringSlice(wire.EligibilityFlags)
		if err != nil {
			return contractjson.At("eligibilityFlags", err)
		}
	}
	decoded := ActionTaxEffects{
		TaxYear:                     taxYear,
		OrdinaryIncomeDelta:         ordDelta,
		LTCGDelta:                   ltcgDelta,
		TaxPaidFromResourceRef:      paidFrom,
		StandaloneEstimatedTaxDelta: standaloneDelta,
		EligibilityFlags:            flags,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*t = canon
	return nil
}

// Validate checks ActionTaxEffects invariants without mutating t.
func (t ActionTaxEffects) Validate() error {
	_, err := t.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of ActionTaxEffects with
// sorted, deduplicated eligibilityFlags.
func (t ActionTaxEffects) Canonical() (ActionTaxEffects, error) {
	if t.TaxYear != 0 {
		if err := validateStrategyTaxYear(t.TaxYear); err != nil {
			return ActionTaxEffects{}, contractjson.At("taxYear", err)
		}
	}
	if t.TaxPaidFromResourceRef != "" {
		if err := ValidateStrategyRef(t.TaxPaidFromResourceRef); err != nil {
			return ActionTaxEffects{}, contractjson.At("taxPaidFromResourceRef", err)
		}
	}
	var canonFlags []string
	if len(t.EligibilityFlags) > 0 {
		seen := make(map[string]struct{}, len(t.EligibilityFlags))
		canonFlags = make([]string, 0, len(t.EligibilityFlags))
		for i, flag := range t.EligibilityFlags {
			idx := strconv.Itoa(i)
			if !IsValidTaxEligibilityFlag(flag) {
				return ActionTaxEffects{}, contractjson.At("eligibilityFlags", contractjson.At(idx, fmt.Errorf("unsupported eligibilityFlag %q", flag)))
			}
			if _, dup := seen[flag]; dup {
				continue
			}
			seen[flag] = struct{}{}
			canonFlags = append(canonFlags, flag)
		}
		slices.Sort(canonFlags)
		canonFlags = slices.Clip(canonFlags)
	}
	return ActionTaxEffects{
		TaxYear:                     t.TaxYear,
		OrdinaryIncomeDelta:         t.OrdinaryIncomeDelta,
		LTCGDelta:                   t.LTCGDelta,
		TaxPaidFromResourceRef:      t.TaxPaidFromResourceRef,
		StandaloneEstimatedTaxDelta: t.StandaloneEstimatedTaxDelta,
		EligibilityFlags:            canonFlags,
	}, nil
}

// ActionPortfolioDelta encodes one signed exact-cent trade or allocation shift
// applied to an account and asset class (plus optional equity symbol).
type ActionPortfolioDelta struct {
	AccountID   string `json:"accountId"`
	AssetClass  string `json:"assetClass"`
	Symbol      string `json:"symbol,omitempty"`
	AmountDelta USD    `json:"amountDelta"`
}

// UnmarshalJSON strictly decodes and validates ActionPortfolioDelta.
func (d *ActionPortfolioDelta) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AccountID   string  `json:"accountId"`
		AssetClass  string  `json:"assetClass"`
		Symbol      *string `json:"symbol,omitempty"`
		AmountDelta USD     `json:"amountDelta"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	sym, err := decodeStrategyOptionalString("symbol", wire.Symbol)
	if err != nil {
		return err
	}
	decoded := ActionPortfolioDelta{
		AccountID:   wire.AccountID,
		AssetClass:  wire.AssetClass,
		Symbol:      sym,
		AmountDelta: wire.AmountDelta,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*d = canon
	return nil
}

// Validate checks ActionPortfolioDelta invariants without mutating d.
func (d ActionPortfolioDelta) Validate() error {
	_, err := d.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of ActionPortfolioDelta.
func (d ActionPortfolioDelta) Canonical() (ActionPortfolioDelta, error) {
	if err := ValidateStrategyID(d.AccountID); err != nil {
		return ActionPortfolioDelta{}, contractjson.At("accountId", err)
	}
	if !validAssetClass(d.AssetClass) {
		return ActionPortfolioDelta{}, contractjson.At("assetClass", errors.New("assetClass must be us_equity, intl_equity, bonds, reit, cash, or other"))
	}
	sym := ""
	if d.Symbol != "" {
		trimmed, err := validateStrategyTextField("symbol", d.Symbol, true, 32)
		if err != nil {
			return ActionPortfolioDelta{}, err
		}
		if strings.ContainsAny(trimmed, " \t") {
			return ActionPortfolioDelta{}, contractjson.At("symbol", errors.New("symbol must not contain whitespace"))
		}
		sym = strings.ToUpper(trimmed)
	}
	if d.AmountDelta.Cents() == 0 {
		return ActionPortfolioDelta{}, contractjson.At("amountDelta", errors.New("amountDelta must be non-zero"))
	}
	return ActionPortfolioDelta{
		AccountID:   d.AccountID,
		AssetClass:  d.AssetClass,
		Symbol:      sym,
		AmountDelta: d.AmountDelta,
	}, nil
}

func compareActionPortfolioDeltas(a, b ActionPortfolioDelta) int {
	if c := cmp.Compare(a.AccountID, b.AccountID); c != 0 {
		return c
	}
	if c := cmp.Compare(a.AssetClass, b.AssetClass); c != 0 {
		return c
	}
	if c := cmp.Compare(a.Symbol, b.Symbol); c != 0 {
		return c
	}
	return cmp.Compare(a.AmountDelta.Cents(), b.AmountDelta.Cents())
}

// ActionCashFlowImpact reports expected recurring monthly and non-capital
// one-time cash-flow changes (preserving known vs unknown Balance observations).
type ActionCashFlowImpact struct {
	MonthlyDelta Balance `json:"monthlyDelta"`
	OneTimeDelta Balance `json:"oneTimeDelta"`
}

// UnmarshalJSON strictly decodes ActionCashFlowImpact.
func (c *ActionCashFlowImpact) UnmarshalJSON(raw []byte) error {
	var wire struct {
		MonthlyDelta *Balance `json:"monthlyDelta,omitempty"`
		OneTimeDelta *Balance `json:"oneTimeDelta,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var out ActionCashFlowImpact
	if wire.MonthlyDelta != nil {
		out.MonthlyDelta = *wire.MonthlyDelta
	}
	if wire.OneTimeDelta != nil {
		out.OneTimeDelta = *wire.OneTimeDelta
	}
	*c = out
	return nil
}

// ActionHorizon records the civil date window and duration in months over which
// an action's effects and expected net-worth impact apply.
type ActionHorizon struct {
	StartDate     string `json:"startDate"`
	EndDate       string `json:"endDate,omitempty"`
	HorizonMonths int    `json:"horizonMonths"`
}

// UnmarshalJSON strictly decodes and validates ActionHorizon.
func (h *ActionHorizon) UnmarshalJSON(raw []byte) error {
	var wire struct {
		StartDate     string  `json:"startDate"`
		EndDate       *string `json:"endDate,omitempty"`
		HorizonMonths int     `json:"horizonMonths"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	endDate, err := decodeStrategyOptionalString("endDate", wire.EndDate)
	if err != nil {
		return err
	}
	decoded := ActionHorizon{
		StartDate:     wire.StartDate,
		EndDate:       endDate,
		HorizonMonths: wire.HorizonMonths,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*h = canon
	return nil
}

// Validate checks ActionHorizon invariants without mutating h.
func (h ActionHorizon) Validate() error {
	_, err := h.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of ActionHorizon.
func (h ActionHorizon) Canonical() (ActionHorizon, error) {
	if err := validateStrategyCivilDate(h.StartDate); err != nil {
		return ActionHorizon{}, contractjson.At("startDate", err)
	}
	if h.EndDate != "" {
		if err := validateStrategyCivilDate(h.EndDate); err != nil {
			return ActionHorizon{}, contractjson.At("endDate", err)
		}
		if h.EndDate < h.StartDate {
			return ActionHorizon{}, contractjson.At("endDate", errors.New("endDate must be on or after startDate"))
		}
	}
	if h.HorizonMonths < StrategyMinHorizonMonths || h.HorizonMonths > StrategyMaxHorizonMonths {
		return ActionHorizon{}, contractjson.At("horizonMonths", fmt.Errorf("horizonMonths must be between %d and %d", StrategyMinHorizonMonths, StrategyMaxHorizonMonths))
	}
	return h, nil
}

// ActionAuthorizationSpec carries declarative review metadata only. Per
// ADR-0009 (INV-0009-06), it intentionally omits any standing-authorization
// eligibility wire field (standing-authorization eligibility belongs solely to
// A3 #930/#1175).
type ActionAuthorizationSpec struct {
	Requirement               StrategyAuthorizationRequirement `json:"requirement"`
	RequiredApproverEntityIDs []string                         `json:"requiredApproverEntityIds,omitempty"`
}

// UnmarshalJSON strictly decodes and validates ActionAuthorizationSpec.
// Unknown fields (including any attempted standingAuthorizationEligible field)
// fail closed with an RFC 6901 JSON Pointer error.
func (a *ActionAuthorizationSpec) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Requirement               StrategyAuthorizationRequirement `json:"requirement"`
		RequiredApproverEntityIDs json.RawMessage                  `json:"requiredApproverEntityIds,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var approvers []string
	if len(wire.RequiredApproverEntityIDs) > 0 {
		var err error
		approvers, err = decodeStrictStringSlice(wire.RequiredApproverEntityIDs)
		if err != nil {
			return contractjson.At("requiredApproverEntityIds", err)
		}
	}
	decoded := ActionAuthorizationSpec{
		Requirement:               wire.Requirement,
		RequiredApproverEntityIDs: approvers,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*a = canon
	return nil
}

// Validate checks ActionAuthorizationSpec invariants without mutating a.
func (a ActionAuthorizationSpec) Validate() error {
	_, err := a.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of ActionAuthorizationSpec.
func (a ActionAuthorizationSpec) Canonical() (ActionAuthorizationSpec, error) {
	if !a.Requirement.IsValid() {
		return ActionAuthorizationSpec{}, contractjson.At("requirement", errors.New("requirement must be explicit_human_approval or informational_only"))
	}
	var approvers []string
	if len(a.RequiredApproverEntityIDs) > 0 {
		var err error
		approvers, err = canonicalizeStrategySortedIDs("requiredApproverEntityIds", a.RequiredApproverEntityIDs)
		if err != nil {
			return ActionAuthorizationSpec{}, err
		}
	}
	return ActionAuthorizationSpec{
		Requirement:               a.Requirement,
		RequiredApproverEntityIDs: approvers,
	}, nil
}

// ActionEngineProvenance binds a CandidateFinancialAction to the household
// snapshot digest, evaluation date, optional upstream digests, and caveats.
type ActionEngineProvenance struct {
	HouseholdStateDigest  string   `json:"householdStateDigest"`
	AsOf                  string   `json:"asOf"`
	AssumptionsDigest     string   `json:"assumptionsDigest,omitempty"`
	ForecastReceiptDigest string   `json:"forecastReceiptDigest,omitempty"`
	Caveats               []string `json:"caveats"`
}

// UnmarshalJSON strictly decodes and validates ActionEngineProvenance.
func (p *ActionEngineProvenance) UnmarshalJSON(raw []byte) error {
	var wire struct {
		HouseholdStateDigest  string          `json:"householdStateDigest"`
		AsOf                  string          `json:"asOf"`
		AssumptionsDigest     *string         `json:"assumptionsDigest,omitempty"`
		ForecastReceiptDigest *string         `json:"forecastReceiptDigest,omitempty"`
		Caveats               json.RawMessage `json:"caveats,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	assumptionsDigest, err := decodeStrategyOptionalString("assumptionsDigest", wire.AssumptionsDigest)
	if err != nil {
		return err
	}
	forecastDigest, err := decodeStrategyOptionalString("forecastReceiptDigest", wire.ForecastReceiptDigest)
	if err != nil {
		return err
	}
	var caveats []string
	if len(wire.Caveats) > 0 {
		caveats, err = decodeStrictStringSlice(wire.Caveats)
		if err != nil {
			return contractjson.At("caveats", err)
		}
	}
	decoded := ActionEngineProvenance{
		HouseholdStateDigest:  wire.HouseholdStateDigest,
		AsOf:                  wire.AsOf,
		AssumptionsDigest:     assumptionsDigest,
		ForecastReceiptDigest: forecastDigest,
		Caveats:               caveats,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*p = canon
	return nil
}

// Validate checks ActionEngineProvenance invariants without mutating p.
func (p ActionEngineProvenance) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of ActionEngineProvenance.
func (p ActionEngineProvenance) Canonical() (ActionEngineProvenance, error) {
	if err := ValidateDocumentSHA256(p.HouseholdStateDigest); err != nil {
		return ActionEngineProvenance{}, contractjson.At("householdStateDigest", fmt.Errorf("householdStateDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
	}
	if err := validateStrategyCivilDate(p.AsOf); err != nil {
		return ActionEngineProvenance{}, contractjson.At("asOf", err)
	}
	if err := validateStrategyOptionalDigest("assumptionsDigest", p.AssumptionsDigest); err != nil {
		return ActionEngineProvenance{}, err
	}
	if err := validateStrategyOptionalDigest("forecastReceiptDigest", p.ForecastReceiptDigest); err != nil {
		return ActionEngineProvenance{}, err
	}
	caveats, err := canonicalizeStrategyStringSlice("caveats", p.Caveats, StrategyMaxCaveatBytes)
	if err != nil {
		return ActionEngineProvenance{}, err
	}
	return ActionEngineProvenance{
		HouseholdStateDigest:  p.HouseholdStateDigest,
		AsOf:                  p.AsOf,
		AssumptionsDigest:     p.AssumptionsDigest,
		ForecastReceiptDigest: p.ForecastReceiptDigest,
		Caveats:               caveats,
	}, nil
}

// CandidateFinancialAction is the canonical CandidateFinancialAction/v1 wire
// contract representing one atomic cross-domain financial action encoded
// purely via generic plain-data effects (resourceEffects, bucketEffects,
// taxEffects, portfolioEffects). Kind is descriptive metadata only and never
// alters constraint evaluation (INV-0009-01).
type CandidateFinancialAction struct {
	ID                    string                  `json:"id"`
	Kind                  string                  `json:"kind,omitempty"`
	SourceOp              string                  `json:"sourceOp"`
	SourceItemID          string                  `json:"sourceItemId,omitempty"`
	Title                 string                  `json:"title"`
	Summary               string                  `json:"summary"`
	AffectedAccounts      []string                `json:"affectedAccounts"`
	AffectedEntities      []string                `json:"affectedEntities"`
	ResourceEffects       []ActionResourceEffect  `json:"resourceEffects"`
	BucketEffects         []ActionBucketEffect    `json:"bucketEffects"`
	TaxEffects            *ActionTaxEffects       `json:"taxEffects,omitempty"`
	PortfolioEffects      []ActionPortfolioDelta  `json:"portfolioEffects,omitempty"`
	CashFlowImpact        ActionCashFlowImpact    `json:"cashFlowImpact"`
	Horizon               ActionHorizon           `json:"horizon"`
	ExpectedNetWorthDelta Balance                 `json:"expectedNetWorthDelta"`
	GoalIDs               []string                `json:"goalIds"`
	EvidenceRefs          []string                `json:"evidenceRefs"`
	DependsOn             []string                `json:"dependsOn"`
	IncompatibleWith      []string                `json:"incompatibleWith"`
	Authorization         ActionAuthorizationSpec `json:"authorization"`
	Provenance            ActionEngineProvenance  `json:"provenance"`
}

// UnmarshalJSON strictly decodes and canonicalizes CandidateFinancialAction/v1,
// rejecting unknown fields, duplicate keys, null elements, secret material,
// control characters, non-positive effect amounts, invalid IDs, and malformed
// dates with RFC 6901 JSON Pointer errors.
func (a *CandidateFinancialAction) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                    string                  `json:"id"`
		Kind                  *string                 `json:"kind,omitempty"`
		SourceOp              string                  `json:"sourceOp"`
		SourceItemID          *string                 `json:"sourceItemId,omitempty"`
		Title                 string                  `json:"title"`
		Summary               string                  `json:"summary"`
		AffectedAccounts      json.RawMessage         `json:"affectedAccounts,omitempty"`
		AffectedEntities      json.RawMessage         `json:"affectedEntities,omitempty"`
		ResourceEffects       json.RawMessage         `json:"resourceEffects,omitempty"`
		BucketEffects         json.RawMessage         `json:"bucketEffects,omitempty"`
		TaxEffects            *ActionTaxEffects       `json:"taxEffects,omitempty"`
		PortfolioEffects      json.RawMessage         `json:"portfolioEffects,omitempty"`
		CashFlowImpact        *ActionCashFlowImpact   `json:"cashFlowImpact,omitempty"`
		Horizon               ActionHorizon           `json:"horizon"`
		ExpectedNetWorthDelta *Balance                `json:"expectedNetWorthDelta,omitempty"`
		GoalIDs               json.RawMessage         `json:"goalIds,omitempty"`
		EvidenceRefs          json.RawMessage         `json:"evidenceRefs,omitempty"`
		DependsOn             json.RawMessage         `json:"dependsOn,omitempty"`
		IncompatibleWith      json.RawMessage         `json:"incompatibleWith,omitempty"`
		Authorization         ActionAuthorizationSpec `json:"authorization"`
		Provenance            ActionEngineProvenance  `json:"provenance"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	kind, err := decodeStrategyOptionalString("kind", wire.Kind)
	if err != nil {
		return err
	}
	sourceItemID, err := decodeStrategyOptionalString("sourceItemId", wire.SourceItemID)
	if err != nil {
		return err
	}
	affectedAccounts, err := decodeStrictStringSlice(wire.AffectedAccounts)
	if err != nil {
		return contractjson.At("affectedAccounts", err)
	}
	affectedEntities, err := decodeStrictStringSlice(wire.AffectedEntities)
	if err != nil {
		return contractjson.At("affectedEntities", err)
	}
	resourceEffects, err := decodeStrategyStructSlice[ActionResourceEffect](wire.ResourceEffects)
	if err != nil {
		return contractjson.At("resourceEffects", err)
	}
	bucketEffects, err := decodeStrategyStructSlice[ActionBucketEffect](wire.BucketEffects)
	if err != nil {
		return contractjson.At("bucketEffects", err)
	}
	portfolioEffects, err := decodeStrategyStructSlice[ActionPortfolioDelta](wire.PortfolioEffects)
	if err != nil {
		return contractjson.At("portfolioEffects", err)
	}
	goalIDs, err := decodeStrictStringSlice(wire.GoalIDs)
	if err != nil {
		return contractjson.At("goalIds", err)
	}
	evidenceRefs, err := decodeStrictStringSlice(wire.EvidenceRefs)
	if err != nil {
		return contractjson.At("evidenceRefs", err)
	}
	dependsOn, err := decodeStrictStringSlice(wire.DependsOn)
	if err != nil {
		return contractjson.At("dependsOn", err)
	}
	incompatibleWith, err := decodeStrictStringSlice(wire.IncompatibleWith)
	if err != nil {
		return contractjson.At("incompatibleWith", err)
	}
	var cashFlow ActionCashFlowImpact
	if wire.CashFlowImpact != nil {
		cashFlow = *wire.CashFlowImpact
	}
	var expectedNW Balance
	if wire.ExpectedNetWorthDelta != nil {
		expectedNW = *wire.ExpectedNetWorthDelta
	}

	decoded := CandidateFinancialAction{
		ID:                    wire.ID,
		Kind:                  kind,
		SourceOp:              wire.SourceOp,
		SourceItemID:          sourceItemID,
		Title:                 wire.Title,
		Summary:               wire.Summary,
		AffectedAccounts:      affectedAccounts,
		AffectedEntities:      affectedEntities,
		ResourceEffects:       resourceEffects,
		BucketEffects:         bucketEffects,
		TaxEffects:            wire.TaxEffects,
		PortfolioEffects:      portfolioEffects,
		CashFlowImpact:        cashFlow,
		Horizon:               wire.Horizon,
		ExpectedNetWorthDelta: expectedNW,
		GoalIDs:               goalIDs,
		EvidenceRefs:          evidenceRefs,
		DependsOn:             dependsOn,
		IncompatibleWith:      incompatibleWith,
		Authorization:         wire.Authorization,
		Provenance:            wire.Provenance,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*a = canon
	return nil
}

// Validate checks CandidateFinancialAction/v1 invariants without mutating a.
func (a CandidateFinancialAction) Validate() error {
	_, err := a.Canonical()
	return err
}

// Canonical validates a and returns a deep-cloned copy with deterministically
// sorted and deduplicated slices.
func (a CandidateFinancialAction) Canonical() (CandidateFinancialAction, error) {
	if err := ValidateStrategyID(a.ID); err != nil {
		return CandidateFinancialAction{}, contractjson.At("id", err)
	}
	if err := ValidateStrategyKind(a.Kind); err != nil {
		return CandidateFinancialAction{}, contractjson.At("kind", err)
	}
	if a.SourceOp == "" || ValidateStrategyKind(a.SourceOp) != nil {
		return CandidateFinancialAction{}, contractjson.At("sourceOp", fmt.Errorf("sourceOp must be 1..%d ASCII characters matching ^[a-z0-9][a-z0-9._-]{0,63}$", StrategyMaxIDBytes))
	}
	sourceItemID, err := validateStrategyTextField("sourceItemId", a.SourceItemID, false, StrategyMaxRefBytes)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	title, err := validateStrategyTextField("title", a.Title, true, StrategyMaxTitleBytes)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	summary, err := validateStrategyTextField("summary", a.Summary, true, StrategyMaxSummaryBytes)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	affectedAccounts, err := canonicalizeStrategySortedIDs("affectedAccounts", a.AffectedAccounts)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	affectedEntities, err := canonicalizeStrategySortedIDs("affectedEntities", a.AffectedEntities)
	if err != nil {
		return CandidateFinancialAction{}, err
	}

	resEffects := make([]ActionResourceEffect, len(a.ResourceEffects))
	for i, eff := range a.ResourceEffects {
		canonEff, err := eff.Canonical()
		if err != nil {
			return CandidateFinancialAction{}, contractjson.At("resourceEffects", contractjson.At(strconv.Itoa(i), err))
		}
		resEffects[i] = canonEff
	}
	slices.SortFunc(resEffects, compareActionResourceEffects)

	bucketEffects := make([]ActionBucketEffect, len(a.BucketEffects))
	for i, eff := range a.BucketEffects {
		canonEff, err := eff.Canonical()
		if err != nil {
			return CandidateFinancialAction{}, contractjson.At("bucketEffects", contractjson.At(strconv.Itoa(i), err))
		}
		bucketEffects[i] = canonEff
	}
	slices.SortFunc(bucketEffects, compareActionBucketEffects)

	var taxEffects *ActionTaxEffects
	if a.TaxEffects != nil {
		canonTax, err := a.TaxEffects.Canonical()
		if err != nil {
			return CandidateFinancialAction{}, contractjson.At("taxEffects", err)
		}
		taxEffects = &canonTax
	}

	var portfolioEffects []ActionPortfolioDelta
	if len(a.PortfolioEffects) > 0 {
		portfolioEffects = make([]ActionPortfolioDelta, len(a.PortfolioEffects))
		for i, eff := range a.PortfolioEffects {
			canonEff, err := eff.Canonical()
			if err != nil {
				return CandidateFinancialAction{}, contractjson.At("portfolioEffects", contractjson.At(strconv.Itoa(i), err))
			}
			portfolioEffects[i] = canonEff
		}
		slices.SortFunc(portfolioEffects, compareActionPortfolioDeltas)
	}

	horizon, err := a.Horizon.Canonical()
	if err != nil {
		return CandidateFinancialAction{}, contractjson.At("horizon", err)
	}
	goalIDs, err := canonicalizeStrategySortedIDs("goalIds", a.GoalIDs)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	evidenceRefs, err := canonicalizeStrategySortedIDs("evidenceRefs", a.EvidenceRefs)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	dependsOn, err := canonicalizeStrategySortedIDs("dependsOn", a.DependsOn)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	for i, dep := range dependsOn {
		if dep == a.ID {
			return CandidateFinancialAction{}, contractjson.At("dependsOn", contractjson.At(strconv.Itoa(i), fmt.Errorf("action %q cannot depend on itself", a.ID)))
		}
	}
	incompatibleWith, err := canonicalizeStrategySortedIDs("incompatibleWith", a.IncompatibleWith)
	if err != nil {
		return CandidateFinancialAction{}, err
	}
	for i, inc := range incompatibleWith {
		if inc == a.ID {
			return CandidateFinancialAction{}, contractjson.At("incompatibleWith", contractjson.At(strconv.Itoa(i), fmt.Errorf("action %q cannot be incompatible with itself", a.ID)))
		}
		if slices.Contains(dependsOn, inc) {
			return CandidateFinancialAction{}, contractjson.At("incompatibleWith", contractjson.At(strconv.Itoa(i), fmt.Errorf("action %q cannot both depend on and be incompatible with %q", a.ID, inc)))
		}
	}

	auth, err := a.Authorization.Canonical()
	if err != nil {
		return CandidateFinancialAction{}, contractjson.At("authorization", err)
	}
	prov, err := a.Provenance.Canonical()
	if err != nil {
		return CandidateFinancialAction{}, contractjson.At("provenance", err)
	}

	return CandidateFinancialAction{
		ID:                    a.ID,
		Kind:                  a.Kind,
		SourceOp:              a.SourceOp,
		SourceItemID:          sourceItemID,
		Title:                 title,
		Summary:               summary,
		AffectedAccounts:      affectedAccounts,
		AffectedEntities:      affectedEntities,
		ResourceEffects:       resEffects,
		BucketEffects:         bucketEffects,
		TaxEffects:            taxEffects,
		PortfolioEffects:      portfolioEffects,
		CashFlowImpact:        a.CashFlowImpact,
		Horizon:               horizon,
		ExpectedNetWorthDelta: a.ExpectedNetWorthDelta,
		GoalIDs:               goalIDs,
		EvidenceRefs:          evidenceRefs,
		DependsOn:             dependsOn,
		IncompatibleWith:      incompatibleWith,
		Authorization:         auth,
		Provenance:            prov,
	}, nil
}

// AreActionsIncompatible reports whether actions a and b are mutually
// exclusive under symmetric incompatibility semantics (if either a lists b or
// b lists a in IncompatibleWith).
func AreActionsIncompatible(a, b CandidateFinancialAction) bool {
	if a.ID == "" || b.ID == "" || a.ID == b.ID {
		return false
	}
	return slices.Contains(a.IncompatibleWith, b.ID) || slices.Contains(b.IncompatibleWith, a.ID)
}

// ValidateCandidateActionCatalog validates a slice of CandidateFinancialAction
// entries, enforcing unique IDs, acyclic dependsOn graphs, and symmetric
// incompatibleWith consistency (rejecting contradictions where an action
// depends on an action with which it is symmetrically incompatible). Returns a
// canonicalized copy sorted by ID ascending with symmetrized in-catalog
// incompatibleWith links.
func ValidateCandidateActionCatalog(actions []CandidateFinancialAction) ([]CandidateFinancialAction, error) {
	if len(actions) > StrategyMaxActionsPerRequest {
		return nil, contractjson.Invalid(fmt.Errorf("actions exceeds maximum of %d entries", StrategyMaxActionsPerRequest))
	}
	canon := make([]CandidateFinancialAction, len(actions))
	indexByID := make(map[string]int, len(actions))
	origIndexByID := make(map[string]int, len(actions))
	for i, act := range actions {
		c, err := act.Canonical()
		if err != nil {
			return nil, contractjson.At(strconv.Itoa(i), err)
		}
		if _, dup := indexByID[c.ID]; dup {
			return nil, contractjson.At(strconv.Itoa(i), contractjson.At("id", fmt.Errorf("duplicate action id %q", c.ID)))
		}
		canon[i] = c
		indexByID[c.ID] = i
		origIndexByID[c.ID] = i
	}

	// Symmetrize in-catalog incompatibleWith relationships and reject any
	// direct dependency vs symmetric-incompatibility contradiction.
	for i := range canon {
		a := canon[i]
		for _, otherID := range a.IncompatibleWith {
			j, ok := indexByID[otherID]
			if !ok {
				continue
			}
			if !slices.Contains(canon[j].IncompatibleWith, a.ID) {
				canon[j].IncompatibleWith = append(canon[j].IncompatibleWith, a.ID)
				slices.Sort(canon[j].IncompatibleWith)
			}
		}
	}
	for i := range canon {
		a := canon[i]
		for _, depID := range a.DependsOn {
			if slices.Contains(a.IncompatibleWith, depID) {
				return nil, contractjson.At(strconv.Itoa(origIndexByID[a.ID]), contractjson.At("dependsOn", fmt.Errorf("action %q depends on %q which is symmetrically incompatible with it", a.ID, depID)))
			}
		}
	}

	// Deterministic 3-color DFS cycle detection across dependsOn edges.
	const (
		visitUnvisited = 0
		visitVisiting  = 1
		visitVisited   = 2
	)
	state := make(map[string]int, len(canon))
	sortedIDs := make([]string, len(canon))
	for i, a := range canon {
		sortedIDs[i] = a.ID
	}
	slices.Sort(sortedIDs)

	var dfs func(id string) error
	dfs = func(id string) error {
		state[id] = visitVisiting
		act := canon[indexByID[id]]
		for _, dep := range act.DependsOn {
			if _, ok := indexByID[dep]; !ok {
				continue
			}
			switch state[dep] {
			case visitVisiting:
				return contractjson.At(strconv.Itoa(origIndexByID[id]), contractjson.At("dependsOn", fmt.Errorf("action dependency cycle involving %q and %q", id, dep)))
			case visitUnvisited:
				if err := dfs(dep); err != nil {
					return err
				}
			}
		}
		state[id] = visitVisited
		return nil
	}
	for _, id := range sortedIDs {
		if state[id] == visitUnvisited {
			if err := dfs(id); err != nil {
				return nil, err
			}
		}
	}

	slices.SortFunc(canon, func(a, b CandidateFinancialAction) int {
		return cmp.Compare(a.ID, b.ID)
	})
	return slices.Clip(canon), nil
}

// StrategyResourceLimit defines a plain-data caller resource cap (optionally
// time-bounded by inclusive [StartDate, EndDate]) enforced independently in
// the generic resource ledger.
type StrategyResourceLimit struct {
	ResourceRef string               `json:"resourceRef"`
	MaxDebit    USD                  `json:"maxDebit"`
	Timing      StrategyEffectTiming `json:"timing"`
	StartDate   string               `json:"startDate,omitempty"`
	EndDate     string               `json:"endDate,omitempty"`
	Description string               `json:"description,omitempty"`
}

// UnmarshalJSON strictly decodes and validates StrategyResourceLimit.
func (l *StrategyResourceLimit) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ResourceRef string               `json:"resourceRef"`
		MaxDebit    USD                  `json:"maxDebit"`
		Timing      StrategyEffectTiming `json:"timing"`
		StartDate   *string              `json:"startDate,omitempty"`
		EndDate     *string              `json:"endDate,omitempty"`
		Description *string              `json:"description,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	startDate, err := decodeStrategyOptionalString("startDate", wire.StartDate)
	if err != nil {
		return err
	}
	endDate, err := decodeStrategyOptionalString("endDate", wire.EndDate)
	if err != nil {
		return err
	}
	desc, err := decodeStrategyOptionalString("description", wire.Description)
	if err != nil {
		return err
	}
	decoded := StrategyResourceLimit{
		ResourceRef: wire.ResourceRef,
		MaxDebit:    wire.MaxDebit,
		Timing:      wire.Timing,
		StartDate:   startDate,
		EndDate:     endDate,
		Description: desc,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*l = canon
	return nil
}

// Validate checks StrategyResourceLimit invariants without mutating l.
func (l StrategyResourceLimit) Validate() error {
	_, err := l.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of StrategyResourceLimit.
func (l StrategyResourceLimit) Canonical() (StrategyResourceLimit, error) {
	if err := ValidateStrategyRef(l.ResourceRef); err != nil {
		return StrategyResourceLimit{}, contractjson.At("resourceRef", err)
	}
	if l.MaxDebit.Cents() < 0 {
		return StrategyResourceLimit{}, contractjson.At("maxDebit", errors.New("maxDebit must be nonnegative"))
	}
	if !l.Timing.IsValid() {
		return StrategyResourceLimit{}, contractjson.At("timing", errors.New("timing must be upfront or monthly"))
	}
	if l.StartDate != "" {
		if err := validateStrategyCivilDate(l.StartDate); err != nil {
			return StrategyResourceLimit{}, contractjson.At("startDate", err)
		}
	}
	if l.EndDate != "" {
		if err := validateStrategyCivilDate(l.EndDate); err != nil {
			return StrategyResourceLimit{}, contractjson.At("endDate", err)
		}
		if l.StartDate != "" && l.EndDate < l.StartDate {
			return StrategyResourceLimit{}, contractjson.At("endDate", errors.New("endDate must be on or after startDate"))
		}
	}
	desc, err := validateStrategyTextField("description", l.Description, false, StrategyMaxSummaryBytes)
	if err != nil {
		return StrategyResourceLimit{}, err
	}
	return StrategyResourceLimit{
		ResourceRef: l.ResourceRef,
		MaxDebit:    l.MaxDebit,
		Timing:      l.Timing,
		StartDate:   l.StartDate,
		EndDate:     l.EndDate,
		Description: desc,
	}, nil
}

// StrategyBucketLimit defines a plain-data caller bucket cap (optionally
// time-bounded by inclusive [StartDate, EndDate]) enforced independently
// alongside statutory limits.
type StrategyBucketLimit struct {
	BucketRef   string `json:"bucketRef"`
	TaxYear     int    `json:"taxYear"`
	MaxTotal    USD    `json:"maxTotal"`
	YTDUsed     *USD   `json:"ytdUsed,omitempty"`
	StartDate   string `json:"startDate,omitempty"`
	EndDate     string `json:"endDate,omitempty"`
	Description string `json:"description,omitempty"`
}

// UnmarshalJSON strictly decodes and validates StrategyBucketLimit.
func (l *StrategyBucketLimit) UnmarshalJSON(raw []byte) error {
	var wire struct {
		BucketRef   string  `json:"bucketRef"`
		TaxYear     int     `json:"taxYear"`
		MaxTotal    USD     `json:"maxTotal"`
		YTDUsed     *USD    `json:"ytdUsed,omitempty"`
		StartDate   *string `json:"startDate,omitempty"`
		EndDate     *string `json:"endDate,omitempty"`
		Description *string `json:"description,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	startDate, err := decodeStrategyOptionalString("startDate", wire.StartDate)
	if err != nil {
		return err
	}
	endDate, err := decodeStrategyOptionalString("endDate", wire.EndDate)
	if err != nil {
		return err
	}
	desc, err := decodeStrategyOptionalString("description", wire.Description)
	if err != nil {
		return err
	}
	decoded := StrategyBucketLimit{
		BucketRef:   wire.BucketRef,
		TaxYear:     wire.TaxYear,
		MaxTotal:    wire.MaxTotal,
		YTDUsed:     wire.YTDUsed,
		StartDate:   startDate,
		EndDate:     endDate,
		Description: desc,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*l = canon
	return nil
}

// Validate checks StrategyBucketLimit invariants without mutating l.
func (l StrategyBucketLimit) Validate() error {
	_, err := l.Canonical()
	return err
}

// Canonical validates and returns a canonical copy of StrategyBucketLimit.
func (l StrategyBucketLimit) Canonical() (StrategyBucketLimit, error) {
	if err := ValidateStrategyRef(l.BucketRef); err != nil {
		return StrategyBucketLimit{}, contractjson.At("bucketRef", err)
	}
	if err := validateStrategyTaxYear(l.TaxYear); err != nil {
		return StrategyBucketLimit{}, contractjson.At("taxYear", err)
	}
	if l.MaxTotal.Cents() < 0 {
		return StrategyBucketLimit{}, contractjson.At("maxTotal", errors.New("maxTotal must be nonnegative"))
	}
	var ytdCopy *USD
	if l.YTDUsed != nil {
		if l.YTDUsed.Cents() < 0 {
			return StrategyBucketLimit{}, contractjson.At("ytdUsed", errors.New("ytdUsed must be nonnegative"))
		}
		cp := *l.YTDUsed
		ytdCopy = &cp
	}
	if l.StartDate != "" {
		if err := validateStrategyCivilDate(l.StartDate); err != nil {
			return StrategyBucketLimit{}, contractjson.At("startDate", err)
		}
	}
	if l.EndDate != "" {
		if err := validateStrategyCivilDate(l.EndDate); err != nil {
			return StrategyBucketLimit{}, contractjson.At("endDate", err)
		}
		if l.StartDate != "" && l.EndDate < l.StartDate {
			return StrategyBucketLimit{}, contractjson.At("endDate", errors.New("endDate must be on or after startDate"))
		}
	}
	desc, err := validateStrategyTextField("description", l.Description, false, StrategyMaxSummaryBytes)
	if err != nil {
		return StrategyBucketLimit{}, err
	}
	return StrategyBucketLimit{
		BucketRef:   l.BucketRef,
		TaxYear:     l.TaxYear,
		MaxTotal:    l.MaxTotal,
		YTDUsed:     ytdCopy,
		StartDate:   l.StartDate,
		EndDate:     l.EndDate,
		Description: desc,
	}, nil
}

// StrategyYTDBucketInput supplies caller-declared year-to-date bucket usage.
// EmployerYTD is *USD so known $0.00 is explicitly preserved vs omitted/unknown
// nil (required by INV-0009-03 for HSA and 401(k) §415(c) fail-closed checks).
type StrategyYTDBucketInput struct {
	BucketRef           string `json:"bucketRef"`
	TaxYear             int    `json:"taxYear"`
	StatutoryRuleID     string `json:"statutoryRuleId,omitempty"`
	SubjectEntityID     string `json:"subjectEntityId,omitempty"`
	BeneficiaryEntityID string `json:"beneficiaryEntityId,omitempty"`
	EmployeeYTD         USD    `json:"employeeYtd"`
	EmployerYTD         *USD   `json:"employerYtd,omitempty"`
	PriorEmployerYTD    USD    `json:"priorEmployerYtd,omitempty"`
}

// UnmarshalJSON strictly decodes and validates StrategyYTDBucketInput.
func (y *StrategyYTDBucketInput) UnmarshalJSON(raw []byte) error {
	var wire struct {
		BucketRef           string  `json:"bucketRef"`
		TaxYear             int     `json:"taxYear"`
		StatutoryRuleID     *string `json:"statutoryRuleId,omitempty"`
		SubjectEntityID     *string `json:"subjectEntityId,omitempty"`
		BeneficiaryEntityID *string `json:"beneficiaryEntityId,omitempty"`
		EmployeeYTD         USD     `json:"employeeYtd"`
		EmployerYTD         *USD    `json:"employerYtd,omitempty"`
		PriorEmployerYTD    *USD    `json:"priorEmployerYtd,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	ruleID, err := decodeStrategyOptionalString("statutoryRuleId", wire.StatutoryRuleID)
	if err != nil {
		return err
	}
	subjectID, err := decodeStrategyOptionalString("subjectEntityId", wire.SubjectEntityID)
	if err != nil {
		return err
	}
	beneficiaryID, err := decodeStrategyOptionalString("beneficiaryEntityId", wire.BeneficiaryEntityID)
	if err != nil {
		return err
	}
	var priorEmployer USD
	if wire.PriorEmployerYTD != nil {
		priorEmployer = *wire.PriorEmployerYTD
	}
	decoded := StrategyYTDBucketInput{
		BucketRef:           wire.BucketRef,
		TaxYear:             wire.TaxYear,
		StatutoryRuleID:     ruleID,
		SubjectEntityID:     subjectID,
		BeneficiaryEntityID: beneficiaryID,
		EmployeeYTD:         wire.EmployeeYTD,
		EmployerYTD:         wire.EmployerYTD,
		PriorEmployerYTD:    priorEmployer,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*y = canon
	return nil
}

// Validate checks StrategyYTDBucketInput invariants without mutating y.
func (y StrategyYTDBucketInput) Validate() error {
	_, err := y.Canonical()
	return err
}

// Canonical validates and returns a deep-cloned copy of StrategyYTDBucketInput.
func (y StrategyYTDBucketInput) Canonical() (StrategyYTDBucketInput, error) {
	if err := ValidateStrategyRef(y.BucketRef); err != nil {
		return StrategyYTDBucketInput{}, contractjson.At("bucketRef", err)
	}
	if err := validateStrategyTaxYear(y.TaxYear); err != nil {
		return StrategyYTDBucketInput{}, contractjson.At("taxYear", err)
	}
	if y.StatutoryRuleID != "" && !IsValidStatutoryRuleID(y.StatutoryRuleID) {
		return StrategyYTDBucketInput{}, contractjson.At("statutoryRuleId", fmt.Errorf("unsupported statutoryRuleId %q", y.StatutoryRuleID))
	}
	if y.SubjectEntityID != "" {
		if err := ValidateStrategyID(y.SubjectEntityID); err != nil {
			return StrategyYTDBucketInput{}, contractjson.At("subjectEntityId", err)
		}
	}
	if y.BeneficiaryEntityID != "" {
		if err := ValidateStrategyID(y.BeneficiaryEntityID); err != nil {
			return StrategyYTDBucketInput{}, contractjson.At("beneficiaryEntityId", err)
		}
	}
	if y.EmployeeYTD.Cents() < 0 {
		return StrategyYTDBucketInput{}, contractjson.At("employeeYtd", errors.New("employeeYtd must be nonnegative"))
	}
	var employerCopy *USD
	if y.EmployerYTD != nil {
		if y.EmployerYTD.Cents() < 0 {
			return StrategyYTDBucketInput{}, contractjson.At("employerYtd", errors.New("employerYtd must be nonnegative"))
		}
		cp := *y.EmployerYTD
		employerCopy = &cp
	}
	if y.PriorEmployerYTD.Cents() < 0 {
		return StrategyYTDBucketInput{}, contractjson.At("priorEmployerYtd", errors.New("priorEmployerYtd must be nonnegative"))
	}
	return StrategyYTDBucketInput{
		BucketRef:           y.BucketRef,
		TaxYear:             y.TaxYear,
		StatutoryRuleID:     y.StatutoryRuleID,
		SubjectEntityID:     y.SubjectEntityID,
		BeneficiaryEntityID: y.BeneficiaryEntityID,
		EmployeeYTD:         y.EmployeeYTD,
		EmployerYTD:         employerCopy,
		PriorEmployerYTD:    y.PriorEmployerYTD,
	}, nil
}

// CompositeStrategy is the canonical CompositeStrategy/v1 wire contract
// defining an all-or-nothing bundle of CandidateFinancialAction IDs evaluated
// jointly against shared household constraints.
type CompositeStrategy struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Description   string   `json:"description,omitempty"`
	ActionIDs     []string `json:"actionIds"`
	PriorityOrder []string `json:"priorityOrder,omitempty"`
}

// UnmarshalJSON strictly decodes and validates CompositeStrategy/v1.
func (s *CompositeStrategy) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID            string          `json:"id"`
		Name          string          `json:"name"`
		Description   *string         `json:"description,omitempty"`
		ActionIDs     json.RawMessage `json:"actionIds"`
		PriorityOrder json.RawMessage `json:"priorityOrder,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	desc, err := decodeStrategyOptionalString("description", wire.Description)
	if err != nil {
		return err
	}
	actionIDs, err := decodeStrictStringSlice(wire.ActionIDs)
	if err != nil {
		return contractjson.At("actionIds", err)
	}
	var priorityOrder []string
	if len(wire.PriorityOrder) > 0 {
		priorityOrder, err = decodeStrictStringSlice(wire.PriorityOrder)
		if err != nil {
			return contractjson.At("priorityOrder", err)
		}
	}
	decoded := CompositeStrategy{
		ID:            wire.ID,
		Name:          wire.Name,
		Description:   desc,
		ActionIDs:     actionIDs,
		PriorityOrder: priorityOrder,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*s = canon
	return nil
}

// Validate checks CompositeStrategy/v1 invariants without mutating s.
func (s CompositeStrategy) Validate() error {
	_, err := s.Canonical()
	return err
}

// Canonical validates and returns a deep-cloned copy of CompositeStrategy/v1.
func (s CompositeStrategy) Canonical() (CompositeStrategy, error) {
	if err := ValidateStrategyID(s.ID); err != nil {
		return CompositeStrategy{}, contractjson.At("id", err)
	}
	name, err := validateStrategyTextField("name", s.Name, true, StrategyMaxTitleBytes)
	if err != nil {
		return CompositeStrategy{}, err
	}
	desc, err := validateStrategyTextField("description", s.Description, false, StrategyMaxSummaryBytes)
	if err != nil {
		return CompositeStrategy{}, err
	}
	actionIDs, err := canonicalizeStrategyUniqueIDsPreservingOrder("actionIds", s.ActionIDs, StrategyMaxActionsPerStrategy)
	if err != nil {
		return CompositeStrategy{}, err
	}
	var priorityOrder []string
	if len(s.PriorityOrder) > 0 {
		priorityOrder, err = canonicalizeStrategyUniqueIDsPreservingOrder("priorityOrder", s.PriorityOrder, StrategyMaxActionsPerStrategy)
		if err != nil {
			return CompositeStrategy{}, err
		}
		for i, pid := range priorityOrder {
			if !slices.Contains(actionIDs, pid) {
				return CompositeStrategy{}, contractjson.At("priorityOrder", contractjson.At(strconv.Itoa(i), fmt.Errorf("priorityOrder id %q is not listed in actionIds", pid)))
			}
		}
	}
	return CompositeStrategy{
		ID:            s.ID,
		Name:          name,
		Description:   desc,
		ActionIDs:     actionIDs,
		PriorityOrder: priorityOrder,
	}, nil
}

// ExtractCandidateActionsRequest configures single-snapshot read-only
// extraction of CandidateFinancialAction/v1 items from OpportunityBrief and
// EvaluateGoalFeasibility.
type ExtractCandidateActionsRequest struct {
	AsOf                    string                       `json:"asOf"`
	Scenario                string                       `json:"scenario,omitempty"`
	BaselinePlanID          string                       `json:"baselinePlanId,omitempty"`
	CashHorizonThroughMonth string                       `json:"cashHorizonThroughMonth,omitempty"`
	AlertMaterialityUSD     *USD                         `json:"alertMaterialityUsd,omitempty"`
	CashCalendar            *CashCalendarBriefOptions    `json:"cashCalendar,omitempty"`
	RothConversion          *RothConversionBriefInput    `json:"rothConversion,omitempty"`
	DebtPayoff              *DebtPayoffBriefInput        `json:"debtPayoff,omitempty"`
	MortgageRefinance       *MortgageRefinanceBriefInput `json:"mortgageRefinance,omitempty"`
	RMD                     *RMDBriefInput               `json:"rmd,omitempty"`
	HouseholdRisk           *HouseholdRiskBriefInput     `json:"householdRisk,omitempty"`
	GoalFeasibility         *GoalFeasibilityBriefInput   `json:"goalFeasibility,omitempty"`
}

// UnmarshalJSON strictly decodes and validates ExtractCandidateActionsRequest.
func (r *ExtractCandidateActionsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                    string                       `json:"asOf"`
		Scenario                *string                      `json:"scenario,omitempty"`
		BaselinePlanID          *string                      `json:"baselinePlanId,omitempty"`
		CashHorizonThroughMonth *string                      `json:"cashHorizonThroughMonth,omitempty"`
		AlertMaterialityUSD     *USD                         `json:"alertMaterialityUsd,omitempty"`
		CashCalendar            *CashCalendarBriefOptions    `json:"cashCalendar,omitempty"`
		RothConversion          *RothConversionBriefInput    `json:"rothConversion,omitempty"`
		DebtPayoff              *DebtPayoffBriefInput        `json:"debtPayoff,omitempty"`
		MortgageRefinance       *MortgageRefinanceBriefInput `json:"mortgageRefinance,omitempty"`
		RMD                     *RMDBriefInput               `json:"rmd,omitempty"`
		HouseholdRisk           *HouseholdRiskBriefInput     `json:"householdRisk,omitempty"`
		GoalFeasibility         *GoalFeasibilityBriefInput   `json:"goalFeasibility,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	scenario, err := decodeStrategyOptionalString("scenario", wire.Scenario)
	if err != nil {
		return err
	}
	baselinePlanID, err := decodeStrategyOptionalString("baselinePlanId", wire.BaselinePlanID)
	if err != nil {
		return err
	}
	cashThrough, err := decodeStrategyOptionalString("cashHorizonThroughMonth", wire.CashHorizonThroughMonth)
	if err != nil {
		return err
	}
	decoded := ExtractCandidateActionsRequest{
		AsOf:                    wire.AsOf,
		Scenario:                scenario,
		BaselinePlanID:          baselinePlanID,
		CashHorizonThroughMonth: cashThrough,
		AlertMaterialityUSD:     wire.AlertMaterialityUSD,
		CashCalendar:            wire.CashCalendar,
		RothConversion:          wire.RothConversion,
		DebtPayoff:              wire.DebtPayoff,
		MortgageRefinance:       wire.MortgageRefinance,
		RMD:                     wire.RMD,
		HouseholdRisk:           wire.HouseholdRisk,
		GoalFeasibility:         wire.GoalFeasibility,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks ExtractCandidateActionsRequest invariants without mutating r.
func (r ExtractCandidateActionsRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates and returns a copy of ExtractCandidateActionsRequest.
func (r ExtractCandidateActionsRequest) Canonical() (ExtractCandidateActionsRequest, error) {
	if err := validateStrategyCivilDate(r.AsOf); err != nil {
		return ExtractCandidateActionsRequest{}, contractjson.At("asOf", err)
	}
	if r.Scenario != "" {
		if err := validScenarioID(r.Scenario); err != nil {
			return ExtractCandidateActionsRequest{}, contractjson.At("scenario", err)
		}
	}
	if r.BaselinePlanID != "" {
		if err := ValidateBaselinePlanID(r.BaselinePlanID); err != nil {
			return ExtractCandidateActionsRequest{}, contractjson.At("baselinePlanId", err)
		}
	}
	if r.CashHorizonThroughMonth != "" {
		if err := validateStrategyYearMonth(r.CashHorizonThroughMonth); err != nil {
			return ExtractCandidateActionsRequest{}, contractjson.At("cashHorizonThroughMonth", err)
		}
		if r.CashHorizonThroughMonth < r.AsOf[:7] {
			return ExtractCandidateActionsRequest{}, contractjson.At("cashHorizonThroughMonth", errors.New("cashHorizonThroughMonth must be on or after asOf month"))
		}
		if r.CashCalendar != nil && r.CashCalendar.ThroughMonth != "" && r.CashCalendar.ThroughMonth != r.CashHorizonThroughMonth {
			return ExtractCandidateActionsRequest{}, contractjson.At("cashHorizonThroughMonth", errors.New("cashHorizonThroughMonth conflicts with cashCalendar.throughMonth"))
		}
	}
	if r.AlertMaterialityUSD != nil && r.AlertMaterialityUSD.Cents() < 0 {
		return ExtractCandidateActionsRequest{}, contractjson.At("alertMaterialityUsd", errors.New("alertMaterialityUsd must be nonnegative"))
	}
	if r.BaselinePlanID != "" && r.GoalFeasibility != nil && r.GoalFeasibility.PlanID != "" && r.GoalFeasibility.PlanID != r.BaselinePlanID {
		return ExtractCandidateActionsRequest{}, contractjson.At("baselinePlanId", errors.New("baselinePlanId conflicts with goalFeasibility.planId"))
	}
	return r, nil
}

// ExtractCandidateActionsResult is the read-only deterministic output of
// (*Household).ExtractCandidateActions.
type ExtractCandidateActionsResult struct {
	AsOf                 string                      `json:"asOf"`
	HouseholdStateDigest string                      `json:"householdStateDigest"`
	Completeness         StrategyCompleteness        `json:"completeness"`
	Actions              []CandidateFinancialAction  `json:"actions"`
	SourceSections       []OpportunitySectionSummary `json:"sourceSections"`
	MissingInputs        []string                    `json:"missingInputs"`
	Diagnostics          []OpportunityDiagnostic     `json:"diagnostics"`
}

// -----------------------------------------------------------------------------
// Shared Constraint & Composite Strategy Evaluation DTOs (StrategyEvaluationResult/v1)
// Declared here so parallel Wave 2 constraint slices compile without file overlap.
// -----------------------------------------------------------------------------

// ConstraintViolation records one blocking violation or non-blocking warning
// emitted by a generic constraint evaluator.
type ConstraintViolation struct {
	Code            string                    `json:"code"`
	Severity        StrategyViolationSeverity `json:"severity"`
	Constraint      string                    `json:"constraint"`
	Message         string                    `json:"message"`
	ResourceRef     string                    `json:"resourceRef,omitempty"`
	BucketRef       string                    `json:"bucketRef,omitempty"`
	ActionIDs       []string                  `json:"actionIds,omitempty"`
	GoalIDs         []string                  `json:"goalIds,omitempty"`
	ExcessAmount    *USD                      `json:"excessAmount,omitempty"`
	LimitAmount     *USD                      `json:"limitAmount,omitempty"`
	RequestedAmount *USD                      `json:"requestedAmount,omitempty"`
}

// ResourceAllocationActionShare attributes one action's debit or credit share
// inside a ResourceAllocationEntry ledger.
type ResourceAllocationActionShare struct {
	ActionID  string                  `json:"actionId"`
	Direction StrategyEffectDirection `json:"direction"`
	Amount    USD                     `json:"amount"`
	Source    string                  `json:"source,omitempty"`
}

// ResourceAllocationEntry reports exact single-dollar conservation for one
// resourceRef + timing (+ optional caller date window).
type ResourceAllocationEntry struct {
	ResourceRef   string                          `json:"resourceRef"`
	Timing        StrategyEffectTiming            `json:"timing"`
	WindowStart   string                          `json:"windowStart,omitempty"`
	WindowEnd     string                          `json:"windowEnd,omitempty"`
	Available     Balance                         `json:"available"`
	TotalDebits   USD                             `json:"totalDebits"`
	TotalCredits  USD                             `json:"totalCredits"`
	NetAllocated  USD                             `json:"netAllocated"`
	Remaining     Balance                         `json:"remaining"`
	Overallocated bool                            `json:"overallocated"`
	Allocations   []ResourceAllocationActionShare `json:"allocations"`
}

// BucketLedgerEntry reports statutory or caller-defined contribution/exclusion
// bucket aggregation (YTD observed + declared + strategy actions).
type BucketLedgerEntry struct {
	BucketRef            string                  `json:"bucketRef"`
	TaxYear              int                     `json:"taxYear"`
	StatutoryRuleID      string                  `json:"statutoryRuleId,omitempty"`
	SubjectEntityID      string                  `json:"subjectEntityId,omitempty"`
	BeneficiaryEntityID  string                  `json:"beneficiaryEntityId,omitempty"`
	WindowStart          string                  `json:"windowStart,omitempty"`
	WindowEnd            string                  `json:"windowEnd,omitempty"`
	Limit                Balance                 `json:"limit"`
	YTDUsed              Balance                 `json:"ytdUsed"`
	StrategyAdded        USD                     `json:"strategyAdded"`
	ProjectedTotal       Balance                 `json:"projectedTotal"`
	RemainingHeadroom    Balance                 `json:"remainingHeadroom"`
	Exceeded             bool                    `json:"exceeded"`
	Completeness         StrategySubCompleteness `json:"completeness"`
	MissingInputs        []string                `json:"missingInputs,omitempty"`
	UnsupportedElections []string                `json:"unsupportedElections,omitempty"`
	ActionIDs            []string                `json:"actionIds"`
}

// TaxInteractionSummary reports non-additive federal ordinary income tax
// stacking, cash-tax debits by resource, fail-closed completeness gaps, and
// unconditionally excluded tax regimes.
type TaxInteractionSummary struct {
	TaxYear                           int                     `json:"taxYear,omitempty"`
	FilingStatus                      string                  `json:"filingStatus,omitempty"`
	FilingStatusSource                string                  `json:"filingStatusSource,omitempty"`
	TaxRulesVersion                   string                  `json:"taxRulesVersion,omitempty"`
	Completeness                      StrategySubCompleteness `json:"completeness"`
	BaselineTaxableOrdinaryIncome     Balance                 `json:"baselineTaxableOrdinaryIncome"`
	OrdinaryIncomeDeltaTotal          Balance                 `json:"ordinaryIncomeDeltaTotal"`
	PostStrategyTaxableOrdinaryIncome Balance                 `json:"postStrategyTaxableOrdinaryIncome"`
	LTCGDeltaTotal                    Balance                 `json:"ltcgDeltaTotal"`
	BaselineFederalOrdinaryTax        Balance                 `json:"baselineFederalOrdinaryTax"`
	PostStrategyFederalOrdinaryTax    Balance                 `json:"postStrategyFederalOrdinaryTax"`
	StandaloneTaxSum                  Balance                 `json:"standaloneTaxSum"`
	JointIncrementalTax               Balance                 `json:"jointIncrementalTax"`
	TaxInteractionDelta               Balance                 `json:"taxInteractionDelta"`
	CashTaxDebitsByResource           map[string]USD          `json:"cashTaxDebitsByResource,omitempty"`
	ExcludedTaxRegimes                []string                `json:"excludedTaxRegimes"`
	MissingInputs                     []string                `json:"missingInputs,omitempty"`
	UnsupportedElections              []string                `json:"unsupportedElections,omitempty"`
	Caveats                           []string                `json:"caveats,omitempty"`
}

// MandateComplianceDelta summarizes post-strategy compliance against active
// HouseholdMandate cash floor/target, single-stock cap, and allocation bands.
type MandateComplianceDelta struct {
	MandatePresent               bool                                 `json:"mandatePresent"`
	MandateRevision              Revision                             `json:"mandateRevision,omitempty"`
	Status                       string                               `json:"status"`
	CashReserveFloor             Balance                              `json:"cashReserveFloor"`
	CashReserveTarget            Balance                              `json:"cashReserveTarget"`
	ProjectedTroughCash          Balance                              `json:"projectedTroughCash"`
	BreachesCashFloor            bool                                 `json:"breachesCashFloor"`
	BelowCashTarget              bool                                 `json:"belowCashTarget"`
	MaxSingleStockBps            int                                  `json:"maxSingleStockBps,omitempty"`
	BreachesSingleStock          bool                                 `json:"breachesSingleStock"`
	BreachesAllocationBand       bool                                 `json:"breachesAllocationBand"`
	AllocationBandBreachSeverity StrategyAllocationBandBreachSeverity `json:"allocationBandBreachSeverity"`
	BreachedSymbols              []string                             `json:"breachedSymbols,omitempty"`
	BreachedAssetClasses         []string                             `json:"breachedAssetClasses,omitempty"`
	Diagnostics                  []string                             `json:"diagnostics,omitempty"`
}

// GoalImpactSummary reports one bound HouseholdGoal's pre- and post-strategy
// funding shortfall and priority-inversion diagnostics.
type GoalImpactSummary struct {
	GoalID             string                `json:"goalId"`
	Name               string                `json:"name,omitempty"`
	Priority           HouseholdGoalPriority `json:"priority,omitempty"`
	ShortfallBefore    Balance               `json:"shortfallBefore"`
	ShortfallAfter     Balance               `json:"shortfallAfter"`
	ShortfallReduction Balance               `json:"shortfallReduction"`
	FundedDelta        Balance               `json:"fundedDelta"`
	PriorityInversion  bool                  `json:"priorityInversion,omitempty"`
	ActionIDs          []string              `json:"actionIds"`
}

// StrategyCashFlowSummary summarizes aggregate upfront and recurring monthly
// cash flows for a composite strategy.
type StrategyCashFlowSummary struct {
	UpfrontCashDebit      USD     `json:"upfrontCashDebit"`
	UpfrontCashCredit     USD     `json:"upfrontCashCredit"`
	NetUpfrontCashOutflow USD     `json:"netUpfrontCashOutflow"`
	CashTaxOutflow        Balance `json:"cashTaxOutflow"`
	MonthlyOutflow        USD     `json:"monthlyOutflow"`
	MonthlyDelta          Balance `json:"monthlyDelta"`
	OneTimeDelta          Balance `json:"oneTimeDelta"`
}

// StrategyTradeoffDelta quantifies exact-cent and violation-count differences
// against either the do-nothing baseline or an alternative strategy.
type StrategyTradeoffDelta struct {
	UpfrontCashDelta            USD     `json:"upfrontCashDelta"`
	MonthlyCashFlowDelta        Balance `json:"monthlyCashFlowDelta"`
	NetWorthDelta               Balance `json:"netWorthDelta"`
	TotalGoalShortfallReduction Balance `json:"totalGoalShortfallReduction"`
	JointIncrementalTaxDelta    Balance `json:"jointIncrementalTaxDelta"`
	BlockingViolationDelta      int     `json:"blockingViolationDelta"`
	WarningDelta                int     `json:"warningDelta"`
	Summary                     string  `json:"summary,omitempty"`
}

// StrategyPairwiseTradeoff compares one strategy against another strategy in
// the same single-snapshot evaluation request.
type StrategyPairwiseTradeoff struct {
	OtherStrategyID string                `json:"otherStrategyId"`
	FeasibilityDiff string                `json:"feasibilityDiff"`
	Delta           StrategyTradeoffDelta `json:"delta"`
}

// StrategyBaselineSummary captures the starting household baseline shared by
// every strategy evaluated in one read-only snapshot.
type StrategyBaselineSummary struct {
	ObservedLiquidCash         Balance            `json:"observedLiquidCash"`
	TroughCash                 Balance            `json:"troughCash"`
	DeployableCash             Balance            `json:"deployableCash"`
	ReserveFloor               Balance            `json:"reserveFloor"`
	ReserveTarget              Balance            `json:"reserveTarget"`
	MonthlySavingsCapacity     Balance            `json:"monthlySavingsCapacity"`
	BaselineFederalOrdinaryTax Balance            `json:"baselineFederalOrdinaryTax"`
	MandatePresent             bool               `json:"mandatePresent"`
	MandateStatus              string             `json:"mandateStatus"`
	TotalGoalShortfall         Balance            `json:"totalGoalShortfall"`
	GoalShortfalls             map[string]Balance `json:"goalShortfalls,omitempty"`
	MissingInputs              []string           `json:"missingInputs"`
}

// StrategyEvaluation reports joint constraint feasibility, exact-cent ledgers,
// tax stacking, mandate compliance, goal impacts, tradeoffs, and optional
// opt-in C6 DecisionRecord draft for one CompositeStrategy.
type StrategyEvaluation struct {
	StrategyID                string                     `json:"strategyId"`
	StrategyName              string                     `json:"strategyName"`
	ActionIDs                 []string                   `json:"actionIds"`
	Rank                      int                        `json:"rank"`
	Feasible                  bool                       `json:"feasible"`
	Completeness              StrategyCompleteness       `json:"completeness"`
	Violations                []ConstraintViolation      `json:"violations"`
	Warnings                  []ConstraintViolation      `json:"warnings"`
	MissingInputs             []string                   `json:"missingInputs"`
	UnsupportedElections      []string                   `json:"unsupportedElections"`
	ResourceAllocations       []ResourceAllocationEntry  `json:"resourceAllocations"`
	BucketLedgers             []BucketLedgerEntry        `json:"bucketLedgers"`
	CashFlowSummary           StrategyCashFlowSummary    `json:"cashFlowSummary"`
	NetWorthImpact            Balance                    `json:"netWorthImpact"`
	TaxSummary                TaxInteractionSummary      `json:"taxSummary"`
	MandateCompliance         MandateComplianceDelta     `json:"mandateCompliance"`
	GoalImpacts               []GoalImpactSummary        `json:"goalImpacts"`
	AssumptionsAndUncertainty []string                   `json:"assumptionsAndUncertainty"`
	TradeoffsVsBaseline       StrategyTradeoffDelta      `json:"tradeoffsVsBaseline"`
	TradeoffsVsAlternatives   []StrategyPairwiseTradeoff `json:"tradeoffsVsAlternatives"`
	DecisionRecordDraft       *DecisionRecord            `json:"decisionRecordDraft,omitempty"`
}

// EvaluateCompositeStrategiesRequest configures a single-snapshot read-only
// joint evaluation of one or more CompositeStrategy bundles.
type EvaluateCompositeStrategiesRequest struct {
	AsOf                              string                               `json:"asOf"`
	BaselinePlanID                    string                               `json:"baselinePlanId,omitempty"`
	CashHorizonThroughMonth           string                               `json:"cashHorizonThroughMonth,omitempty"`
	AllocationBandBreachSeverity      StrategyAllocationBandBreachSeverity `json:"allocationBandBreachSeverity,omitempty"`
	FilingStatus                      string                               `json:"filingStatus,omitempty"`
	BaselineTaxableOrdinaryIncome     *USD                                 `json:"baselineTaxableOrdinaryIncome,omitempty"`
	TaxpayerBirthDates                map[string]string                    `json:"taxpayerBirthDates,omitempty"`
	PriorYearEmployerFICAWages        map[string]USD                       `json:"priorYearEmployerFICAWages,omitempty"`
	HSACoverageTier                   map[string]string                    `json:"hsaCoverageTier,omitempty"`
	YTDBuckets                        []StrategyYTDBucketInput             `json:"ytdBuckets,omitempty"`
	ResourceLimits                    []StrategyResourceLimit              `json:"resourceLimits,omitempty"`
	BucketLimits                      []StrategyBucketLimit                `json:"bucketLimits,omitempty"`
	RequiredTaxTreatments             []string                             `json:"requiredTaxTreatments,omitempty"`
	Actions                           []CandidateFinancialAction           `json:"actions"`
	Strategies                        []CompositeStrategy                  `json:"strategies"`
	IncludeBaselineOpportunityActions bool                                 `json:"includeBaselineOpportunityActions,omitempty"`
	IncludeDecisionDrafts             bool                                 `json:"includeDecisionDrafts,omitempty"`
}

// UnmarshalJSON strictly decodes and validates EvaluateCompositeStrategiesRequest.
func (r *EvaluateCompositeStrategiesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                              string          `json:"asOf"`
		BaselinePlanID                    *string         `json:"baselinePlanId,omitempty"`
		CashHorizonThroughMonth           *string         `json:"cashHorizonThroughMonth,omitempty"`
		AllocationBandBreachSeverity      *string         `json:"allocationBandBreachSeverity,omitempty"`
		FilingStatus                      *string         `json:"filingStatus,omitempty"`
		BaselineTaxableOrdinaryIncome     *USD            `json:"baselineTaxableOrdinaryIncome,omitempty"`
		TaxpayerBirthDates                json.RawMessage `json:"taxpayerBirthDates,omitempty"`
		PriorYearEmployerFICAWages        json.RawMessage `json:"priorYearEmployerFICAWages,omitempty"`
		HSACoverageTier                   json.RawMessage `json:"hsaCoverageTier,omitempty"`
		YTDBuckets                        json.RawMessage `json:"ytdBuckets,omitempty"`
		ResourceLimits                    json.RawMessage `json:"resourceLimits,omitempty"`
		BucketLimits                      json.RawMessage `json:"bucketLimits,omitempty"`
		RequiredTaxTreatments             json.RawMessage `json:"requiredTaxTreatments,omitempty"`
		Actions                           json.RawMessage `json:"actions,omitempty"`
		Strategies                        json.RawMessage `json:"strategies"`
		IncludeBaselineOpportunityActions *bool           `json:"includeBaselineOpportunityActions,omitempty"`
		IncludeDecisionDrafts             *bool           `json:"includeDecisionDrafts,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	baselinePlanID, err := decodeStrategyOptionalString("baselinePlanId", wire.BaselinePlanID)
	if err != nil {
		return err
	}
	cashThrough, err := decodeStrategyOptionalString("cashHorizonThroughMonth", wire.CashHorizonThroughMonth)
	if err != nil {
		return err
	}
	allocSeverityStr, err := decodeStrategyOptionalString("allocationBandBreachSeverity", wire.AllocationBandBreachSeverity)
	if err != nil {
		return err
	}
	filingStatus, err := decodeStrategyOptionalString("filingStatus", wire.FilingStatus)
	if err != nil {
		return err
	}
	birthDates, err := decodeStrictMap[string](wire.TaxpayerBirthDates)
	if err != nil {
		return contractjson.At("taxpayerBirthDates", err)
	}
	priorFICA, err := decodeStrictMap[USD](wire.PriorYearEmployerFICAWages)
	if err != nil {
		return contractjson.At("priorYearEmployerFICAWages", err)
	}
	hsaTiers, err := decodeStrictMap[string](wire.HSACoverageTier)
	if err != nil {
		return contractjson.At("hsaCoverageTier", err)
	}
	ytdBuckets, err := decodeStrategyStructSlice[StrategyYTDBucketInput](wire.YTDBuckets)
	if err != nil {
		return contractjson.At("ytdBuckets", err)
	}
	resourceLimits, err := decodeStrategyStructSlice[StrategyResourceLimit](wire.ResourceLimits)
	if err != nil {
		return contractjson.At("resourceLimits", err)
	}
	bucketLimits, err := decodeStrategyStructSlice[StrategyBucketLimit](wire.BucketLimits)
	if err != nil {
		return contractjson.At("bucketLimits", err)
	}
	reqTreatments, err := decodeStrictStringSlice(wire.RequiredTaxTreatments)
	if err != nil {
		return contractjson.At("requiredTaxTreatments", err)
	}
	actions, err := decodeStrategyStructSlice[CandidateFinancialAction](wire.Actions)
	if err != nil {
		return contractjson.At("actions", err)
	}
	strategies, err := decodeStrategyStructSlice[CompositeStrategy](wire.Strategies)
	if err != nil {
		return contractjson.At("strategies", err)
	}
	decoded := EvaluateCompositeStrategiesRequest{
		AsOf:                              wire.AsOf,
		BaselinePlanID:                    baselinePlanID,
		CashHorizonThroughMonth:           cashThrough,
		AllocationBandBreachSeverity:      StrategyAllocationBandBreachSeverity(allocSeverityStr),
		FilingStatus:                      filingStatus,
		BaselineTaxableOrdinaryIncome:     wire.BaselineTaxableOrdinaryIncome,
		TaxpayerBirthDates:                birthDates,
		PriorYearEmployerFICAWages:        priorFICA,
		HSACoverageTier:                   hsaTiers,
		YTDBuckets:                        ytdBuckets,
		ResourceLimits:                    resourceLimits,
		BucketLimits:                      bucketLimits,
		RequiredTaxTreatments:             reqTreatments,
		Actions:                           actions,
		Strategies:                        strategies,
		IncludeBaselineOpportunityActions: wire.IncludeBaselineOpportunityActions != nil && *wire.IncludeBaselineOpportunityActions,
		IncludeDecisionDrafts:             wire.IncludeDecisionDrafts != nil && *wire.IncludeDecisionDrafts,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks EvaluateCompositeStrategiesRequest invariants without mutating r.
func (r EvaluateCompositeStrategiesRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates and returns a deep-cloned copy of
// EvaluateCompositeStrategiesRequest with canonicalized actions, limits, and
// strategies.
func (r EvaluateCompositeStrategiesRequest) Canonical() (EvaluateCompositeStrategiesRequest, error) {
	if err := validateStrategyCivilDate(r.AsOf); err != nil {
		return EvaluateCompositeStrategiesRequest{}, contractjson.At("asOf", err)
	}
	if r.BaselinePlanID != "" {
		if err := ValidateBaselinePlanID(r.BaselinePlanID); err != nil {
			return EvaluateCompositeStrategiesRequest{}, contractjson.At("baselinePlanId", err)
		}
	}
	if r.CashHorizonThroughMonth != "" {
		if err := validateStrategyYearMonth(r.CashHorizonThroughMonth); err != nil {
			return EvaluateCompositeStrategiesRequest{}, contractjson.At("cashHorizonThroughMonth", err)
		}
		if r.CashHorizonThroughMonth < r.AsOf[:7] {
			return EvaluateCompositeStrategiesRequest{}, contractjson.At("cashHorizonThroughMonth", errors.New("cashHorizonThroughMonth must be on or after asOf month"))
		}
	}
	allocSeverity := r.AllocationBandBreachSeverity
	if allocSeverity == "" {
		allocSeverity = StrategyAllocationBreachBlockingOnWorsen
	} else if !allocSeverity.IsValid() {
		return EvaluateCompositeStrategiesRequest{}, contractjson.At("allocationBandBreachSeverity", errors.New("allocationBandBreachSeverity must be blocking_on_worsen, warning_only, or always_blocking"))
	}
	if r.FilingStatus != "" && !IsValidTaxYearFilingStatus(r.FilingStatus) {
		return EvaluateCompositeStrategiesRequest{}, contractjson.At("filingStatus", fmt.Errorf("unsupported filingStatus %q", r.FilingStatus))
	}
	var baselineIncome *USD
	if r.BaselineTaxableOrdinaryIncome != nil {
		if r.BaselineTaxableOrdinaryIncome.Cents() < 0 {
			return EvaluateCompositeStrategiesRequest{}, contractjson.At("baselineTaxableOrdinaryIncome", errors.New("baselineTaxableOrdinaryIncome must be nonnegative"))
		}
		cp := *r.BaselineTaxableOrdinaryIncome
		baselineIncome = &cp
	}

	var birthDates map[string]string
	if len(r.TaxpayerBirthDates) > 0 {
		birthDates = make(map[string]string, len(r.TaxpayerBirthDates))
		for k, v := range r.TaxpayerBirthDates {
			if err := ValidateStrategyID(k); err != nil {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("taxpayerBirthDates", contractjson.At(k, err))
			}
			if err := validateStrategyCivilDate(v); err != nil {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("taxpayerBirthDates", contractjson.At(k, err))
			}
			birthDates[k] = v
		}
	}

	var priorFICA map[string]USD
	if len(r.PriorYearEmployerFICAWages) > 0 {
		priorFICA = make(map[string]USD, len(r.PriorYearEmployerFICAWages))
		for k, v := range r.PriorYearEmployerFICAWages {
			if err := ValidateStrategyID(k); err != nil {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("priorYearEmployerFICAWages", contractjson.At(k, err))
			}
			if v.Cents() < 0 {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("priorYearEmployerFICAWages", contractjson.At(k, errors.New("wages must be nonnegative")))
			}
			priorFICA[k] = v
		}
	}

	var hsaTiers map[string]string
	if len(r.HSACoverageTier) > 0 {
		hsaTiers = make(map[string]string, len(r.HSACoverageTier))
		for k, v := range r.HSACoverageTier {
			if err := ValidateStrategyID(k); err != nil {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("hsaCoverageTier", contractjson.At(k, err))
			}
			if !IsValidStrategyHSACoverageTier(v) {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("hsaCoverageTier", contractjson.At(k, errors.New("hsaCoverageTier must be self_only or family")))
			}
			hsaTiers[k] = v
		}
	}

	var ytdBuckets []StrategyYTDBucketInput
	if len(r.YTDBuckets) > 0 {
		ytdBuckets = make([]StrategyYTDBucketInput, len(r.YTDBuckets))
		for i, b := range r.YTDBuckets {
			cb, err := b.Canonical()
			if err != nil {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("ytdBuckets", contractjson.At(strconv.Itoa(i), err))
			}
			ytdBuckets[i] = cb
		}
	}

	var resourceLimits []StrategyResourceLimit
	if len(r.ResourceLimits) > 0 {
		resourceLimits = make([]StrategyResourceLimit, len(r.ResourceLimits))
		for i, lim := range r.ResourceLimits {
			cl, err := lim.Canonical()
			if err != nil {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("resourceLimits", contractjson.At(strconv.Itoa(i), err))
			}
			resourceLimits[i] = cl
		}
	}

	var bucketLimits []StrategyBucketLimit
	if len(r.BucketLimits) > 0 {
		bucketLimits = make([]StrategyBucketLimit, len(r.BucketLimits))
		for i, lim := range r.BucketLimits {
			cl, err := lim.Canonical()
			if err != nil {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("bucketLimits", contractjson.At(strconv.Itoa(i), err))
			}
			bucketLimits[i] = cl
		}
	}

	var reqTreatments []string
	if len(r.RequiredTaxTreatments) > 0 {
		seen := make(map[string]struct{}, len(r.RequiredTaxTreatments))
		reqTreatments = make([]string, 0, len(r.RequiredTaxTreatments))
		for i, tok := range r.RequiredTaxTreatments {
			idx := strconv.Itoa(i)
			if !IsValidStrategyRequiredTaxTreatment(tok) {
				return EvaluateCompositeStrategiesRequest{}, contractjson.At("requiredTaxTreatments", contractjson.At(idx, fmt.Errorf("unsupported requiredTaxTreatment %q", tok)))
			}
			if _, dup := seen[tok]; dup {
				continue
			}
			seen[tok] = struct{}{}
			reqTreatments = append(reqTreatments, tok)
		}
		slices.Sort(reqTreatments)
		reqTreatments = slices.Clip(reqTreatments)
	}

	if len(r.Actions) == 0 && !r.IncludeBaselineOpportunityActions {
		return EvaluateCompositeStrategiesRequest{}, contractjson.At("actions", errors.New("supply at least one action or set includeBaselineOpportunityActions to true"))
	}
	canonActions, err := ValidateCandidateActionCatalog(r.Actions)
	if err != nil {
		return EvaluateCompositeStrategiesRequest{}, contractjson.At("actions", err)
	}
	actionIDSet := make(map[string]struct{}, len(canonActions))
	for _, act := range canonActions {
		actionIDSet[act.ID] = struct{}{}
	}

	if len(r.Strategies) == 0 {
		return EvaluateCompositeStrategiesRequest{}, contractjson.At("strategies", errors.New("supply between 1 and 32 strategies"))
	}
	if len(r.Strategies) > StrategyMaxStrategiesPerRequest {
		return EvaluateCompositeStrategiesRequest{}, contractjson.At("strategies", fmt.Errorf("strategies exceeds maximum of %d entries", StrategyMaxStrategiesPerRequest))
	}
	seenStrategyIDs := make(map[string]struct{}, len(r.Strategies))
	canonStrategies := make([]CompositeStrategy, len(r.Strategies))
	for i, st := range r.Strategies {
		idx := strconv.Itoa(i)
		cs, err := st.Canonical()
		if err != nil {
			return EvaluateCompositeStrategiesRequest{}, contractjson.At("strategies", contractjson.At(idx, err))
		}
		if _, dup := seenStrategyIDs[cs.ID]; dup {
			return EvaluateCompositeStrategiesRequest{}, contractjson.At("strategies", contractjson.At(idx, contractjson.At("id", fmt.Errorf("duplicate strategy id %q", cs.ID))))
		}
		seenStrategyIDs[cs.ID] = struct{}{}
		if !r.IncludeBaselineOpportunityActions {
			for j, aid := range cs.ActionIDs {
				if _, ok := actionIDSet[aid]; !ok {
					return EvaluateCompositeStrategiesRequest{}, contractjson.At("strategies", contractjson.At(idx, contractjson.At("actionIds", contractjson.At(strconv.Itoa(j), fmt.Errorf("action id %q is not in actions catalog", aid)))))
				}
			}
		}
		canonStrategies[i] = cs
	}

	return EvaluateCompositeStrategiesRequest{
		AsOf:                              r.AsOf,
		BaselinePlanID:                    r.BaselinePlanID,
		CashHorizonThroughMonth:           r.CashHorizonThroughMonth,
		AllocationBandBreachSeverity:      allocSeverity,
		FilingStatus:                      r.FilingStatus,
		BaselineTaxableOrdinaryIncome:     baselineIncome,
		TaxpayerBirthDates:                birthDates,
		PriorYearEmployerFICAWages:        priorFICA,
		HSACoverageTier:                   hsaTiers,
		YTDBuckets:                        ytdBuckets,
		ResourceLimits:                    resourceLimits,
		BucketLimits:                      bucketLimits,
		RequiredTaxTreatments:             reqTreatments,
		Actions:                           canonActions,
		Strategies:                        canonStrategies,
		IncludeBaselineOpportunityActions: r.IncludeBaselineOpportunityActions,
		IncludeDecisionDrafts:             r.IncludeDecisionDrafts,
	}, nil
}

// EvaluateCompositeStrategiesResult is the read-only single-snapshot output of
// (*Household).EvaluateCompositeStrategies.
type EvaluateCompositeStrategiesResult struct {
	AsOf                 string                    `json:"asOf"`
	HouseholdStateDigest string                    `json:"householdStateDigest"`
	TaxRulesVersion      string                    `json:"taxRulesVersion"`
	MandateRevision      Revision                  `json:"mandateRevision,omitempty"`
	BaselinePlanRevision Revision                  `json:"baselinePlanRevision,omitempty"`
	RankingBasis         []string                  `json:"rankingBasis"`
	Baseline             StrategyBaselineSummary   `json:"baseline"`
	Evaluations          []StrategyEvaluation      `json:"evaluations"`
	Receipt              StrategyEvaluationReceipt `json:"receipt"`
}
