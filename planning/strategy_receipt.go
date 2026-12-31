package planning

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	engine "github.com/KameronKales/planfi-cli"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// StrategyEvaluationReceiptVersion is the current StrategyEvaluationReceipt/v1 format version.
	StrategyEvaluationReceiptVersion = 1

	// Canonical actionSource values bound inside StrategyEvaluationContext.
	StrategyActionSourceCallerSupplied = "caller_supplied"
	StrategyActionSourceExtracted      = "extracted"
	StrategyActionSourceMerged         = "merged"

	// Canonical provenance source tags for resolved evaluation context fields.
	StrategyContextSourceRequest         = "request"
	StrategyContextSourceTaxYearPosition = "tax_year_position"
	StrategyContextSourceUnspecified     = "unspecified"

	// Internal bound revision domains recorded on StrategyEvaluationReceipt.
	strategyBoundDomainMandate           = "household_mandate"
	strategyBoundDomainBaselinePlan      = "baseline_plan"
	strategyBoundDomainLenderLoan        = "lender_loan"
	strategyBoundDomainInvestmentAccount = "investment_account"
	strategyBoundDomainHouseholdGoal     = "household_goal"
	strategyBoundDomainTaxYearPosition   = "tax_year_position"
	strategyBoundDomainBudgetCash        = "budget_cash"

	// Canonical fail-closed tamper rejection token.
	StrategyReasonReceiptIntegrityMismatch = "receipt_integrity_mismatch"
)

// IsValidStrategyActionSource reports whether s is caller_supplied, extracted,
// or merged.
func IsValidStrategyActionSource(s string) bool {
	switch s {
	case StrategyActionSourceCallerSupplied,
		StrategyActionSourceExtracted,
		StrategyActionSourceMerged:
		return true
	default:
		return false
	}
}

// IsValidStrategyFilingStatusSource reports whether s is request,
// tax_year_position, or unspecified.
func IsValidStrategyFilingStatusSource(s string) bool {
	switch s {
	case StrategyContextSourceRequest,
		StrategyContextSourceTaxYearPosition,
		StrategyContextSourceUnspecified:
		return true
	default:
		return false
	}
}

// IsValidStrategyBaselineIncomeSource reports whether s is request or
// unspecified.
func IsValidStrategyBaselineIncomeSource(s string) bool {
	return s == StrategyContextSourceRequest || s == StrategyContextSourceUnspecified
}

// StrategyEvaluationContext cryptographically binds every request-supplied and
// hydrated evaluation parameter inside StrategyEvaluationReceipt/v1 so
// CheckStrategyStaleness detects context tampering and replays feasibility
// under the exact original parameters (INV-0009-04).
type StrategyEvaluationContext struct {
	CashHorizonThroughMonth             string                               `json:"cashHorizonThroughMonth"`
	BaselinePlanID                      string                               `json:"baselinePlanId,omitempty"`
	AllocationBandBreachSeverity        StrategyAllocationBandBreachSeverity `json:"allocationBandBreachSeverity"`
	ActionSource                        string                               `json:"actionSource"`
	FilingStatus                        string                               `json:"filingStatus,omitempty"`
	FilingStatusSource                  string                               `json:"filingStatusSource"`
	BaselineTaxableOrdinaryIncome       *USD                                 `json:"baselineTaxableOrdinaryIncome,omitempty"`
	BaselineTaxableOrdinaryIncomeSource string                               `json:"baselineTaxableOrdinaryIncomeSource"`
	TaxpayerBirthDates                  map[string]string                    `json:"taxpayerBirthDates,omitempty"`
	HSACoverageTier                     map[string]string                    `json:"hsaCoverageTier,omitempty"`
	PriorYearEmployerFICAWages          map[string]USD                       `json:"priorYearEmployerFICAWages,omitempty"`
	YTDBuckets                          []StrategyYTDBucketInput             `json:"ytdBuckets,omitempty"`
	CallerResourceLimits                []StrategyResourceLimit              `json:"callerResourceLimits,omitempty"`
	CallerBucketLimits                  []StrategyBucketLimit                `json:"callerBucketLimits,omitempty"`
	RequiredTaxTreatments               []string                             `json:"requiredTaxTreatments,omitempty"`
}

// UnmarshalJSON strictly decodes StrategyEvaluationContext, preserving slice
// ordering so receipt digest verification catches tampering without silently
// rewriting tampered inputs.
func (c *StrategyEvaluationContext) UnmarshalJSON(raw []byte) error {
	var wire struct {
		CashHorizonThroughMonth             string          `json:"cashHorizonThroughMonth"`
		BaselinePlanID                      *string         `json:"baselinePlanId,omitempty"`
		AllocationBandBreachSeverity        string          `json:"allocationBandBreachSeverity"`
		ActionSource                        string          `json:"actionSource"`
		FilingStatus                        *string         `json:"filingStatus,omitempty"`
		FilingStatusSource                  string          `json:"filingStatusSource"`
		BaselineTaxableOrdinaryIncome       *USD            `json:"baselineTaxableOrdinaryIncome,omitempty"`
		BaselineTaxableOrdinaryIncomeSource string          `json:"baselineTaxableOrdinaryIncomeSource"`
		TaxpayerBirthDates                  json.RawMessage `json:"taxpayerBirthDates,omitempty"`
		HSACoverageTier                     json.RawMessage `json:"hsaCoverageTier,omitempty"`
		PriorYearEmployerFICAWages          json.RawMessage `json:"priorYearEmployerFICAWages,omitempty"`
		YTDBuckets                          json.RawMessage `json:"ytdBuckets,omitempty"`
		CallerResourceLimits                json.RawMessage `json:"callerResourceLimits,omitempty"`
		CallerBucketLimits                  json.RawMessage `json:"callerBucketLimits,omitempty"`
		RequiredTaxTreatments               json.RawMessage `json:"requiredTaxTreatments,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	baselinePlanID, err := decodeStrategyOptionalString("baselinePlanId", wire.BaselinePlanID)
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
	hsaTiers, err := decodeStrictMap[string](wire.HSACoverageTier)
	if err != nil {
		return contractjson.At("hsaCoverageTier", err)
	}
	priorFICA, err := decodeStrictMap[USD](wire.PriorYearEmployerFICAWages)
	if err != nil {
		return contractjson.At("priorYearEmployerFICAWages", err)
	}
	ytdBuckets, err := decodeStrategyStructSlice[StrategyYTDBucketInput](wire.YTDBuckets)
	if err != nil {
		return contractjson.At("ytdBuckets", err)
	}
	resourceLimits, err := decodeStrategyStructSlice[StrategyResourceLimit](wire.CallerResourceLimits)
	if err != nil {
		return contractjson.At("callerResourceLimits", err)
	}
	bucketLimits, err := decodeStrategyStructSlice[StrategyBucketLimit](wire.CallerBucketLimits)
	if err != nil {
		return contractjson.At("callerBucketLimits", err)
	}
	reqTreatments, err := decodeStrictStringSlice(wire.RequiredTaxTreatments)
	if err != nil {
		return contractjson.At("requiredTaxTreatments", err)
	}
	decoded := StrategyEvaluationContext{
		CashHorizonThroughMonth:             wire.CashHorizonThroughMonth,
		BaselinePlanID:                      baselinePlanID,
		AllocationBandBreachSeverity:        StrategyAllocationBandBreachSeverity(wire.AllocationBandBreachSeverity),
		ActionSource:                        wire.ActionSource,
		FilingStatus:                        filingStatus,
		FilingStatusSource:                  wire.FilingStatusSource,
		BaselineTaxableOrdinaryIncome:       wire.BaselineTaxableOrdinaryIncome,
		BaselineTaxableOrdinaryIncomeSource: wire.BaselineTaxableOrdinaryIncomeSource,
		TaxpayerBirthDates:                  birthDates,
		HSACoverageTier:                     hsaTiers,
		PriorYearEmployerFICAWages:          priorFICA,
		YTDBuckets:                          ytdBuckets,
		CallerResourceLimits:                resourceLimits,
		CallerBucketLimits:                  bucketLimits,
		RequiredTaxTreatments:               reqTreatments,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*c = decoded
	return nil
}

// Validate checks StrategyEvaluationContext structural invariants without
// mutating or re-sorting c.
func (c StrategyEvaluationContext) Validate() error {
	if err := validateStrategyYearMonth(c.CashHorizonThroughMonth); err != nil {
		return contractjson.At("cashHorizonThroughMonth", err)
	}
	if c.BaselinePlanID != "" {
		if err := ValidateBaselinePlanID(c.BaselinePlanID); err != nil {
			return contractjson.At("baselinePlanId", err)
		}
	}
	if !c.AllocationBandBreachSeverity.IsValid() {
		return contractjson.At("allocationBandBreachSeverity", errors.New("allocationBandBreachSeverity must be blocking_on_worsen, warning_only, or always_blocking"))
	}
	if !IsValidStrategyActionSource(c.ActionSource) {
		return contractjson.At("actionSource", errors.New("actionSource must be caller_supplied, extracted, or merged"))
	}
	if !IsValidStrategyFilingStatusSource(c.FilingStatusSource) {
		return contractjson.At("filingStatusSource", errors.New("filingStatusSource must be request, tax_year_position, or unspecified"))
	}
	if c.FilingStatus != "" && !IsValidTaxYearFilingStatus(c.FilingStatus) {
		return contractjson.At("filingStatus", fmt.Errorf("unsupported filingStatus %q", c.FilingStatus))
	}
	if !IsValidStrategyBaselineIncomeSource(c.BaselineTaxableOrdinaryIncomeSource) {
		return contractjson.At("baselineTaxableOrdinaryIncomeSource", errors.New("baselineTaxableOrdinaryIncomeSource must be request or unspecified"))
	}
	if c.BaselineTaxableOrdinaryIncome != nil && c.BaselineTaxableOrdinaryIncome.Cents() < 0 {
		return contractjson.At("baselineTaxableOrdinaryIncome", errors.New("baselineTaxableOrdinaryIncome must be nonnegative"))
	}
	for k, v := range c.TaxpayerBirthDates {
		if err := ValidateStrategyID(k); err != nil {
			return contractjson.At("taxpayerBirthDates", contractjson.At(k, err))
		}
		if err := validateStrategyCivilDate(v); err != nil {
			return contractjson.At("taxpayerBirthDates", contractjson.At(k, err))
		}
	}
	for k, v := range c.HSACoverageTier {
		if err := ValidateStrategyID(k); err != nil {
			return contractjson.At("hsaCoverageTier", contractjson.At(k, err))
		}
		if !IsValidStrategyHSACoverageTier(v) {
			return contractjson.At("hsaCoverageTier", contractjson.At(k, errors.New("hsaCoverageTier must be self_only or family")))
		}
	}
	for k, v := range c.PriorYearEmployerFICAWages {
		if err := ValidateStrategyID(k); err != nil {
			return contractjson.At("priorYearEmployerFICAWages", contractjson.At(k, err))
		}
		if v.Cents() < 0 {
			return contractjson.At("priorYearEmployerFICAWages", contractjson.At(k, errors.New("wages must be nonnegative")))
		}
	}
	for i, b := range c.YTDBuckets {
		if err := b.Validate(); err != nil {
			return contractjson.At("ytdBuckets", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, l := range c.CallerResourceLimits {
		if err := l.Validate(); err != nil {
			return contractjson.At("callerResourceLimits", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, l := range c.CallerBucketLimits {
		if err := l.Validate(); err != nil {
			return contractjson.At("callerBucketLimits", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, tok := range c.RequiredTaxTreatments {
		if !IsValidStrategyRequiredTaxTreatment(tok) {
			return contractjson.At("requiredTaxTreatments", contractjson.At(strconv.Itoa(i), fmt.Errorf("unsupported requiredTaxTreatment %q", tok)))
		}
	}
	return nil
}

// StrategyEvaluationReceipt is the canonical StrategyEvaluationReceipt/v1
// tamper-evident receipt emitted by EvaluateCompositeStrategies. It binds the
// evaluated action catalog, every evaluated composite strategy, full evaluation
// context, bound household record revisions, and household state digest via
// SHA-256 over canonical receipt JSON (INV-0009-04). Neither this receipt nor
// any opt-in DecisionRecord draft confers execution or standing authorization
// (INV-0009-06).
type StrategyEvaluationReceipt struct {
	ReceiptVersion       int                       `json:"receiptVersion"`
	EngineVersion        string                    `json:"engineVersion"`
	TaxRulesVersion      string                    `json:"taxRulesVersion"`
	AsOf                 string                    `json:"asOf"`
	HouseholdStateDigest string                    `json:"householdStateDigest"`
	MandateRevision      Revision                  `json:"mandateRevision,omitempty"`
	BaselinePlanRevision Revision                  `json:"baselinePlanRevision,omitempty"`
	BoundRevisions       []BaselineBoundRevision   `json:"boundRevisions"`
	ActionCatalogDigest  string                    `json:"actionCatalogDigest"`
	StrategyDigests      map[string]string         `json:"strategyDigests"`
	EvaluationContext    StrategyEvaluationContext `json:"evaluationContext"`
	EvaluatedStrategyIDs []string                  `json:"evaluatedStrategyIds"`
	FeasibleStrategyIDs  []string                  `json:"feasibleStrategyIds"`
	IntegrityDigest      string                    `json:"integrityDigest"`
}

func decodeBoundRevisionsStrict(raw json.RawMessage) ([]BaselineBoundRevision, error) {
	if len(raw) == 0 {
		return nil, contractjson.Invalid(errors.New("boundRevisions is required"))
	}
	var items []json.RawMessage
	if err := json.Unmarshal(raw, &items); err != nil {
		return nil, contractjson.Invalid(errors.New("expected a JSON array"))
	}
	out := make([]BaselineBoundRevision, len(items))
	for i, item := range items {
		idx := strconv.Itoa(i)
		if strings.TrimSpace(string(item)) == "null" {
			return nil, contractjson.At(idx, errors.New("element cannot be null"))
		}
		var wire struct {
			Domain   string   `json:"domain"`
			ID       string   `json:"id"`
			Revision Revision `json:"revision"`
			AsOf     *string  `json:"asOf,omitempty"`
		}
		if err := contractjson.Object(item, &wire); err != nil {
			return nil, contractjson.At(idx, err)
		}
		asOf, err := decodeStrategyOptionalString("asOf", wire.AsOf)
		if err != nil {
			return nil, contractjson.At(idx, err)
		}
		out[i] = BaselineBoundRevision{
			Domain:   wire.Domain,
			ID:       wire.ID,
			Revision: wire.Revision,
			AsOf:     asOf,
		}
	}
	return out, nil
}

// UnmarshalJSON strictly decodes StrategyEvaluationReceipt/v1, rejecting
// unknown fields, duplicate keys, nulls, and malformed digests with RFC 6901
// JSON Pointer errors.
func (r *StrategyEvaluationReceipt) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ReceiptVersion       int                       `json:"receiptVersion"`
		EngineVersion        string                    `json:"engineVersion"`
		TaxRulesVersion      string                    `json:"taxRulesVersion"`
		AsOf                 string                    `json:"asOf"`
		HouseholdStateDigest string                    `json:"householdStateDigest"`
		MandateRevision      *Revision                 `json:"mandateRevision,omitempty"`
		BaselinePlanRevision *Revision                 `json:"baselinePlanRevision,omitempty"`
		BoundRevisions       json.RawMessage           `json:"boundRevisions"`
		ActionCatalogDigest  string                    `json:"actionCatalogDigest"`
		StrategyDigests      json.RawMessage           `json:"strategyDigests"`
		EvaluationContext    StrategyEvaluationContext `json:"evaluationContext"`
		EvaluatedStrategyIDs json.RawMessage           `json:"evaluatedStrategyIds"`
		FeasibleStrategyIDs  json.RawMessage           `json:"feasibleStrategyIds"`
		IntegrityDigest      string                    `json:"integrityDigest"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	mandateRev, err := decodeOptionalRevision("mandateRevision", wire.MandateRevision)
	if err != nil {
		return err
	}
	baselineRev, err := decodeOptionalRevision("baselinePlanRevision", wire.BaselinePlanRevision)
	if err != nil {
		return err
	}
	boundRevs, err := decodeBoundRevisionsStrict(wire.BoundRevisions)
	if err != nil {
		return contractjson.At("boundRevisions", err)
	}
	strategyDigests, err := decodeStrictMap[string](wire.StrategyDigests)
	if err != nil {
		return contractjson.At("strategyDigests", err)
	}
	if strategyDigests == nil {
		return contractjson.At("strategyDigests", errors.New("strategyDigests is required"))
	}
	evaluatedIDs, err := decodeStrictStringSlice(wire.EvaluatedStrategyIDs)
	if err != nil {
		return contractjson.At("evaluatedStrategyIds", err)
	}
	if evaluatedIDs == nil {
		return contractjson.At("evaluatedStrategyIds", errors.New("evaluatedStrategyIds is required"))
	}
	feasibleIDs, err := decodeStrictStringSlice(wire.FeasibleStrategyIDs)
	if err != nil {
		return contractjson.At("feasibleStrategyIds", err)
	}
	if feasibleIDs == nil {
		return contractjson.At("feasibleStrategyIds", errors.New("feasibleStrategyIds is required"))
	}
	decoded := StrategyEvaluationReceipt{
		ReceiptVersion:       wire.ReceiptVersion,
		EngineVersion:        wire.EngineVersion,
		TaxRulesVersion:      wire.TaxRulesVersion,
		AsOf:                 wire.AsOf,
		HouseholdStateDigest: wire.HouseholdStateDigest,
		MandateRevision:      mandateRev,
		BaselinePlanRevision: baselineRev,
		BoundRevisions:       boundRevs,
		ActionCatalogDigest:  wire.ActionCatalogDigest,
		StrategyDigests:      strategyDigests,
		EvaluationContext:    wire.EvaluationContext,
		EvaluatedStrategyIDs: evaluatedIDs,
		FeasibleStrategyIDs:  feasibleIDs,
		IntegrityDigest:      wire.IntegrityDigest,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

func validateStrategySHA256PrefixedDigest(field, value string) error {
	suffix, ok := strings.CutPrefix(value, "sha256:")
	if !ok || ValidateDocumentSHA256(suffix) != nil {
		return contractjson.At(field, fmt.Errorf("%s: %s must be sha256:<64 lowercase hex>", StrategyReasonReceiptIntegrityMismatch, field))
	}
	return nil
}

func validateStrategyBoundRevision(rev BaselineBoundRevision) error {
	if strings.TrimSpace(rev.Domain) == "" || len(rev.Domain) > StrategyMaxIDBytes || strings.IndexFunc(rev.Domain, unicode.IsControl) >= 0 {
		return contractjson.At("domain", errors.New("domain must be nonblank ASCII/UTF-8 without control characters"))
	}
	if strings.TrimSpace(rev.ID) == "" || len(rev.ID) > StrategyMaxRefBytes || strings.IndexFunc(rev.ID, unicode.IsControl) >= 0 {
		return contractjson.At("id", errors.New("id must be nonblank without control characters"))
	}
	if rev.Revision.IsEmpty() || len(rev.Revision.String()) > StrategyMaxRefBytes || strings.IndexFunc(rev.Revision.String(), unicode.IsControl) >= 0 {
		return contractjson.At("revision", errors.New("revision must be nonblank without control characters"))
	}
	if rev.AsOf != "" {
		if err := validateStrategyCivilDate(rev.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// Validate checks StrategyEvaluationReceipt/v1 structural invariants without
// modifying r.
func (r StrategyEvaluationReceipt) Validate() error {
	if r.ReceiptVersion != StrategyEvaluationReceiptVersion {
		return contractjson.At("receiptVersion", fmt.Errorf("receiptVersion must be %d", StrategyEvaluationReceiptVersion))
	}
	if strings.TrimSpace(r.EngineVersion) == "" || len(r.EngineVersion) > StrategyMaxIDBytes || strings.IndexFunc(r.EngineVersion, unicode.IsControl) >= 0 {
		return contractjson.At("engineVersion", errors.New("engineVersion must be nonblank"))
	}
	if strings.TrimSpace(r.TaxRulesVersion) == "" || len(r.TaxRulesVersion) > StrategyMaxIDBytes || strings.IndexFunc(r.TaxRulesVersion, unicode.IsControl) >= 0 {
		return contractjson.At("taxRulesVersion", errors.New("taxRulesVersion must be nonblank"))
	}
	if err := validateStrategyCivilDate(r.AsOf); err != nil {
		return contractjson.At("asOf", err)
	}
	if err := ValidateDocumentSHA256(r.HouseholdStateDigest); err != nil {
		return contractjson.At("householdStateDigest", fmt.Errorf("householdStateDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
	}
	for i, rev := range r.BoundRevisions {
		if err := validateStrategyBoundRevision(rev); err != nil {
			return contractjson.At("boundRevisions", contractjson.At(strconv.Itoa(i), err))
		}
	}
	if err := validateStrategySHA256PrefixedDigest("actionCatalogDigest", r.ActionCatalogDigest); err != nil {
		return err
	}
	if len(r.StrategyDigests) == 0 {
		return contractjson.At("strategyDigests", errors.New("strategyDigests must contain at least one strategy digest"))
	}
	for k, v := range r.StrategyDigests {
		if err := ValidateStrategyID(k); err != nil {
			return contractjson.At("strategyDigests", contractjson.At(k, err))
		}
		if suffix, ok := strings.CutPrefix(v, "sha256:"); !ok || ValidateDocumentSHA256(suffix) != nil {
			return contractjson.At("strategyDigests", contractjson.At(k, fmt.Errorf("%s: strategy digest must be sha256:<64 lowercase hex>", StrategyReasonReceiptIntegrityMismatch)))
		}
	}
	if err := r.EvaluationContext.Validate(); err != nil {
		return contractjson.At("evaluationContext", err)
	}
	if len(r.EvaluatedStrategyIDs) == 0 {
		return contractjson.At("evaluatedStrategyIds", errors.New("evaluatedStrategyIds must contain at least one strategy id"))
	}
	seenEval := make(map[string]struct{}, len(r.EvaluatedStrategyIDs))
	for i, id := range r.EvaluatedStrategyIDs {
		idx := strconv.Itoa(i)
		if err := ValidateStrategyID(id); err != nil {
			return contractjson.At("evaluatedStrategyIds", contractjson.At(idx, err))
		}
		if _, dup := seenEval[id]; dup {
			return contractjson.At("evaluatedStrategyIds", contractjson.At(idx, fmt.Errorf("duplicate evaluatedStrategyId %q", id)))
		}
		if _, ok := r.StrategyDigests[id]; !ok {
			return contractjson.At("strategyDigests", contractjson.At(id, fmt.Errorf("%s: missing strategyDigest for evaluatedStrategyId %q", StrategyReasonReceiptIntegrityMismatch, id)))
		}
		seenEval[id] = struct{}{}
	}
	if len(r.StrategyDigests) != len(seenEval) {
		return contractjson.At("strategyDigests", fmt.Errorf("%s: strategyDigests keys must match evaluatedStrategyIds", StrategyReasonReceiptIntegrityMismatch))
	}
	seenFeas := make(map[string]struct{}, len(r.FeasibleStrategyIDs))
	for i, id := range r.FeasibleStrategyIDs {
		idx := strconv.Itoa(i)
		if err := ValidateStrategyID(id); err != nil {
			return contractjson.At("feasibleStrategyIds", contractjson.At(idx, err))
		}
		if _, dup := seenFeas[id]; dup {
			return contractjson.At("feasibleStrategyIds", contractjson.At(idx, fmt.Errorf("duplicate feasibleStrategyId %q", id)))
		}
		if _, ok := seenEval[id]; !ok {
			return contractjson.At("feasibleStrategyIds", contractjson.At(idx, fmt.Errorf("%s: feasibleStrategyId %q is not in evaluatedStrategyIds", StrategyReasonReceiptIntegrityMismatch, id)))
		}
		seenFeas[id] = struct{}{}
	}
	if err := validateStrategySHA256PrefixedDigest("integrityDigest", r.IntegrityDigest); err != nil {
		return err
	}
	return nil
}

// strategyCanonicalSHA256 serializes v to JSON, canonicalizes it using
// canonicalReceiptJSON from planning/receipt.go, and returns "sha256:<64 hex>".
func strategyCanonicalSHA256(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	canon, err := canonicalReceiptJSON(raw)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canon)
	return "sha256:" + hex.EncodeToString(sum[:]), nil
}

func computeStrategyCashStateRevision(observedLiquidCash, troughCash Balance) Revision {
	payload := struct {
		ObservedLiquidCash Balance `json:"observedLiquidCash"`
		TroughCash         Balance `json:"troughCash"`
	}{
		ObservedLiquidCash: observedLiquidCash,
		TroughCash:         troughCash,
	}
	digest, err := strategyCanonicalSHA256(payload)
	if err != nil {
		return ""
	}
	return Revision(digest)
}

// computeActionCatalogDigest computes "sha256:<64 hex>" over the canonical
// sorted JSON array of evaluated CandidateFinancialAction records.
func computeActionCatalogDigest(actions []CandidateFinancialAction) (string, error) {
	canon, err := ValidateCandidateActionCatalog(actions)
	if err != nil {
		return "", err
	}
	if canon == nil {
		canon = []CandidateFinancialAction{}
	}
	return strategyCanonicalSHA256(canon)
}

type strategyDigestInput struct {
	StrategyID      string                     `json:"strategyId"`
	Name            string                     `json:"name"`
	ActionIDs       []string                   `json:"actionIds"`
	PriorityOrder   []string                   `json:"priorityOrder,omitempty"`
	ResolvedActions []CandidateFinancialAction `json:"resolvedActions"`
}

// computeStrategyDigest computes "sha256:<64 hex>" over canonical
// {strategyId, name, actionIds, priorityOrder, resolvedActions}.
func computeStrategyDigest(strategy CompositeStrategy, actionByID map[string]CandidateFinancialAction) (string, error) {
	canonStrategy, err := strategy.Canonical()
	if err != nil {
		return "", err
	}
	resolved := make([]CandidateFinancialAction, len(canonStrategy.ActionIDs))
	for i, aid := range canonStrategy.ActionIDs {
		act, ok := actionByID[aid]
		if !ok {
			return "", fmt.Errorf("strategy %q references missing action %q", canonStrategy.ID, aid)
		}
		canonAct, err := act.Canonical()
		if err != nil {
			return "", err
		}
		resolved[i] = canonAct
	}
	actionIDs := canonStrategy.ActionIDs
	if actionIDs == nil {
		actionIDs = []string{}
	}
	return strategyCanonicalSHA256(strategyDigestInput{
		StrategyID:      canonStrategy.ID,
		Name:            canonStrategy.Name,
		ActionIDs:       actionIDs,
		PriorityOrder:   canonStrategy.PriorityOrder,
		ResolvedActions: resolved,
	})
}

// computeIntegrityDigest recomputes the canonical SHA-256 digest of r with
// integrityDigest cleared to "".
func (r StrategyEvaluationReceipt) computeIntegrityDigest() (string, error) {
	cp := r
	cp.IntegrityDigest = ""
	if cp.BoundRevisions == nil {
		cp.BoundRevisions = []BaselineBoundRevision{}
	}
	if cp.StrategyDigests == nil {
		cp.StrategyDigests = map[string]string{}
	}
	if cp.EvaluatedStrategyIDs == nil {
		cp.EvaluatedStrategyIDs = []string{}
	}
	if cp.FeasibleStrategyIDs == nil {
		cp.FeasibleStrategyIDs = []string{}
	}
	return strategyCanonicalSHA256(cp)
}

func compareStrategyYTDBucketInputs(a, b StrategyYTDBucketInput) int {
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
	if c := cmp.Compare(a.EmployeeYTD.Cents(), b.EmployeeYTD.Cents()); c != 0 {
		return c
	}
	aHasEmp, bHasEmp := a.EmployerYTD != nil, b.EmployerYTD != nil
	if aHasEmp != bHasEmp {
		if !aHasEmp {
			return -1
		}
		return 1
	}
	if aHasEmp && bHasEmp {
		if c := cmp.Compare(a.EmployerYTD.Cents(), b.EmployerYTD.Cents()); c != 0 {
			return c
		}
	}
	return cmp.Compare(a.PriorEmployerYTD.Cents(), b.PriorEmployerYTD.Cents())
}

func buildStrategyEvaluationContext(
	canon EvaluateCompositeStrategiesRequest,
	effectiveThroughMonth string,
	taxSnap *strategyTaxBucketSnapshot,
) StrategyEvaluationContext {
	actionSource := StrategyActionSourceCallerSupplied
	if canon.IncludeBaselineOpportunityActions {
		if len(canon.Actions) == 0 {
			actionSource = StrategyActionSourceExtracted
		} else {
			actionSource = StrategyActionSourceMerged
		}
	}

	resolvedFilingStatus, filingStatusSource := taxSnap.resolveFilingStatus(canon.FilingStatus, taxSnap.asOfYear)
	if filingStatusSource == "" {
		filingStatusSource = StrategyContextSourceUnspecified
	}

	var baselineIncome *USD
	baselineIncomeSource := StrategyContextSourceUnspecified
	if canon.BaselineTaxableOrdinaryIncome != nil {
		cp := *canon.BaselineTaxableOrdinaryIncome
		baselineIncome = &cp
		baselineIncomeSource = StrategyContextSourceRequest
	}

	var birthDates map[string]string
	if len(canon.TaxpayerBirthDates) > 0 {
		birthDates = make(map[string]string, len(canon.TaxpayerBirthDates))
		for k, v := range canon.TaxpayerBirthDates {
			birthDates[k] = v
		}
	}

	var hsaTiers map[string]string
	if len(canon.HSACoverageTier) > 0 {
		hsaTiers = make(map[string]string, len(canon.HSACoverageTier))
		for k, v := range canon.HSACoverageTier {
			hsaTiers[k] = v
		}
	}

	var priorFICA map[string]USD
	if len(canon.PriorYearEmployerFICAWages) > 0 {
		priorFICA = make(map[string]USD, len(canon.PriorYearEmployerFICAWages))
		for k, v := range canon.PriorYearEmployerFICAWages {
			priorFICA[k] = v
		}
	}

	var ytdBuckets []StrategyYTDBucketInput
	if len(canon.YTDBuckets) > 0 {
		ytdBuckets = make([]StrategyYTDBucketInput, len(canon.YTDBuckets))
		for i, b := range canon.YTDBuckets {
			cp := b
			if b.EmployerYTD != nil {
				emp := *b.EmployerYTD
				cp.EmployerYTD = &emp
			}
			ytdBuckets[i] = cp
		}
		slices.SortFunc(ytdBuckets, compareStrategyYTDBucketInputs)
	}

	var resLimits []StrategyResourceLimit
	if len(canon.ResourceLimits) > 0 {
		resLimits = slices.Clone(canon.ResourceLimits)
		slices.SortFunc(resLimits, compareStrategyResourceLimits)
	}

	var bucketLimits []StrategyBucketLimit
	if len(canon.BucketLimits) > 0 {
		bucketLimits = make([]StrategyBucketLimit, len(canon.BucketLimits))
		for i, l := range canon.BucketLimits {
			cp := l
			if l.YTDUsed != nil {
				ytd := *l.YTDUsed
				cp.YTDUsed = &ytd
			}
			bucketLimits[i] = cp
		}
		slices.SortFunc(bucketLimits, compareStrategyBucketLimits)
	}

	var reqTreatments []string
	if len(canon.RequiredTaxTreatments) > 0 {
		reqTreatments = slices.Clone(canon.RequiredTaxTreatments)
		slices.Sort(reqTreatments)
	}

	return StrategyEvaluationContext{
		CashHorizonThroughMonth:             effectiveThroughMonth,
		BaselinePlanID:                      canon.BaselinePlanID,
		AllocationBandBreachSeverity:        canon.AllocationBandBreachSeverity,
		ActionSource:                        actionSource,
		FilingStatus:                        resolvedFilingStatus,
		FilingStatusSource:                  filingStatusSource,
		BaselineTaxableOrdinaryIncome:       baselineIncome,
		BaselineTaxableOrdinaryIncomeSource: baselineIncomeSource,
		TaxpayerBirthDates:                  birthDates,
		HSACoverageTier:                     hsaTiers,
		PriorYearEmployerFICAWages:          priorFICA,
		YTDBuckets:                          ytdBuckets,
		CallerResourceLimits:                resLimits,
		CallerBucketLimits:                  bucketLimits,
		RequiredTaxTreatments:               reqTreatments,
	}
}

func mergeStrategyBoundRevisions(
	asOf string,
	resSnap *strategyResourceSnapshot,
	taxSnap *strategyTaxBucketSnapshot,
) []BaselineBoundRevision {
	seen := make(map[string]struct{}, len(resSnap.boundRevisions)+len(taxSnap.boundRevisions)+1)
	out := make([]BaselineBoundRevision, 0, len(resSnap.boundRevisions)+len(taxSnap.boundRevisions)+1)
	add := func(rev BaselineBoundRevision) {
		key := rev.Domain + "|" + rev.ID + "|" + rev.Revision.String() + "|" + rev.AsOf
		if _, exists := seen[key]; exists {
			return
		}
		seen[key] = struct{}{}
		out = append(out, rev)
	}
	for _, rev := range resSnap.boundRevisions {
		add(rev)
	}
	for _, rev := range taxSnap.boundRevisions {
		add(rev)
	}
	if _, obsOK := resSnap.observedLiquidCash.Value(); obsOK {
		if cashRev := computeStrategyCashStateRevision(resSnap.observedLiquidCash, resSnap.troughCash); cashRev != "" {
			add(BaselineBoundRevision{
				Domain:   strategyBoundDomainBudgetCash,
				ID:       StrategyResourceHouseholdCash,
				Revision: cashRev,
				AsOf:     asOf,
			})
		}
	}
	slices.SortFunc(out, func(a, b BaselineBoundRevision) int {
		if c := cmp.Compare(a.Domain, b.Domain); c != 0 {
			return c
		}
		if c := cmp.Compare(a.ID, b.ID); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Revision.String(), b.Revision.String()); c != 0 {
			return c
		}
		return cmp.Compare(a.AsOf, b.AsOf)
	})
	return slices.Clip(out)
}

func buildStrategyEvaluationReceipt(
	canon EvaluateCompositeStrategiesRequest,
	effectiveThroughMonth string,
	householdStateDigest string,
	resSnap *strategyResourceSnapshot,
	taxSnap *strategyTaxBucketSnapshot,
	mergedActions []CandidateFinancialAction,
	actionByID map[string]CandidateFinancialAction,
	evaluations []StrategyEvaluation,
) (StrategyEvaluationReceipt, error) {
	actionCatalogDigest, err := computeActionCatalogDigest(mergedActions)
	if err != nil {
		return StrategyEvaluationReceipt{}, err
	}

	strategyDigests := make(map[string]string, len(canon.Strategies))
	evaluatedIDs := make([]string, len(canon.Strategies))
	for i, st := range canon.Strategies {
		evaluatedIDs[i] = st.ID
		digest, err := computeStrategyDigest(st, actionByID)
		if err != nil {
			return StrategyEvaluationReceipt{}, err
		}
		strategyDigests[st.ID] = digest
	}

	feasibleIDs := make([]string, 0, len(evaluations))
	for _, ev := range evaluations {
		if ev.Feasible {
			feasibleIDs = append(feasibleIDs, ev.StrategyID)
		}
	}

	receipt := StrategyEvaluationReceipt{
		ReceiptVersion:       StrategyEvaluationReceiptVersion,
		EngineVersion:        engine.Version(),
		TaxRulesVersion:      taxSnap.taxRulesVersion,
		AsOf:                 canon.AsOf,
		HouseholdStateDigest: householdStateDigest,
		MandateRevision:      resSnap.mandateRevision,
		BaselinePlanRevision: resSnap.baselinePlanRevision,
		BoundRevisions:       mergeStrategyBoundRevisions(canon.AsOf, resSnap, taxSnap),
		ActionCatalogDigest:  actionCatalogDigest,
		StrategyDigests:      strategyDigests,
		EvaluationContext:    buildStrategyEvaluationContext(canon, effectiveThroughMonth, taxSnap),
		EvaluatedStrategyIDs: evaluatedIDs,
		FeasibleStrategyIDs:  feasibleIDs,
	}
	receipt.IntegrityDigest, err = receipt.computeIntegrityDigest()
	if err != nil {
		return StrategyEvaluationReceipt{}, err
	}
	return receipt, nil
}

// buildStrategyDecisionRecordDraft constructs an opt-in C6 DecisionRecord
// proposal for a feasible StrategyEvaluation. The draft always carries
// Status == DecisionStatusProposed, empty ApprovedBy, SnapshotDigest equal to
// the 64-hex householdStateDigest, ReceiptID equal to receipt.IntegrityDigest,
// and concrete RejectedReason entries for non-chosen alternatives. Neither the
// draft nor StrategyEvaluationReceipt/v1 confers authorization (INV-0009-06).
func buildStrategyDecisionRecordDraft(
	eval StrategyEvaluation,
	allEvaluations []StrategyEvaluation,
	receipt StrategyEvaluationReceipt,
	rankingBasis []string,
) (*DecisionRecord, error) {
	id := buildStrategyDecisionDraftID(eval.StrategyID, receipt.AsOf, receipt.StrategyDigests[eval.StrategyID])
	title := truncateStrategyUTF8Bytes("Composite strategy: "+eval.StrategyName, DecisionRecordMaxTitleBytes)

	summaryRaw := fmt.Sprintf(
		"Proposed composite strategy %s (%d action(s), rank %d, completeness %s); %s.",
		eval.StrategyID,
		len(eval.ActionIDs),
		eval.Rank,
		eval.Completeness,
		eval.TradeoffsVsBaseline.Summary,
	)
	summary := truncateStrategyUTF8Bytes(summaryRaw, DecisionRecordMaxSummaryBytes)

	var rationaleParts []string
	rationaleParts = append(rationaleParts, fmt.Sprintf(
		"Evaluated composite strategy %s (%s) as of %s containing actionIds [%s].",
		eval.StrategyID,
		eval.StrategyName,
		receipt.AsOf,
		strings.Join(eval.ActionIDs, ", "),
	))
	rationaleParts = append(rationaleParts, fmt.Sprintf(
		"Feasibility: feasible=true, completeness=%s, warnings=%d, rank=%d under rankingBasis [%s].",
		eval.Completeness,
		len(eval.Warnings),
		eval.Rank,
		strings.Join(rankingBasis, ", "),
	))
	if eval.TradeoffsVsBaseline.Summary != "" {
		rationaleParts = append(rationaleParts, "Baseline tradeoff: "+eval.TradeoffsVsBaseline.Summary+".")
	}
	if len(eval.MissingInputs) > 0 {
		rationaleParts = append(rationaleParts, "Missing inputs: "+strings.Join(eval.MissingInputs, ", ")+".")
	}
	if len(eval.UnsupportedElections) > 0 {
		rationaleParts = append(rationaleParts, "Unsupported elections: "+strings.Join(eval.UnsupportedElections, ", ")+".")
	}
	rationaleParts = append(rationaleParts, "Proposal draft only; confers zero execution or standing authorization and requires explicit household approval before execution.")
	rationale := truncateStrategyUTF8Bytes(strings.Join(rationaleParts, " "), DecisionRecordMaxRationaleBytes)

	// Build deterministic Alternatives ordered by Rank ascending, StrategyID ascending,
	// capped at DecisionRecordMaxAlternatives (10) so SaveDecisionRecord always succeeds.
	others := make([]StrategyEvaluation, 0, max(0, len(allEvaluations)-1))
	for _, other := range allEvaluations {
		if other.StrategyID == eval.StrategyID {
			continue
		}
		others = append(others, other)
	}
	slices.SortFunc(others, func(a, b StrategyEvaluation) int {
		if c := cmp.Compare(a.Rank, b.Rank); c != 0 {
			return c
		}
		return cmp.Compare(a.StrategyID, b.StrategyID)
	})
	if len(others) > DecisionRecordMaxAlternatives {
		others = others[:DecisionRecordMaxAlternatives]
	}

	pairByOther := make(map[string]StrategyPairwiseTradeoff, len(eval.TradeoffsVsAlternatives))
	for _, pair := range eval.TradeoffsVsAlternatives {
		pairByOther[pair.OtherStrategyID] = pair
	}

	alternatives := make([]DecisionAlternative, 0, len(others))
	for _, other := range others {
		altTitle := truncateStrategyUTF8Bytes(other.StrategyName, DecisionRecordMaxTitleBytes)
		altSummary := truncateStrategyUTF8Bytes(
			fmt.Sprintf("Strategy %s (%d action(s), rank %d, feasible=%t): %s",
				other.StrategyID,
				len(other.ActionIDs),
				other.Rank,
				other.Feasible,
				other.TradeoffsVsBaseline.Summary,
			),
			DecisionRecordMaxSummaryBytes,
		)

		var rejectedReason string
		if !other.Feasible && len(other.Violations) > 0 {
			codes := make([]string, 0, len(other.Violations))
			for _, v := range other.Violations {
				if v.ExcessAmount != nil {
					codes = append(codes, fmt.Sprintf("%s (excess $%s)", v.Code, v.ExcessAmount.String()))
				} else {
					codes = append(codes, v.Code)
				}
			}
			rejectedReason = fmt.Sprintf(
				"Infeasible due to %d blocking constraint violation(s): %s.",
				len(other.Violations),
				strings.Join(codes, "; "),
			)
		} else if pair, ok := pairByOther[other.StrategyID]; ok && pair.Delta.Summary != "" {
			rejectedReason = fmt.Sprintf(
				"Not selected relative to %s (rank %d vs rank %d; %s).",
				eval.StrategyID,
				other.Rank,
				eval.Rank,
				pair.Delta.Summary,
			)
		} else {
			rejectedReason = fmt.Sprintf(
				"Not selected relative to %s (rank %d vs rank %d).",
				eval.StrategyID,
				other.Rank,
				eval.Rank,
			)
		}
		alternatives = append(alternatives, DecisionAlternative{
			Title:          altTitle,
			Summary:        altSummary,
			RejectedReason: truncateStrategyUTF8Bytes(rejectedReason, DecisionRecordMaxSummaryBytes),
		})
	}

	draft := DecisionRecord{
		ID:             id,
		Title:          title,
		Status:         DecisionStatusProposed,
		Category:       DecisionCategoryOther,
		SnapshotDigest: receipt.HouseholdStateDigest,
		ReceiptID:      receipt.IntegrityDigest,
		Summary:        summary,
		Rationale:      rationale,
		Alternatives:   alternatives,
		ApprovedBy:     []string{},
	}
	canon, err := draft.Canonical()
	if err != nil {
		return nil, fmt.Errorf("build strategy decision record draft for %q: %w", eval.StrategyID, err)
	}
	return &canon, nil
}

func buildStrategyDecisionDraftID(strategyID, asOf, strategyDigest string) string {
	candidate := "strategy-" + strategyID + "-" + asOf
	if len(candidate) <= DecisionRecordMaxIDBytes {
		return candidate
	}
	compactDate := strings.ReplaceAll(asOf, "-", "")
	shortHash := strings.TrimPrefix(strategyDigest, "sha256:")
	if len(shortHash) > 8 {
		shortHash = shortHash[:8]
	}
	if shortHash == "" {
		sum := sha256.Sum256([]byte(strategyID + "|" + asOf))
		shortHash = hex.EncodeToString(sum[:4])
	}
	// "strategy-" (9) + truncatedID (<=35) + "-" (1) + shortHash (8) + "-" (1) + compactDate (8) = 62 <= 64
	prefixLen := min(len(strategyID), 35)
	return "strategy-" + strategyID[:prefixLen] + "-" + shortHash + "-" + compactDate
}

func truncateStrategyUTF8Bytes(s string, maxBytes int) string {
	trimmed := strings.TrimSpace(s)
	if len(trimmed) <= maxBytes {
		return trimmed
	}
	if maxBytes <= 3 {
		return trimmed[:maxBytes]
	}
	limit := maxBytes - 3
	n := 0
	for i := range trimmed {
		if i > limit {
			break
		}
		n = i
	}
	if n == 0 && limit < len(trimmed) {
		for len(trimmed) > limit {
			_, size := utf8.DecodeLastRuneInString(trimmed)
			if size <= 0 {
				break
			}
			trimmed = trimmed[:len(trimmed)-size]
		}
		return strings.TrimSpace(trimmed) + "..."
	}
	return strings.TrimSpace(trimmed[:n]) + "..."
}
