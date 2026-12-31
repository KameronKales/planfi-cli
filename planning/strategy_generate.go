package planning

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// StrategyGenerateOptimalityClaim is unconditionally emitted on every
	// GenerateCandidateStrategiesResult (INV-0009-07; never "global_optimum").
	StrategyGenerateOptimalityClaim = "bounded_enumerated_candidates_only"

	// StrategyGenerateDefaultMaxCandidateActions is the default candidate action
	// pool cap when maxCandidateActions is omitted.
	StrategyGenerateDefaultMaxCandidateActions = 8
	// StrategyGenerateMaxCandidateActions is the inclusive hard ceiling for
	// maxCandidateActions.
	StrategyGenerateMaxCandidateActions = 12

	// StrategyGenerateDefaultMaxActionsPerStrategy is the default maximum subset
	// cardinality when maxActionsPerStrategy is omitted.
	StrategyGenerateDefaultMaxActionsPerStrategy = 4
	// StrategyGenerateMaxActionsPerStrategy is the inclusive hard ceiling for
	// maxActionsPerStrategy.
	StrategyGenerateMaxActionsPerStrategy = 6

	// StrategyGenerateDefaultMaxGeneratedStrategies is the default cap on
	// returned generated strategies when maxGeneratedStrategies is omitted.
	StrategyGenerateDefaultMaxGeneratedStrategies = 12
	// StrategyGenerateMaxGeneratedStrategies is the inclusive hard ceiling for
	// maxGeneratedStrategies.
	StrategyGenerateMaxGeneratedStrategies = 32

	// StrategyGenerateDefaultMaxEvaluatedCombinations is the default cap on
	// enumerated candidate combinations evaluated during generation.
	StrategyGenerateDefaultMaxEvaluatedCombinations = 256
	// StrategyGenerateMaxEvaluatedCombinations is the inclusive hard engine
	// ceiling on enumerated candidate combinations (INV-0009-07).
	StrategyGenerateMaxEvaluatedCombinations = 256
)

// StrategySearchSpaceSummary reports exact bounded enumeration accounting for
// GenerateCandidateStrategies (INV-0009-07).
type StrategySearchSpaceSummary struct {
	CandidatePoolCount    int  `json:"candidatePoolCount"`
	TotalPossibleSubsets  int  `json:"totalPossibleSubsets"`
	CombinationsEvaluated int  `json:"combinationsEvaluated"`
	PrunedInfeasibleCount int  `json:"prunedInfeasibleCount"`
	TruncatedByBounds     bool `json:"truncatedByBounds"`
}

// GenerateCandidateStrategiesRequest configures single-snapshot read-only
// bounded deterministic candidate strategy generation and joint evaluation.
type GenerateCandidateStrategiesRequest struct {
	AsOf                          string                               `json:"asOf"`
	Scenario                      string                               `json:"scenario,omitempty"`
	BaselinePlanID                string                               `json:"baselinePlanId,omitempty"`
	CashHorizonThroughMonth       string                               `json:"cashHorizonThroughMonth,omitempty"`
	AlertMaterialityUSD           *USD                                 `json:"alertMaterialityUsd,omitempty"`
	AllocationBandBreachSeverity  StrategyAllocationBandBreachSeverity `json:"allocationBandBreachSeverity,omitempty"`
	FilingStatus                  string                               `json:"filingStatus,omitempty"`
	BaselineTaxableOrdinaryIncome *USD                                 `json:"baselineTaxableOrdinaryIncome,omitempty"`
	TaxpayerBirthDates            map[string]string                    `json:"taxpayerBirthDates,omitempty"`
	PriorYearEmployerFICAWages    map[string]USD                       `json:"priorYearEmployerFICAWages,omitempty"`
	HSACoverageTier               map[string]string                    `json:"hsaCoverageTier,omitempty"`
	YTDBuckets                    []StrategyYTDBucketInput             `json:"ytdBuckets,omitempty"`
	ResourceLimits                []StrategyResourceLimit              `json:"resourceLimits,omitempty"`
	BucketLimits                  []StrategyBucketLimit                `json:"bucketLimits,omitempty"`
	RequiredTaxTreatments         []string                             `json:"requiredTaxTreatments,omitempty"`
	IncludeExtractedActions       *bool                                `json:"includeExtractedActions,omitempty"`
	CustomActions                 []CandidateFinancialAction           `json:"customActions,omitempty"`
	CustomStrategies              []CompositeStrategy                  `json:"customStrategies,omitempty"`
	IncludeDecisionDrafts         bool                                 `json:"includeDecisionDrafts,omitempty"`
	MaxCandidateActions           int                                  `json:"maxCandidateActions,omitempty"`
	MaxActionsPerStrategy         int                                  `json:"maxActionsPerStrategy,omitempty"`
	MaxGeneratedStrategies        int                                  `json:"maxGeneratedStrategies,omitempty"`
	MaxEvaluatedCombinations      int                                  `json:"maxEvaluatedCombinations,omitempty"`
}

// UnmarshalJSON strictly decodes and validates GenerateCandidateStrategiesRequest
// with exact RFC 6901 error pointers.
func (r *GenerateCandidateStrategiesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                          string          `json:"asOf"`
		Scenario                      *string         `json:"scenario,omitempty"`
		BaselinePlanID                *string         `json:"baselinePlanId,omitempty"`
		CashHorizonThroughMonth       *string         `json:"cashHorizonThroughMonth,omitempty"`
		AlertMaterialityUSD           *USD            `json:"alertMaterialityUsd,omitempty"`
		AllocationBandBreachSeverity  *string         `json:"allocationBandBreachSeverity,omitempty"`
		FilingStatus                  *string         `json:"filingStatus,omitempty"`
		BaselineTaxableOrdinaryIncome *USD            `json:"baselineTaxableOrdinaryIncome,omitempty"`
		TaxpayerBirthDates            json.RawMessage `json:"taxpayerBirthDates,omitempty"`
		PriorYearEmployerFICAWages    json.RawMessage `json:"priorYearEmployerFICAWages,omitempty"`
		HSACoverageTier               json.RawMessage `json:"hsaCoverageTier,omitempty"`
		YTDBuckets                    json.RawMessage `json:"ytdBuckets,omitempty"`
		ResourceLimits                json.RawMessage `json:"resourceLimits,omitempty"`
		BucketLimits                  json.RawMessage `json:"bucketLimits,omitempty"`
		RequiredTaxTreatments         json.RawMessage `json:"requiredTaxTreatments,omitempty"`
		IncludeExtractedActions       *bool           `json:"includeExtractedActions,omitempty"`
		CustomActions                 json.RawMessage `json:"customActions,omitempty"`
		CustomStrategies              json.RawMessage `json:"customStrategies,omitempty"`
		IncludeDecisionDrafts         *bool           `json:"includeDecisionDrafts,omitempty"`
		MaxCandidateActions           *int            `json:"maxCandidateActions,omitempty"`
		MaxActionsPerStrategy         *int            `json:"maxActionsPerStrategy,omitempty"`
		MaxGeneratedStrategies        *int            `json:"maxGeneratedStrategies,omitempty"`
		MaxEvaluatedCombinations      *int            `json:"maxEvaluatedCombinations,omitempty"`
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
	customActions, err := decodeStrategyStructSlice[CandidateFinancialAction](wire.CustomActions)
	if err != nil {
		return contractjson.At("customActions", err)
	}
	customStrategies, err := decodeStrategyStructSlice[CompositeStrategy](wire.CustomStrategies)
	if err != nil {
		return contractjson.At("customStrategies", err)
	}

	maxCandidateActions, err := decodeStrategyPositiveBound("maxCandidateActions", wire.MaxCandidateActions, StrategyGenerateMaxCandidateActions)
	if err != nil {
		return err
	}
	maxActionsPerStrategy, err := decodeStrategyPositiveBound("maxActionsPerStrategy", wire.MaxActionsPerStrategy, StrategyGenerateMaxActionsPerStrategy)
	if err != nil {
		return err
	}
	maxGeneratedStrategies, err := decodeStrategyPositiveBound("maxGeneratedStrategies", wire.MaxGeneratedStrategies, StrategyGenerateMaxGeneratedStrategies)
	if err != nil {
		return err
	}
	maxEvaluatedCombinations, err := decodeStrategyPositiveBound("maxEvaluatedCombinations", wire.MaxEvaluatedCombinations, StrategyGenerateMaxEvaluatedCombinations)
	if err != nil {
		return err
	}

	decoded := GenerateCandidateStrategiesRequest{
		AsOf:                          wire.AsOf,
		Scenario:                      scenario,
		BaselinePlanID:                baselinePlanID,
		CashHorizonThroughMonth:       cashThrough,
		AlertMaterialityUSD:           wire.AlertMaterialityUSD,
		AllocationBandBreachSeverity:  StrategyAllocationBandBreachSeverity(allocSeverityStr),
		FilingStatus:                  filingStatus,
		BaselineTaxableOrdinaryIncome: wire.BaselineTaxableOrdinaryIncome,
		TaxpayerBirthDates:            birthDates,
		PriorYearEmployerFICAWages:    priorFICA,
		HSACoverageTier:               hsaTiers,
		YTDBuckets:                    ytdBuckets,
		ResourceLimits:                resourceLimits,
		BucketLimits:                  bucketLimits,
		RequiredTaxTreatments:         reqTreatments,
		IncludeExtractedActions:       wire.IncludeExtractedActions,
		CustomActions:                 customActions,
		CustomStrategies:              customStrategies,
		IncludeDecisionDrafts:         wire.IncludeDecisionDrafts != nil && *wire.IncludeDecisionDrafts,
		MaxCandidateActions:           maxCandidateActions,
		MaxActionsPerStrategy:         maxActionsPerStrategy,
		MaxGeneratedStrategies:        maxGeneratedStrategies,
		MaxEvaluatedCombinations:      maxEvaluatedCombinations,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

func decodeStrategyPositiveBound(field string, ptr *int, ceiling int) (int, error) {
	if ptr == nil {
		return 0, nil
	}
	if *ptr < 1 || *ptr > ceiling {
		return 0, contractjson.At(field, fmt.Errorf("%s must be between 1 and %d", field, ceiling))
	}
	return *ptr, nil
}

func resolveStrategyBound(field string, v, defaultVal, ceiling int) (int, error) {
	if v == 0 {
		return defaultVal, nil
	}
	if v < 1 || v > ceiling {
		return 0, contractjson.At(field, fmt.Errorf("%s must be between 1 and %d", field, ceiling))
	}
	return v, nil
}

// Validate checks GenerateCandidateStrategiesRequest invariants without mutating r.
func (r GenerateCandidateStrategiesRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates and returns a deep-cloned copy of
// GenerateCandidateStrategiesRequest with explicit default bounds applied.
func (r GenerateCandidateStrategiesRequest) Canonical() (GenerateCandidateStrategiesRequest, error) {
	if err := validateStrategyCivilDate(r.AsOf); err != nil {
		return GenerateCandidateStrategiesRequest{}, contractjson.At("asOf", err)
	}
	if r.Scenario != "" {
		if err := validScenarioID(r.Scenario); err != nil {
			return GenerateCandidateStrategiesRequest{}, contractjson.At("scenario", err)
		}
	}
	if r.BaselinePlanID != "" {
		if err := ValidateBaselinePlanID(r.BaselinePlanID); err != nil {
			return GenerateCandidateStrategiesRequest{}, contractjson.At("baselinePlanId", err)
		}
	}
	if r.CashHorizonThroughMonth != "" {
		if err := validateStrategyYearMonth(r.CashHorizonThroughMonth); err != nil {
			return GenerateCandidateStrategiesRequest{}, contractjson.At("cashHorizonThroughMonth", err)
		}
		if r.CashHorizonThroughMonth < r.AsOf[:7] {
			return GenerateCandidateStrategiesRequest{}, contractjson.At("cashHorizonThroughMonth", errors.New("cashHorizonThroughMonth must be on or after asOf month"))
		}
	}
	var alertMat *USD
	if r.AlertMaterialityUSD != nil {
		if r.AlertMaterialityUSD.Cents() < 0 {
			return GenerateCandidateStrategiesRequest{}, contractjson.At("alertMaterialityUsd", errors.New("alertMaterialityUsd must be nonnegative"))
		}
		cp := *r.AlertMaterialityUSD
		alertMat = &cp
	}
	allocSeverity := r.AllocationBandBreachSeverity
	if allocSeverity == "" {
		allocSeverity = StrategyAllocationBreachBlockingOnWorsen
	} else if !allocSeverity.IsValid() {
		return GenerateCandidateStrategiesRequest{}, contractjson.At("allocationBandBreachSeverity", errors.New("allocationBandBreachSeverity must be blocking_on_worsen, warning_only, or always_blocking"))
	}
	if r.FilingStatus != "" && !IsValidTaxYearFilingStatus(r.FilingStatus) {
		return GenerateCandidateStrategiesRequest{}, contractjson.At("filingStatus", fmt.Errorf("unsupported filingStatus %q", r.FilingStatus))
	}
	var baselineIncome *USD
	if r.BaselineTaxableOrdinaryIncome != nil {
		if r.BaselineTaxableOrdinaryIncome.Cents() < 0 {
			return GenerateCandidateStrategiesRequest{}, contractjson.At("baselineTaxableOrdinaryIncome", errors.New("baselineTaxableOrdinaryIncome must be nonnegative"))
		}
		cp := *r.BaselineTaxableOrdinaryIncome
		baselineIncome = &cp
	}

	var birthDates map[string]string
	if len(r.TaxpayerBirthDates) > 0 {
		birthDates = make(map[string]string, len(r.TaxpayerBirthDates))
		for k, v := range r.TaxpayerBirthDates {
			if err := ValidateStrategyID(k); err != nil {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("taxpayerBirthDates", contractjson.At(k, err))
			}
			if err := validateStrategyCivilDate(v); err != nil {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("taxpayerBirthDates", contractjson.At(k, err))
			}
			birthDates[k] = v
		}
	}

	var priorFICA map[string]USD
	if len(r.PriorYearEmployerFICAWages) > 0 {
		priorFICA = make(map[string]USD, len(r.PriorYearEmployerFICAWages))
		for k, v := range r.PriorYearEmployerFICAWages {
			if err := ValidateStrategyID(k); err != nil {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("priorYearEmployerFICAWages", contractjson.At(k, err))
			}
			if v.Cents() < 0 {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("priorYearEmployerFICAWages", contractjson.At(k, errors.New("wages must be nonnegative")))
			}
			priorFICA[k] = v
		}
	}

	var hsaTiers map[string]string
	if len(r.HSACoverageTier) > 0 {
		hsaTiers = make(map[string]string, len(r.HSACoverageTier))
		for k, v := range r.HSACoverageTier {
			if err := ValidateStrategyID(k); err != nil {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("hsaCoverageTier", contractjson.At(k, err))
			}
			if !IsValidStrategyHSACoverageTier(v) {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("hsaCoverageTier", contractjson.At(k, errors.New("hsaCoverageTier must be self_only or family")))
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
				return GenerateCandidateStrategiesRequest{}, contractjson.At("ytdBuckets", contractjson.At(strconv.Itoa(i), err))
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
				return GenerateCandidateStrategiesRequest{}, contractjson.At("resourceLimits", contractjson.At(strconv.Itoa(i), err))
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
				return GenerateCandidateStrategiesRequest{}, contractjson.At("bucketLimits", contractjson.At(strconv.Itoa(i), err))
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
				return GenerateCandidateStrategiesRequest{}, contractjson.At("requiredTaxTreatments", contractjson.At(idx, fmt.Errorf("unsupported requiredTaxTreatment %q", tok)))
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

	maxCandidateActions, err := resolveStrategyBound("maxCandidateActions", r.MaxCandidateActions, StrategyGenerateDefaultMaxCandidateActions, StrategyGenerateMaxCandidateActions)
	if err != nil {
		return GenerateCandidateStrategiesRequest{}, err
	}
	maxActionsPerStrategy, err := resolveStrategyBound("maxActionsPerStrategy", r.MaxActionsPerStrategy, StrategyGenerateDefaultMaxActionsPerStrategy, StrategyGenerateMaxActionsPerStrategy)
	if err != nil {
		return GenerateCandidateStrategiesRequest{}, err
	}
	maxGeneratedStrategies, err := resolveStrategyBound("maxGeneratedStrategies", r.MaxGeneratedStrategies, StrategyGenerateDefaultMaxGeneratedStrategies, StrategyGenerateMaxGeneratedStrategies)
	if err != nil {
		return GenerateCandidateStrategiesRequest{}, err
	}
	maxEvaluatedCombinations, err := resolveStrategyBound("maxEvaluatedCombinations", r.MaxEvaluatedCombinations, StrategyGenerateDefaultMaxEvaluatedCombinations, StrategyGenerateMaxEvaluatedCombinations)
	if err != nil {
		return GenerateCandidateStrategiesRequest{}, err
	}

	includeExtracted := true
	if r.IncludeExtractedActions != nil {
		includeExtracted = *r.IncludeExtractedActions
	}
	includeExtractedCopy := includeExtracted

	var canonActions []CandidateFinancialAction
	if len(r.CustomActions) > 0 {
		canonActions, err = ValidateCandidateActionCatalog(r.CustomActions)
		if err != nil {
			return GenerateCandidateStrategiesRequest{}, contractjson.At("customActions", err)
		}
	}

	if len(r.CustomStrategies) > StrategyMaxStrategiesPerRequest {
		return GenerateCandidateStrategiesRequest{}, contractjson.At("customStrategies", fmt.Errorf("customStrategies exceeds maximum of %d entries", StrategyMaxStrategiesPerRequest))
	}
	var canonStrategies []CompositeStrategy
	if len(r.CustomStrategies) > 0 {
		seenStrategyIDs := make(map[string]struct{}, len(r.CustomStrategies))
		canonStrategies = make([]CompositeStrategy, len(r.CustomStrategies))
		for i, st := range r.CustomStrategies {
			idx := strconv.Itoa(i)
			cs, err := st.Canonical()
			if err != nil {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("customStrategies", contractjson.At(idx, err))
			}
			if _, dup := seenStrategyIDs[cs.ID]; dup {
				return GenerateCandidateStrategiesRequest{}, contractjson.At("customStrategies", contractjson.At(idx, contractjson.At("id", fmt.Errorf("duplicate strategy id %q", cs.ID))))
			}
			seenStrategyIDs[cs.ID] = struct{}{}
			canonStrategies[i] = cs
		}
	}

	return GenerateCandidateStrategiesRequest{
		AsOf:                          r.AsOf,
		Scenario:                      r.Scenario,
		BaselinePlanID:                r.BaselinePlanID,
		CashHorizonThroughMonth:       r.CashHorizonThroughMonth,
		AlertMaterialityUSD:           alertMat,
		AllocationBandBreachSeverity:  allocSeverity,
		FilingStatus:                  r.FilingStatus,
		BaselineTaxableOrdinaryIncome: baselineIncome,
		TaxpayerBirthDates:            birthDates,
		PriorYearEmployerFICAWages:    priorFICA,
		HSACoverageTier:               hsaTiers,
		YTDBuckets:                    ytdBuckets,
		ResourceLimits:                resourceLimits,
		BucketLimits:                  bucketLimits,
		RequiredTaxTreatments:         reqTreatments,
		IncludeExtractedActions:       &includeExtractedCopy,
		CustomActions:                 canonActions,
		CustomStrategies:              canonStrategies,
		IncludeDecisionDrafts:         r.IncludeDecisionDrafts,
		MaxCandidateActions:           maxCandidateActions,
		MaxActionsPerStrategy:         maxActionsPerStrategy,
		MaxGeneratedStrategies:        maxGeneratedStrategies,
		MaxEvaluatedCombinations:      maxEvaluatedCombinations,
	}, nil
}

// GenerateCandidateStrategiesResult is the read-only single-snapshot output of
// (*Household).GenerateCandidateStrategies (INV-0009-05, INV-0009-06,
// INV-0009-07).
type GenerateCandidateStrategiesResult struct {
	AsOf                 string                     `json:"asOf"`
	HouseholdStateDigest string                     `json:"householdStateDigest"`
	TaxRulesVersion      string                     `json:"taxRulesVersion"`
	MandateRevision      Revision                   `json:"mandateRevision,omitempty"`
	BaselinePlanRevision Revision                   `json:"baselinePlanRevision,omitempty"`
	OptimalityClaim      string                     `json:"optimalityClaim"`
	RankingBasis         []string                   `json:"rankingBasis"`
	SearchSpaceSummary   StrategySearchSpaceSummary `json:"searchSpaceSummary"`
	Baseline             StrategyBaselineSummary    `json:"baseline"`
	CandidateActions     []CandidateFinancialAction `json:"candidateActions"`
	GeneratedStrategies  []CompositeStrategy        `json:"generatedStrategies"`
	Evaluations          []StrategyEvaluation       `json:"evaluations"`
	Receipt              *StrategyEvaluationReceipt `json:"receipt,omitempty"`
}

// GenerateCandidateStrategies extracts candidate actions (from OpportunityBrief
// and EvaluateGoalFeasibility), merges optional caller customActions, performs
// bounded deterministic bitmask/lexicographic subset enumeration with immediate
// pruning (incompatibleWith, dependsOn, and upfront household-cash sum), and
// evaluates all surviving bundles plus optional caller customStrategies
// verbatim through evaluateCompositeStrategiesTx inside ONE read-only
// h.db.View snapshot with zero storage writes (INV-0009-05, INV-0009-06,
// INV-0009-07).
func (h *Household) GenerateCandidateStrategies(
	ctx context.Context,
	req GenerateCandidateStrategiesRequest,
) (GenerateCandidateStrategiesResult, error) {
	if err := ctx.Err(); err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}
	canon, err := req.Canonical()
	if err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}
	return transaction(ctx, h.db.View, func(tx household.Reader) (GenerateCandidateStrategiesResult, error) {
		return generateCandidateStrategiesTx(ctx, tx, h.path, canon)
	})
}

func generateCandidateStrategiesTx(
	ctx context.Context,
	tx household.Reader,
	dbPath string,
	req GenerateCandidateStrategiesRequest,
) (GenerateCandidateStrategiesResult, error) {
	if err := ctx.Err(); err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}
	if tx == nil {
		return GenerateCandidateStrategiesResult{}, contractjson.Invalid(errors.New("household reader is required"))
	}
	canon, err := req.Canonical()
	if err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}
	effectiveThroughMonth, err := strategyEffectiveCashHorizonThroughMonth(canon.AsOf, canon.CashHorizonThroughMonth)
	if err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}

	state, err := stateSummaryTx(tx)
	if err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}

	// (1) Merge caller customActions with extractCandidateActionsTx in the exact
	// same read-only snapshot. Caller customActions take precedence on matching ID.
	mergedActions := slices.Clone(canon.CustomActions)
	var extractMissing []string
	truncatedByBounds := false

	includeExtracted := canon.IncludeExtractedActions == nil || *canon.IncludeExtractedActions
	if includeExtracted {
		extRes, err := extractCandidateActionsTx(ctx, tx, dbPath, ExtractCandidateActionsRequest{
			AsOf:                    canon.AsOf,
			Scenario:                canon.Scenario,
			BaselinePlanID:          canon.BaselinePlanID,
			CashHorizonThroughMonth: effectiveThroughMonth,
			AlertMaterialityUSD:     canon.AlertMaterialityUSD,
		})
		if err != nil {
			return GenerateCandidateStrategiesResult{}, err
		}
		extractMissing = extRes.MissingInputs
		existingIDs := make(map[string]struct{}, len(mergedActions))
		for _, act := range mergedActions {
			existingIDs[act.ID] = struct{}{}
		}
		for _, extAct := range extRes.Actions {
			if _, exists := existingIDs[extAct.ID]; exists {
				continue
			}
			if len(mergedActions) >= StrategyMaxActionsPerRequest {
				truncatedByBounds = true
				break
			}
			existingIDs[extAct.ID] = struct{}{}
			mergedActions = append(mergedActions, extAct)
		}
	}

	if len(mergedActions) > 0 {
		mergedActions, err = ValidateCandidateActionCatalog(mergedActions)
		if err != nil {
			return GenerateCandidateStrategiesResult{}, contractjson.At("customActions", err)
		}
	} else {
		mergedActions = []CandidateFinancialAction{}
	}

	actionByID := make(map[string]CandidateFinancialAction, len(mergedActions))
	for _, act := range mergedActions {
		actionByID[act.ID] = act
	}
	for i, st := range canon.CustomStrategies {
		for j, aid := range st.ActionIDs {
			if _, ok := actionByID[aid]; !ok {
				return GenerateCandidateStrategiesResult{}, contractjson.At(
					"customStrategies",
					contractjson.At(strconv.Itoa(i), contractjson.At("actionIds", contractjson.At(strconv.Itoa(j), fmt.Errorf("action id %q is not in candidate action catalog", aid)))),
				)
			}
		}
	}

	// (2) Hydrate read-only resource snapshot once for sound single-dollar
	// upfront cash pre-pruning (and empty-strategy baseline reporting).
	resSnap, err := hydrateStrategyResourceSnapshotTx(ctx, tx, dbPath, canon.AsOf, canon.BaselinePlanID, effectiveThroughMonth)
	if err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}
	deployCashVal, deployCashKnown := resSnap.deployableCash.Value()

	// (3) Select deterministic candidate pool bounded by MaxCandidateActions.
	pool := mergedActions
	if len(pool) > canon.MaxCandidateActions {
		pool = pool[:canon.MaxCandidateActions]
		truncatedByBounds = true
	}

	// Reserve caller custom strategy IDs so generated IDs can never collide.
	usedStrategyIDs := make(map[string]struct{}, len(canon.CustomStrategies)+canon.MaxEvaluatedCombinations)
	for _, cs := range canon.CustomStrategies {
		usedStrategyIDs[cs.ID] = struct{}{}
	}

	enumerated, searchSummary := enumerateCandidateStrategies(
		pool,
		canon.MaxActionsPerStrategy,
		canon.MaxEvaluatedCombinations,
		deployCashKnown,
		deployCashVal.Cents(),
		usedStrategyIDs,
	)
	if truncatedByBounds {
		searchSummary.TruncatedByBounds = true
	}

	// (4) If zero strategies exist (empty pool or all pruned, and zero
	// customStrategies), emit baseline + empty evaluations with nil receipt.
	if len(enumerated) == 0 && len(canon.CustomStrategies) == 0 {
		taxSnap, err := hydrateStrategyTaxBucketSnapshotTx(ctx, tx, canon.AsOf)
		if err != nil {
			return GenerateCandidateStrategiesResult{}, err
		}
		baseReq := buildEvaluateReqFromGenerate(canon, effectiveThroughMonth, mergedActions, nil, false)
		baseline, err := buildStrategyBaselineSummary(resSnap, taxSnap, baseReq, extractMissing)
		if err != nil {
			return GenerateCandidateStrategiesResult{}, err
		}
		return GenerateCandidateStrategiesResult{
			AsOf:                 canon.AsOf,
			HouseholdStateDigest: state.Digest,
			TaxRulesVersion:      taxSnap.taxRulesVersion,
			MandateRevision:      resSnap.mandateRevision,
			BaselinePlanRevision: resSnap.baselinePlanRevision,
			OptimalityClaim:      StrategyGenerateOptimalityClaim,
			RankingBasis:         DefaultStrategyRankingBasis(),
			SearchSpaceSummary:   searchSummary,
			Baseline:             baseline,
			CandidateActions:     mergedActions,
			GeneratedStrategies:  []CompositeStrategy{},
			Evaluations:          []StrategyEvaluation{},
			Receipt:              nil,
		}, nil
	}

	// (5) Evaluate every candidate bundle verbatim through
	// evaluateCompositeStrategiesTx (zero duplicate evaluator logic).
	generatedCap := min(canon.MaxGeneratedStrategies, StrategyMaxStrategiesPerRequest-len(canon.CustomStrategies))
	if generatedCap < 0 {
		generatedCap = 0
	}

	type scoredStrategy struct {
		strategy    CompositeStrategy
		evaluation  StrategyEvaluation
		isGenerated bool
	}

	evaluateBatch := func(batch []CompositeStrategy, includeDrafts bool) (EvaluateCompositeStrategiesResult, error) {
		evalReq := buildEvaluateReqFromGenerate(canon, effectiveThroughMonth, mergedActions, batch, includeDrafts)
		return evaluateCompositeStrategiesTx(ctx, tx, dbPath, evalReq)
	}

	var selectedGenerated []scoredStrategy
	if len(enumerated) > 0 {
		if generatedCap == 0 {
			searchSummary.CombinationsEvaluated = 0
			searchSummary.TruncatedByBounds = true
		} else {
			scoredGen := make([]scoredStrategy, 0, len(enumerated))
			for start := 0; start < len(enumerated); start += StrategyMaxStrategiesPerRequest {
				end := min(start+StrategyMaxStrategiesPerRequest, len(enumerated))
				batch := enumerated[start:end]
				batchRes, err := evaluateBatch(batch, false)
				if err != nil {
					return GenerateCandidateStrategiesResult{}, err
				}
				for i, ev := range batchRes.Evaluations {
					scoredGen = append(scoredGen, scoredStrategy{
						strategy:    batch[i],
						evaluation:  ev,
						isGenerated: true,
					})
				}
			}
			slices.SortFunc(scoredGen, func(a, b scoredStrategy) int {
				return compareStrategyEvaluationsForRank(a.evaluation, b.evaluation)
			})
			if len(scoredGen) > generatedCap {
				scoredGen = scoredGen[:generatedCap]
				searchSummary.TruncatedByBounds = true
			}
			selectedGenerated = scoredGen
		}
	}

	scoredAll := make([]scoredStrategy, 0, len(selectedGenerated)+len(canon.CustomStrategies))
	scoredAll = append(scoredAll, selectedGenerated...)

	if len(canon.CustomStrategies) > 0 {
		customRes, err := evaluateBatch(canon.CustomStrategies, false)
		if err != nil {
			return GenerateCandidateStrategiesResult{}, err
		}
		for i, ev := range customRes.Evaluations {
			scoredAll = append(scoredAll, scoredStrategy{
				strategy:    canon.CustomStrategies[i],
				evaluation:  ev,
				isGenerated: false,
			})
		}
		slices.SortFunc(scoredAll, func(a, b scoredStrategy) int {
			return compareStrategyEvaluationsForRank(a.evaluation, b.evaluation)
		})
	}

	finalStrategies := make([]CompositeStrategy, len(scoredAll))
	finalGenerated := make([]CompositeStrategy, 0, len(selectedGenerated))
	for i, item := range scoredAll {
		finalStrategies[i] = item.strategy
		if item.isGenerated {
			finalGenerated = append(finalGenerated, item.strategy)
		}
	}

	// (6) Run ONE final verbatim evaluateCompositeStrategiesTx call over the
	// exact selected set (<= 32 strategies) so pairwise tradeoffs, 1..N ranks,
	// opt-in C6 DecisionRecord drafts, and the bound StrategyEvaluationReceipt/v1
	// cover all returned evaluations consistently.
	finalRes, err := evaluateBatch(finalStrategies, canon.IncludeDecisionDrafts)
	if err != nil {
		return GenerateCandidateStrategiesResult{}, err
	}

	if len(extractMissing) > 0 {
		combinedMissing := make([]string, 0, len(finalRes.Baseline.MissingInputs)+len(extractMissing))
		combinedMissing = append(combinedMissing, finalRes.Baseline.MissingInputs...)
		combinedMissing = append(combinedMissing, extractMissing...)
		finalRes.Baseline.MissingInputs = nonNilSortedStrings(combinedMissing)
	}

	receiptCopy := finalRes.Receipt
	return GenerateCandidateStrategiesResult{
		AsOf:                 finalRes.AsOf,
		HouseholdStateDigest: finalRes.HouseholdStateDigest,
		TaxRulesVersion:      finalRes.TaxRulesVersion,
		MandateRevision:      finalRes.MandateRevision,
		BaselinePlanRevision: finalRes.BaselinePlanRevision,
		OptimalityClaim:      StrategyGenerateOptimalityClaim,
		RankingBasis:         finalRes.RankingBasis,
		SearchSpaceSummary:   searchSummary,
		Baseline:             finalRes.Baseline,
		CandidateActions:     mergedActions,
		GeneratedStrategies:  finalGenerated,
		Evaluations:          finalRes.Evaluations,
		Receipt:              &receiptCopy,
	}, nil
}

func buildEvaluateReqFromGenerate(
	canon GenerateCandidateStrategiesRequest,
	effectiveThroughMonth string,
	mergedActions []CandidateFinancialAction,
	strategies []CompositeStrategy,
	includeDecisionDrafts bool,
) EvaluateCompositeStrategiesRequest {
	includeBaselineFlag := len(mergedActions) == 0 && len(strategies) > 0
	return EvaluateCompositeStrategiesRequest{
		AsOf:                              canon.AsOf,
		BaselinePlanID:                    canon.BaselinePlanID,
		CashHorizonThroughMonth:           effectiveThroughMonth,
		AllocationBandBreachSeverity:      canon.AllocationBandBreachSeverity,
		FilingStatus:                      canon.FilingStatus,
		BaselineTaxableOrdinaryIncome:     canon.BaselineTaxableOrdinaryIncome,
		TaxpayerBirthDates:                canon.TaxpayerBirthDates,
		PriorYearEmployerFICAWages:        canon.PriorYearEmployerFICAWages,
		HSACoverageTier:                   canon.HSACoverageTier,
		YTDBuckets:                        canon.YTDBuckets,
		ResourceLimits:                    canon.ResourceLimits,
		BucketLimits:                      canon.BucketLimits,
		RequiredTaxTreatments:             canon.RequiredTaxTreatments,
		Actions:                           mergedActions,
		Strategies:                        strategies,
		IncludeBaselineOpportunityActions: includeBaselineFlag,
		IncludeDecisionDrafts:             includeDecisionDrafts,
	}
}

// compareStrategyEvaluationsForRank mirrors assignStrategyRanks verbatim using
// DefaultStrategyRankingBasis [feasible_desc, blocking_violations_asc,
// goal_shortfall_reduction_desc, net_worth_impact_desc, strategy_id_asc].
func compareStrategyEvaluationsForRank(a, b StrategyEvaluation) int {
	if a.Feasible != b.Feasible {
		if a.Feasible {
			return -1
		}
		return 1
	}
	if c := cmp.Compare(len(a.Violations), len(b.Violations)); c != 0 {
		return c
	}
	if c := compareBalanceDesc(a.TradeoffsVsBaseline.TotalGoalShortfallReduction, b.TradeoffsVsBaseline.TotalGoalShortfallReduction); c != 0 {
		return c
	}
	if c := compareBalanceDesc(a.NetWorthImpact, b.NetWorthImpact); c != 0 {
		return c
	}
	return cmp.Compare(a.StrategyID, b.StrategyID)
}

// enumerateCandidateStrategies performs deterministic cardinality-ordered
// bitmask/lexicographic subset enumeration over pool (size <= 12) with
// immediate pruning on incompatibleWith, dependsOn (missing or cyclic), and
// net upfront household-cash sum against known deployableCash.
func enumerateCandidateStrategies(
	pool []CandidateFinancialAction,
	maxActionsPerStrategy int,
	maxEvaluatedCombinations int,
	deployCashKnown bool,
	deployCashCents int64,
	usedStrategyIDs map[string]struct{},
) ([]CompositeStrategy, StrategySearchSpaceSummary) {
	n := len(pool)
	if n == 0 {
		return nil, StrategySearchSpaceSummary{}
	}

	totalPossible := (1 << n) - 1
	maxK := min(n, maxActionsPerStrategy)
	truncated := maxK < n

	poolIndex := make(map[string]int, n)
	for i, act := range pool {
		poolIndex[act.ID] = i
	}

	incompatMask := make([]uint16, n)
	depMask := make([]uint16, n)
	hasExternalDep := make([]bool, n)
	hasUpfrontCash := make([]bool, n)
	netUpfrontCashCents := make([]int64, n)
	cashOverflowAction := make([]bool, n)

	for i := 0; i < n; i++ {
		for j := i + 1; j < n; j++ {
			if AreActionsIncompatible(pool[i], pool[j]) {
				incompatMask[i] |= uint16(1) << j
				incompatMask[j] |= uint16(1) << i
			}
		}
		for _, depID := range pool[i].DependsOn {
			idx, ok := poolIndex[depID]
			if !ok {
				hasExternalDep[i] = true
			} else {
				depMask[i] |= uint16(1) << idx
			}
		}
		var sumCents int64
		for _, eff := range pool[i].ResourceEffects {
			if eff.ResourceRef != StrategyResourceHouseholdCash || eff.Timing != StrategyTimingUpfront {
				continue
			}
			hasUpfrontCash[i] = true
			var err error
			if eff.Direction == StrategyDirectionDebit {
				sumCents, err = checkedAdd64(sumCents, eff.Amount.Cents())
			} else {
				sumCents, err = checkedSub64(sumCents, eff.Amount.Cents())
			}
			if err != nil {
				cashOverflowAction[i] = true
				break
			}
		}
		netUpfrontCashCents[i] = sumCents
	}

	candidates := make([]CompositeStrategy, 0, min(totalPossible, maxEvaluatedCombinations))
	pruned := 0
	stoppedByLimit := false

	chosen := make([]int, 0, maxK)
	var visit func(start, targetK int, mask uint16)
	visit = func(start, targetK int, mask uint16) {
		if stoppedByLimit {
			return
		}
		if len(chosen) == targetK {
			// Immediate prune #1: incompatibleWith.
			for _, idx := range chosen {
				if (mask & incompatMask[idx]) != 0 {
					pruned++
					return
				}
			}
			// Immediate prune #2: dependsOn (missing dependency or dependency cycle).
			for _, idx := range chosen {
				if hasExternalDep[idx] || (depMask[idx]&mask) != depMask[idx] {
					pruned++
					return
				}
			}
			if subsetHasDependencyCycle(chosen, depMask) {
				pruned++
				return
			}
			// Immediate prune #3: single-dollar upfront household-cash sum.
			if deployCashKnown {
				var (
					anyCash  bool
					sumCents int64
					overflow bool
				)
				for _, idx := range chosen {
					if !hasUpfrontCash[idx] {
						continue
					}
					anyCash = true
					if cashOverflowAction[idx] {
						overflow = true
						break
					}
					var err error
					sumCents, err = checkedAdd64(sumCents, netUpfrontCashCents[idx])
					if err != nil {
						overflow = true
						break
					}
				}
				if anyCash && (overflow || sumCents > deployCashCents) {
					pruned++
					return
				}
			}

			if len(candidates) >= maxEvaluatedCombinations {
				truncated = true
				stoppedByLimit = true
				return
			}

			actionIDs := make([]string, len(chosen))
			for i, idx := range chosen {
				actionIDs[i] = pool[idx].ID
			}
			candidates = append(candidates, buildGeneratedCompositeStrategy(actionIDs, usedStrategyIDs))
			return
		}

		need := targetK - len(chosen)
		for i := start; i <= n-need; i++ {
			chosen = append(chosen, i)
			visit(i+1, targetK, mask|(uint16(1)<<i))
			chosen = chosen[:len(chosen)-1]
			if stoppedByLimit {
				return
			}
		}
	}

	for k := 1; k <= maxK && !stoppedByLimit; k++ {
		visit(0, k, 0)
	}

	return candidates, StrategySearchSpaceSummary{
		CandidatePoolCount:    n,
		TotalPossibleSubsets:  totalPossible,
		CombinationsEvaluated: len(candidates),
		PrunedInfeasibleCount: pruned,
		TruncatedByBounds:     truncated,
	}
}

func subsetHasDependencyCycle(chosen []int, depMask []uint16) bool {
	if len(chosen) < 2 {
		return false
	}
	var resolved uint16
	for pass := 0; pass < len(chosen); pass++ {
		progressed := false
		for _, idx := range chosen {
			bit := uint16(1) << idx
			if (resolved & bit) != 0 {
				continue
			}
			if (depMask[idx] &^ resolved) == 0 {
				resolved |= bit
				progressed = true
			}
		}
		if !progressed {
			break
		}
	}
	var all uint16
	for _, idx := range chosen {
		all |= uint16(1) << idx
	}
	return resolved != all
}

func buildGeneratedCompositeStrategy(actionIDs []string, usedIDs map[string]struct{}) CompositeStrategy {
	sum := sha256.Sum256([]byte(strings.Join(actionIDs, "\x00")))
	baseID := "gen-" + hex.EncodeToString(sum[:6])
	id := allocateStrategyActionID(baseID, usedIDs)
	name := sanitizeStrategyText("Generated ("+strings.Join(actionIDs, " + ")+")", StrategyMaxTitleBytes)
	desc := fmt.Sprintf("Bounded generated composite strategy combining %d candidate action(s).", len(actionIDs))
	return CompositeStrategy{
		ID:          id,
		Name:        name,
		Description: desc,
		ActionIDs:   actionIDs,
	}
}
