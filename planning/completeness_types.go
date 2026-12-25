package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

const (
	// 10 canonical CompletenessStatus values.
	CompletenessStatusCompleteReconciled               = "complete_reconciled"
	CompletenessStatusCompleteWithAuthorizedExceptions = "complete_with_authorized_exceptions"
	CompletenessStatusAwaitingSettlement               = "awaiting_settlement"
	CompletenessStatusAwaitingSync                     = "awaiting_sync"
	CompletenessStatusMissingCoverage                  = "missing_coverage"
	CompletenessStatusStale                            = "stale"
	CompletenessStatusUnreconciled                     = "unreconciled"
	CompletenessStatusAmbiguous                        = "ambiguous"
	CompletenessStatusUnsupported                      = "unsupported"
	CompletenessStatusPolicyExcluded                   = "policy_excluded"

	// 8 canonical CompletenessDomain values.
	CompletenessDomainCheckingSavings = "checking_savings"
	CompletenessDomainCreditCards     = "credit_cards"
	CompletenessDomainBrokerage       = "brokerage"
	CompletenessDomainRetirement      = "retirement"
	CompletenessDomainHSA             = "hsa"
	CompletenessDomainPayroll         = "payroll"
	CompletenessDomainLoans           = "loans"
	CompletenessDomainBudget          = "budget"

	// Request option defaults and inclusive bounds.
	DefaultCompletenessMaxTransferDayDelta        = defaultCrossAccountMaxTransferDayDelta
	MaxCompletenessMaxTransferDayDelta            = maxCrossAccountTransferDayDelta
	DefaultCompletenessMaxPayrollContributionDays = defaultCrossAccountMaxPayrollDays
	MaxCompletenessMaxPayrollContributionDays     = maxCrossAccountPayrollDays
	DefaultCompletenessQuoteMaxAgeDays            = DefaultMonthlyCloseQuoteMaxAgeDays
	MaxCompletenessQuoteMaxAgeDays                = MaxMonthlyCloseQuoteMaxAgeDays

	completenessMaxFilterEntries = 256
)

var canonicalCompletenessDomains = []string{
	CompletenessDomainCheckingSavings,
	CompletenessDomainCreditCards,
	CompletenessDomainBrokerage,
	CompletenessDomainRetirement,
	CompletenessDomainHSA,
	CompletenessDomainPayroll,
	CompletenessDomainLoans,
	CompletenessDomainBudget,
}

// IsValidCompletenessStatus reports whether status is one of the 10 canonical
// whole-household completeness states.
func IsValidCompletenessStatus(status string) bool {
	switch status {
	case CompletenessStatusCompleteReconciled,
		CompletenessStatusCompleteWithAuthorizedExceptions,
		CompletenessStatusAwaitingSettlement,
		CompletenessStatusAwaitingSync,
		CompletenessStatusMissingCoverage,
		CompletenessStatusStale,
		CompletenessStatusUnreconciled,
		CompletenessStatusAmbiguous,
		CompletenessStatusUnsupported,
		CompletenessStatusPolicyExcluded:
		return true
	default:
		return false
	}
}

// IsCompletenessStatusCloseReady reports whether status permits monthly close
// (complete_reconciled, complete_with_authorized_exceptions, or policy_excluded).
func IsCompletenessStatusCloseReady(status string) bool {
	switch status {
	case CompletenessStatusCompleteReconciled,
		CompletenessStatusCompleteWithAuthorizedExceptions,
		CompletenessStatusPolicyExcluded:
		return true
	default:
		return false
	}
}

// IsValidCompletenessDomain reports whether domain is one of the 8 canonical
// household completeness domains.
func IsValidCompletenessDomain(domain string) bool {
	switch domain {
	case CompletenessDomainCheckingSavings,
		CompletenessDomainCreditCards,
		CompletenessDomainBrokerage,
		CompletenessDomainRetirement,
		CompletenessDomainHSA,
		CompletenessDomainPayroll,
		CompletenessDomainLoans,
		CompletenessDomainBudget:
		return true
	default:
		return false
	}
}

func completenessDomainOrderIndex(domain string) int {
	for i, d := range canonicalCompletenessDomains {
		if d == domain {
			return i
		}
	}
	return len(canonicalCompletenessDomains)
}

// perTargetStatusRank returns the strict per-target 10-state precedence rank
// (lower integer = higher precedence):
//
//	policy_excluded > unsupported > missing_coverage > stale > awaiting_sync >
//	awaiting_settlement > ambiguous > unreconciled >
//	complete_with_authorized_exceptions > complete_reconciled
func perTargetStatusRank(status string) int {
	switch status {
	case CompletenessStatusPolicyExcluded:
		return 1
	case CompletenessStatusUnsupported:
		return 2
	case CompletenessStatusMissingCoverage:
		return 3
	case CompletenessStatusStale:
		return 4
	case CompletenessStatusAwaitingSync:
		return 5
	case CompletenessStatusAwaitingSettlement:
		return 6
	case CompletenessStatusAmbiguous:
		return 7
	case CompletenessStatusUnreconciled:
		return 8
	case CompletenessStatusCompleteWithAuthorizedExceptions:
		return 9
	case CompletenessStatusCompleteReconciled:
		return 10
	default:
		return 100
	}
}

// rollupStatusRank returns the strict overall and domain rollup precedence rank
// (lower integer = worst / highest-precedence rollup state):
//
//	unreconciled > ambiguous > missing_coverage > stale > awaiting_sync >
//	awaiting_settlement > unsupported > complete_with_authorized_exceptions >
//	complete_reconciled > policy_excluded
func rollupStatusRank(status string) int {
	switch status {
	case CompletenessStatusUnreconciled:
		return 1
	case CompletenessStatusAmbiguous:
		return 2
	case CompletenessStatusMissingCoverage:
		return 3
	case CompletenessStatusStale:
		return 4
	case CompletenessStatusAwaitingSync:
		return 5
	case CompletenessStatusAwaitingSettlement:
		return 6
	case CompletenessStatusUnsupported:
		return 7
	case CompletenessStatusCompleteWithAuthorizedExceptions:
		return 8
	case CompletenessStatusCompleteReconciled:
		return 9
	case CompletenessStatusPolicyExcluded:
		return 10
	default:
		return 100
	}
}

func worseRollupStatus(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if rollupStatusRank(a) <= rollupStatusRank(b) {
		return a
	}
	return b
}

func higherPerTargetStatus(a, b string) string {
	if a == "" {
		return b
	}
	if b == "" {
		return a
	}
	if perTargetStatusRank(a) <= perTargetStatusRank(b) {
		return a
	}
	return b
}

// FinancialCompletenessRequest selects a civil-date period, bi-temporal asOf
// date, optional domain/target filters and policy exclusions, and matching /
// freshness tolerances for read-only whole-household completeness assessment.
type FinancialCompletenessRequest struct {
	Period                     DateRange         `json:"period"`
	AsOf                       string            `json:"asOf"`
	Domains                    []string          `json:"domains,omitempty"`
	Targets                    []SourceTargetRef `json:"targets,omitempty"`
	ExcludedDomains            []string          `json:"excludedDomains,omitempty"`
	ExcludedTargets            []SourceTargetRef `json:"excludedTargets,omitempty"`
	MaxTransferDayDelta        *int              `json:"maxTransferDayDelta,omitempty"`
	MaxPayrollContributionDays *int              `json:"maxPayrollContributionDays,omitempty"`
	MaxTransferFee             *USD              `json:"maxTransferFee,omitempty"`
	QuoteMaxAgeDays            *int              `json:"quoteMaxAgeDays,omitempty"`
}

// UnmarshalJSON strictly decodes FinancialCompletenessRequest, rejecting
// unknown fields, duplicate keys, nulls, invalid dates, unknown domains or
// target refs, and out-of-range options with RFC 6901 JSON Pointer errors.
func (r *FinancialCompletenessRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Period                     DateRange       `json:"period"`
		AsOf                       string          `json:"asOf"`
		Domains                    json.RawMessage `json:"domains,omitempty"`
		Targets                    json.RawMessage `json:"targets,omitempty"`
		ExcludedDomains            json.RawMessage `json:"excludedDomains,omitempty"`
		ExcludedTargets            json.RawMessage `json:"excludedTargets,omitempty"`
		MaxTransferDayDelta        *int            `json:"maxTransferDayDelta,omitempty"`
		MaxPayrollContributionDays *int            `json:"maxPayrollContributionDays,omitempty"`
		MaxTransferFee             *USD            `json:"maxTransferFee,omitempty"`
		QuoteMaxAgeDays            *int            `json:"quoteMaxAgeDays,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	domains, err := decodeStrictStringSlice(wire.Domains)
	if err != nil {
		return contractjson.At("domains", err)
	}
	targets, err := decodeStrictSlice[SourceTargetRef](wire.Targets)
	if err != nil {
		return contractjson.At("targets", err)
	}
	excludedDomains, err := decodeStrictStringSlice(wire.ExcludedDomains)
	if err != nil {
		return contractjson.At("excludedDomains", err)
	}
	excludedTargets, err := decodeStrictSlice[SourceTargetRef](wire.ExcludedTargets)
	if err != nil {
		return contractjson.At("excludedTargets", err)
	}
	decoded := FinancialCompletenessRequest{
		Period:                     wire.Period,
		AsOf:                       wire.AsOf,
		Domains:                    domains,
		Targets:                    targets,
		ExcludedDomains:            excludedDomains,
		ExcludedTargets:            excludedTargets,
		MaxTransferDayDelta:        wire.MaxTransferDayDelta,
		MaxPayrollContributionDays: wire.MaxPayrollContributionDays,
		MaxTransferFee:             wire.MaxTransferFee,
		QuoteMaxAgeDays:            wire.QuoteMaxAgeDays,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks all FinancialCompletenessRequest invariants without mutating r.
func (r FinancialCompletenessRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned copy with deduplicated,
// deterministically sorted filter and exclusion slices.
func (r FinancialCompletenessRequest) Canonical() (FinancialCompletenessRequest, error) {
	if err := r.Period.Validate(); err != nil {
		return FinancialCompletenessRequest{}, contractjson.At("period", err)
	}
	if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
		return FinancialCompletenessRequest{}, contractjson.At("asOf", err)
	}

	domainsOut, err := canonicalizeCompletenessDomains("domains", r.Domains)
	if err != nil {
		return FinancialCompletenessRequest{}, err
	}
	targetsOut, err := canonicalizeCompletenessTargetRefs("targets", r.Targets)
	if err != nil {
		return FinancialCompletenessRequest{}, err
	}
	excludedDomainsOut, err := canonicalizeCompletenessDomains("excludedDomains", r.ExcludedDomains)
	if err != nil {
		return FinancialCompletenessRequest{}, err
	}
	excludedTargetsOut, err := canonicalizeCompletenessTargetRefs("excludedTargets", r.ExcludedTargets)
	if err != nil {
		return FinancialCompletenessRequest{}, err
	}

	if r.MaxTransferDayDelta != nil {
		if *r.MaxTransferDayDelta < 0 || *r.MaxTransferDayDelta > MaxCompletenessMaxTransferDayDelta {
			return FinancialCompletenessRequest{}, contractjson.At("maxTransferDayDelta",
				fmt.Errorf("maxTransferDayDelta must be between 0 and %d inclusive", MaxCompletenessMaxTransferDayDelta))
		}
	}
	if r.MaxPayrollContributionDays != nil {
		if *r.MaxPayrollContributionDays < 0 || *r.MaxPayrollContributionDays > MaxCompletenessMaxPayrollContributionDays {
			return FinancialCompletenessRequest{}, contractjson.At("maxPayrollContributionDays",
				fmt.Errorf("maxPayrollContributionDays must be between 0 and %d inclusive", MaxCompletenessMaxPayrollContributionDays))
		}
	}
	if r.MaxTransferFee != nil {
		if r.MaxTransferFee.Cents() < 0 {
			return FinancialCompletenessRequest{}, contractjson.At("maxTransferFee", errors.New("maxTransferFee must be nonnegative"))
		}
	}
	if r.QuoteMaxAgeDays != nil {
		if *r.QuoteMaxAgeDays < 0 || *r.QuoteMaxAgeDays > MaxCompletenessQuoteMaxAgeDays {
			return FinancialCompletenessRequest{}, contractjson.At("quoteMaxAgeDays",
				fmt.Errorf("quoteMaxAgeDays must be between 0 and %d inclusive", MaxCompletenessQuoteMaxAgeDays))
		}
	}

	return FinancialCompletenessRequest{
		Period:                     r.Period,
		AsOf:                       r.AsOf,
		Domains:                    domainsOut,
		Targets:                    targetsOut,
		ExcludedDomains:            excludedDomainsOut,
		ExcludedTargets:            excludedTargetsOut,
		MaxTransferDayDelta:        cloneIntPtr(r.MaxTransferDayDelta),
		MaxPayrollContributionDays: cloneIntPtr(r.MaxPayrollContributionDays),
		MaxTransferFee:             cloneOtherAssetUSD(r.MaxTransferFee),
		QuoteMaxAgeDays:            cloneIntPtr(r.QuoteMaxAgeDays),
	}, nil
}

// EffectiveMaxTransferDayDelta returns the configured transfer day tolerance or
// DefaultCompletenessMaxTransferDayDelta (5).
func (r FinancialCompletenessRequest) EffectiveMaxTransferDayDelta() int {
	if r.MaxTransferDayDelta != nil {
		return *r.MaxTransferDayDelta
	}
	return DefaultCompletenessMaxTransferDayDelta
}

// EffectiveMaxPayrollContributionDays returns the configured payroll
// contribution lag tolerance or DefaultCompletenessMaxPayrollContributionDays (7).
func (r FinancialCompletenessRequest) EffectiveMaxPayrollContributionDays() int {
	if r.MaxPayrollContributionDays != nil {
		return *r.MaxPayrollContributionDays
	}
	return DefaultCompletenessMaxPayrollContributionDays
}

// EffectiveMaxTransferFee returns the configured wire/transfer fee tolerance or
// $0.00 (exact match only).
func (r FinancialCompletenessRequest) EffectiveMaxTransferFee() USD {
	if r.MaxTransferFee != nil {
		return *r.MaxTransferFee
	}
	return USDFromCents(0)
}

// EffectiveQuoteMaxAgeDays returns the configured quote freshness window or
// DefaultCompletenessQuoteMaxAgeDays (7).
func (r FinancialCompletenessRequest) EffectiveQuoteMaxAgeDays() int {
	if r.QuoteMaxAgeDays != nil {
		return *r.QuoteMaxAgeDays
	}
	return DefaultCompletenessQuoteMaxAgeDays
}

func canonicalizeCompletenessDomains(field string, domains []string) ([]string, error) {
	if len(domains) == 0 {
		return nil, nil
	}
	if len(domains) > completenessMaxFilterEntries {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d entries", field, completenessMaxFilterEntries))
	}
	seen := make(map[string]struct{}, len(domains))
	out := make([]string, 0, len(domains))
	for i, d := range domains {
		if !IsValidCompletenessDomain(d) {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), errors.New("domain must be one of checking_savings, credit_cards, brokerage, retirement, hsa, payroll, loans, or budget")))
		}
		if _, dup := seen[d]; dup {
			continue
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	slices.SortFunc(out, func(a, b string) int {
		return completenessDomainOrderIndex(a) - completenessDomainOrderIndex(b)
	})
	return slices.Clip(out), nil
}

func canonicalizeCompletenessTargetRefs(field string, targets []SourceTargetRef) ([]SourceTargetRef, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	if len(targets) > completenessMaxFilterEntries {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d entries", field, completenessMaxFilterEntries))
	}
	seen := make(map[SourceTargetRef]struct{}, len(targets))
	out := make([]SourceTargetRef, 0, len(targets))
	for i, ref := range targets {
		canonRef, err := ParseSourceTargetRef(string(ref))
		if err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[canonRef]; dup {
			continue
		}
		seen[canonRef] = struct{}{}
		out = append(out, canonRef)
	}
	SortSourceTargetRefs(out)
	return slices.Clip(out), nil
}

// ReconciliationEvidence captures exact-cent balance reconciliation figures and
// A1 SyncCoverage / pending-record evidence for one evaluated target or domain.
type ReconciliationEvidence struct {
	OpeningDate           string                  `json:"openingDate,omitempty"`
	Opening               Balance                 `json:"opening"`
	Activity              Balance                 `json:"activity"`
	ExpectedClosing       Balance                 `json:"expectedClosing"`
	ObservedClosing       Balance                 `json:"observedClosing"`
	UnexplainedDifference Balance                 `json:"unexplainedDifference"` // observedClosing - expectedClosing
	SyncCoverageStatus    EffectiveCoverageStatus `json:"syncCoverageStatus,omitempty"`
	CoveredThrough        string                  `json:"coveredThrough,omitempty"`
	StalenessDays         *int                    `json:"stalenessDays,omitempty"`
	CoverageGaps          []CoverageGap           `json:"coverageGaps,omitempty"`
	PendingCount          int                     `json:"pendingCount"`
	PendingNetAmount      *USD                    `json:"pendingNetAmount,omitempty"`
	SourceIDs             []string                `json:"sourceIds,omitempty"`
}

// CompletenessFinding describes one evidence-backed completeness or
// reconciliation finding with a canonical recon:* fingerprint and live C6
// ExceptionState authorization status as of req.AsOf.
type CompletenessFinding struct {
	Fingerprint     string            `json:"fingerprint"`
	Category        string            `json:"category"`
	Domain          string            `json:"domain"`
	Severity        string            `json:"severity"`
	CloseBlocking   bool              `json:"closeBlocking"`
	Authorized      bool              `json:"authorized"`
	ExceptionStatus ExceptionStatus   `json:"exceptionStatus,omitempty"`
	FinancialImpact *USD              `json:"financialImpact,omitempty"`
	AffectedTargets []SourceTargetRef `json:"affectedTargets"`
	Summary         string            `json:"summary"`
}

// TargetCompletenessItem reports the 10-state classification, close readiness,
// exact-cent ReconciliationEvidence, and findings for one active household
// target (or the household-level budget summary when TargetRef is empty).
type TargetCompletenessItem struct {
	Domain              string                 `json:"domain"`
	TargetRef           SourceTargetRef        `json:"targetRef,omitempty"`
	Name                string                 `json:"name"`
	Status              string                 `json:"status"`
	CloseReady          bool                   `json:"closeReady"`
	Evidence            ReconciliationEvidence `json:"evidence"`
	Findings            []CompletenessFinding  `json:"findings"`
	AuthorizedException []string               `json:"authorizedExceptions,omitempty"`
}

// DomainCompletenessSummary rolls up per-target completeness items for one of
// the 8 canonical household completeness domains.
type DomainCompletenessSummary struct {
	Domain       string         `json:"domain"`
	Status       string         `json:"status"`
	TargetCount  int            `json:"targetCount"`
	ReadyCount   int            `json:"readyCount"`
	BlockedCount int            `json:"blockedCount"`
	StatusCounts map[string]int `json:"statusCounts"`
}

// FinancialCompletenessReport is the read-only, bi-temporally reproducible
// whole-household completeness report across all 8 canonical domains and 10
// canonical states.
type FinancialCompletenessReport struct {
	Period              DateRange                   `json:"period"`
	AsOf                string                      `json:"asOf"`
	Status              string                      `json:"status"`
	CloseReady          bool                        `json:"closeReady"`
	StrictReconciled    bool                        `json:"strictReconciled"`
	Domains             []DomainCompletenessSummary `json:"domains"`
	Items               []TargetCompletenessItem    `json:"items"`
	Findings            []CompletenessFinding       `json:"findings"`
	OpenBlockingCount   int                         `json:"openBlockingCount"`
	AuthorizedCount     int                         `json:"authorizedCount"`
	PendingSettlements  int                         `json:"pendingSettlements"`
	MissingCoverageRefs []SourceTargetRef           `json:"missingCoverageRefs"`
}
