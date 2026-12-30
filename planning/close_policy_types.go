package planning

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// ClosePolicySchemaVersion is the current VersionedEnvelope schemaVersion
	// for singleton ClosePolicy payloads.
	ClosePolicySchemaVersion = 1

	// ClosePolicyDefaultID is the singleton C0 record identifier for the
	// household's persisted autonomous monthly close policy.
	ClosePolicyDefaultID = "default"

	// DefaultClosePolicyReportingTimezone is the default IANA reporting
	// timezone applied when no active ClosePolicy is configured.
	DefaultClosePolicyReportingTimezone = "UTC"

	// DefaultClosePolicyQuoteMaxAgeDays is the default quote freshness window
	// (7 days) when quoteMaxAgeDays is omitted in JSON.
	DefaultClosePolicyQuoteMaxAgeDays = DefaultMonthlyCloseQuoteMaxAgeDays

	// MaxClosePolicyQuoteMaxAgeDays is the inclusive upper bound (90 days) for
	// ClosePolicy.QuoteMaxAgeDays.
	MaxClosePolicyQuoteMaxAgeDays = MaxMonthlyCloseQuoteMaxAgeDays

	// MinClosePolicyDay and MaxClosePolicyDay bound the day-of-following-month
	// calendar controls (1..28) so every month has exact civil dates.
	MinClosePolicyDay = 1
	MaxClosePolicyDay = 28

	closePolicyCollection         = "closepolicy"
	closePolicyCurrentCollection  = "v1/closepolicy"
	closePolicyRevisionCollection = "v1/closepolicyrev"

	closePolicyMaxTimezoneBytes   = 128
	closePolicyMaxExcludedEntries = completenessMaxFilterEntries
)

func validateClosePolicyNoSecret(text string) error {
	if text == "" {
		return nil
	}
	if err := ValidateNoSecretMaterial("", text); err != nil {
		return err
	}
	if _, bad := storage.DetectStoredCredentialMaterial(text); bad {
		return contractjson.Invalid(errors.New("must not contain credential or secret material"))
	}
	return nil
}

// LoadClosePolicyLocation validates tz offline against the embedded Go stdlib
// IANA tzdata database and returns its *time.Location. Empty strings, "Local"
// (which would depend on host OS settings), control characters, surrounding
// whitespace, path-traversal tokens, and secret material are rejected.
func LoadClosePolicyLocation(tz string) (*time.Location, error) {
	if tz == "" || !utf8.ValidString(tz) {
		return nil, contractjson.Invalid(errors.New("reportingTimezone must be a nonempty valid IANA timezone identifier"))
	}
	if len(tz) > closePolicyMaxTimezoneBytes {
		return nil, contractjson.Invalid(fmt.Errorf("reportingTimezone must be at most %d bytes", closePolicyMaxTimezoneBytes))
	}
	if err := validateClosePolicyNoSecret(tz); err != nil {
		return nil, contractjson.Invalid(err)
	}
	if strings.TrimSpace(tz) != tz || strings.IndexFunc(tz, unicode.IsControl) >= 0 {
		return nil, contractjson.Invalid(errors.New("reportingTimezone must not contain surrounding whitespace or control characters"))
	}
	if strings.EqualFold(tz, "local") {
		return nil, contractjson.Invalid(errors.New("reportingTimezone must be an explicit IANA timezone (\"Local\" is not permitted)"))
	}
	if strings.HasPrefix(tz, "/") || strings.Contains(tz, "..") || strings.ContainsRune(tz, '\\') {
		return nil, contractjson.Invalid(errors.New("reportingTimezone must be a valid IANA timezone identifier"))
	}
	for i := 0; i < len(tz); i++ {
		if tz[i] < 0x21 || tz[i] > 0x7e {
			return nil, contractjson.Invalid(errors.New("reportingTimezone must contain only printable ASCII characters"))
		}
	}
	loc, err := time.LoadLocation(tz)
	if err != nil || loc == nil {
		return nil, contractjson.Invalid(fmt.Errorf("unknown IANA timezone %q", tz))
	}
	return loc, nil
}

// ClosePolicy is the v1 singleton C0 payload governing deterministic reporting
// timezone date resolution, close calendar SLO boundaries, and A2 completeness
// scope for autonomous monthly close. ClosePolicy owns zero materiality limits
// (StandingAuthorization.Limits is the sole authoritative source).
type ClosePolicy struct {
	ReportingTimezone            string            `json:"reportingTimezone"`
	EarliestEligibleDay          int               `json:"earliestEligibleDay"`
	TargetCloseDay               int               `json:"targetCloseDay"`
	EscalationDay                int               `json:"escalationDay"`
	RequireFinancialCompleteness bool              `json:"requireFinancialCompleteness"`
	AllowAuthorizedExceptions    bool              `json:"allowAuthorizedExceptions"`
	QuoteMaxAgeDays              int               `json:"quoteMaxAgeDays"`
	ExcludedCompletenessDomains  []string          `json:"excludedCompletenessDomains,omitempty"`
	ExcludedCompletenessTargets  []SourceTargetRef `json:"excludedCompletenessTargets,omitempty"`
}

// UnmarshalJSON strictly decodes a ClosePolicy JSON object, rejecting unknown
// fields (including any materiality limits), duplicate keys, missing required
// fields, and nulls with RFC 6901 JSON Pointer errors. When omitted from JSON,
// requireFinancialCompleteness defaults to true, allowAuthorizedExceptions
// defaults to true, and quoteMaxAgeDays defaults to 7.
func (p *ClosePolicy) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ReportingTimezone            string          `json:"reportingTimezone"`
		EarliestEligibleDay          int             `json:"earliestEligibleDay"`
		TargetCloseDay               int             `json:"targetCloseDay"`
		EscalationDay                int             `json:"escalationDay"`
		RequireFinancialCompleteness *bool           `json:"requireFinancialCompleteness,omitempty"`
		AllowAuthorizedExceptions    *bool           `json:"allowAuthorizedExceptions,omitempty"`
		QuoteMaxAgeDays              *int            `json:"quoteMaxAgeDays,omitempty"`
		ExcludedCompletenessDomains  json.RawMessage `json:"excludedCompletenessDomains,omitempty"`
		ExcludedCompletenessTargets  json.RawMessage `json:"excludedCompletenessTargets,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}

	requireCompleteness := true
	if wire.RequireFinancialCompleteness != nil {
		requireCompleteness = *wire.RequireFinancialCompleteness
	}
	allowAuthorized := true
	if wire.AllowAuthorizedExceptions != nil {
		allowAuthorized = *wire.AllowAuthorizedExceptions
	}
	quoteMaxAgeDays := DefaultClosePolicyQuoteMaxAgeDays
	if wire.QuoteMaxAgeDays != nil {
		quoteMaxAgeDays = *wire.QuoteMaxAgeDays
	}

	excludedDomains, err := decodeStrictStringSlice(wire.ExcludedCompletenessDomains)
	if err != nil {
		return contractjson.At("excludedCompletenessDomains", err)
	}
	excludedTargets, err := decodeStrictSlice[SourceTargetRef](wire.ExcludedCompletenessTargets)
	if err != nil {
		return contractjson.At("excludedCompletenessTargets", err)
	}

	decoded := ClosePolicy{
		ReportingTimezone:            wire.ReportingTimezone,
		EarliestEligibleDay:          wire.EarliestEligibleDay,
		TargetCloseDay:               wire.TargetCloseDay,
		EscalationDay:                wire.EscalationDay,
		RequireFinancialCompleteness: requireCompleteness,
		AllowAuthorizedExceptions:    allowAuthorized,
		QuoteMaxAgeDays:              quoteMaxAgeDays,
		ExcludedCompletenessDomains:  excludedDomains,
		ExcludedCompletenessTargets:  excludedTargets,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*p = canon
	return nil
}

// Validate checks all ClosePolicy domain invariants, offline IANA timezone
// validity, A2 completeness domain bounds, and secret-material rules without
// mutating p.
func (p ClosePolicy) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a deep-cloned copy with
// ExcludedCompletenessDomains and ExcludedCompletenessTargets sorted ascending
// without duplicates (and normalized to nil when empty).
func (p ClosePolicy) Canonical() (ClosePolicy, error) {
	if _, err := LoadClosePolicyLocation(p.ReportingTimezone); err != nil {
		return ClosePolicy{}, contractjson.At("reportingTimezone", err)
	}
	if p.EarliestEligibleDay < MinClosePolicyDay || p.EarliestEligibleDay > MaxClosePolicyDay {
		return ClosePolicy{}, contractjson.At("earliestEligibleDay",
			fmt.Errorf("earliestEligibleDay must be an integer between %d and %d", MinClosePolicyDay, MaxClosePolicyDay))
	}
	if p.TargetCloseDay < MinClosePolicyDay || p.TargetCloseDay > MaxClosePolicyDay {
		return ClosePolicy{}, contractjson.At("targetCloseDay",
			fmt.Errorf("targetCloseDay must be an integer between %d and %d", MinClosePolicyDay, MaxClosePolicyDay))
	}
	if p.TargetCloseDay < p.EarliestEligibleDay {
		return ClosePolicy{}, contractjson.At("targetCloseDay",
			fmt.Errorf("targetCloseDay (%d) must be greater than or equal to earliestEligibleDay (%d)", p.TargetCloseDay, p.EarliestEligibleDay))
	}
	if p.EscalationDay < MinClosePolicyDay || p.EscalationDay > MaxClosePolicyDay {
		return ClosePolicy{}, contractjson.At("escalationDay",
			fmt.Errorf("escalationDay must be an integer between %d and %d", MinClosePolicyDay, MaxClosePolicyDay))
	}
	if p.EscalationDay < p.TargetCloseDay {
		return ClosePolicy{}, contractjson.At("escalationDay",
			fmt.Errorf("escalationDay (%d) must be greater than or equal to targetCloseDay (%d)", p.EscalationDay, p.TargetCloseDay))
	}
	if p.QuoteMaxAgeDays < 0 || p.QuoteMaxAgeDays > MaxClosePolicyQuoteMaxAgeDays {
		return ClosePolicy{}, contractjson.At("quoteMaxAgeDays",
			fmt.Errorf("quoteMaxAgeDays must be an integer between 0 and %d", MaxClosePolicyQuoteMaxAgeDays))
	}

	excludedDomains, err := canonicalizeClosePolicyExcludedDomains(p.ExcludedCompletenessDomains)
	if err != nil {
		return ClosePolicy{}, err
	}
	excludedTargets, err := canonicalizeClosePolicyExcludedTargets(p.ExcludedCompletenessTargets)
	if err != nil {
		return ClosePolicy{}, err
	}

	return ClosePolicy{
		ReportingTimezone:            p.ReportingTimezone,
		EarliestEligibleDay:          p.EarliestEligibleDay,
		TargetCloseDay:               p.TargetCloseDay,
		EscalationDay:                p.EscalationDay,
		RequireFinancialCompleteness: p.RequireFinancialCompleteness,
		AllowAuthorizedExceptions:    p.AllowAuthorizedExceptions,
		QuoteMaxAgeDays:              p.QuoteMaxAgeDays,
		ExcludedCompletenessDomains:  excludedDomains,
		ExcludedCompletenessTargets:  excludedTargets,
	}, nil
}

func canonicalizeClosePolicyExcludedDomains(domains []string) ([]string, error) {
	if len(domains) == 0 {
		return nil, nil
	}
	if len(domains) > closePolicyMaxExcludedEntries {
		return nil, contractjson.At("excludedCompletenessDomains",
			fmt.Errorf("excludedCompletenessDomains exceeds maximum of %d entries", closePolicyMaxExcludedEntries))
	}
	seen := make(map[string]struct{}, len(domains))
	out := make([]string, 0, len(domains))
	for i, d := range domains {
		idx := strconv.Itoa(i)
		if !IsValidCompletenessDomain(d) {
			return nil, contractjson.At("excludedCompletenessDomains", contractjson.At(idx,
				errors.New("domain must be one of checking_savings, credit_cards, brokerage, retirement, hsa, payroll, loans, or budget")))
		}
		if _, dup := seen[d]; dup {
			return nil, contractjson.At("excludedCompletenessDomains", contractjson.At(idx,
				fmt.Errorf("duplicate excludedCompletenessDomains entry %q", d)))
		}
		seen[d] = struct{}{}
		out = append(out, d)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func canonicalizeClosePolicyExcludedTargets(targets []SourceTargetRef) ([]SourceTargetRef, error) {
	if len(targets) == 0 {
		return nil, nil
	}
	if len(targets) > closePolicyMaxExcludedEntries {
		return nil, contractjson.At("excludedCompletenessTargets",
			fmt.Errorf("excludedCompletenessTargets exceeds maximum of %d entries", closePolicyMaxExcludedEntries))
	}
	seen := make(map[SourceTargetRef]struct{}, len(targets))
	out := make([]SourceTargetRef, 0, len(targets))
	for i, ref := range targets {
		idx := strconv.Itoa(i)
		if err := validateClosePolicyNoSecret(string(ref)); err != nil {
			return nil, contractjson.At("excludedCompletenessTargets", contractjson.At(idx, err))
		}
		canonRef, err := ParseSourceTargetRef(string(ref))
		if err != nil {
			return nil, contractjson.At("excludedCompletenessTargets", contractjson.At(idx, err))
		}
		if _, dup := seen[canonRef]; dup {
			return nil, contractjson.At("excludedCompletenessTargets", contractjson.At(idx,
				fmt.Errorf("duplicate excludedCompletenessTargets entry %q", canonRef)))
		}
		seen[canonRef] = struct{}{}
		out = append(out, canonRef)
	}
	SortSourceTargetRefs(out)
	return slices.Clip(out), nil
}

func validateClosePolicyProvenanceID(field, value string) error {
	if err := validateOtherAssetProvenanceID(field, value); err != nil {
		return err
	}
	if value != "" {
		if err := validateClosePolicyNoSecret(value); err != nil {
			return contractjson.At(field, err)
		}
	}
	return nil
}

// ResolvedCloseDate holds the deterministically resolved YYYY-MM-DD civil date
// and effective IANA reporting timezone returned by ResolveCloseAsOfDate and
// ResolveCloseInstant.
type ResolvedCloseDate struct {
	AsOf              string `json:"resolvedAsOf"`
	ReportingTimezone string `json:"resolvedReportingTimezone"`
}

// SaveClosePolicyRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) the singleton versioned
// ClosePolicy.
type SaveClosePolicyRequest struct {
	Payload          ClosePolicy `json:"payload"`
	EffectiveAt      string      `json:"effectiveAt"`
	ExpectedRevision Revision    `json:"expectedRevision,omitempty"`
	ActorEntityID    string      `json:"actorEntityId,omitempty"`
	SourceDocID      string      `json:"sourceDocId,omitempty"`
	ProposalID       string      `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveClosePolicyRequest, rejecting unknown
// fields, duplicate keys, missing required fields, nulls, and explicit blank
// optional fields with RFC 6901 JSON Pointer errors.
func (r *SaveClosePolicyRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          ClosePolicy `json:"payload"`
		EffectiveAt      string      `json:"effectiveAt"`
		ExpectedRevision *Revision   `json:"expectedRevision,omitempty"`
		ActorEntityID    *string     `json:"actorEntityId,omitempty"`
		SourceDocID      *string     `json:"sourceDocId,omitempty"`
		ProposalID       *string     `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOtherAssetOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = SaveClosePolicyRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveClosePolicyRequest fields without mutating r.
func (r SaveClosePolicyRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveClosePolicyRequest) Canonical() (SaveClosePolicyRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveClosePolicyRequest{}, contractjson.At("payload", err)
	}
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return SaveClosePolicyRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveClosePolicyRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateClosePolicyProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveClosePolicyRequest{}, err
	}
	if err := validateClosePolicyProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveClosePolicyRequest{}, err
	}
	if err := validateClosePolicyProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveClosePolicyRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetClosePolicyRequest reads the active singleton ClosePolicy (when AsOf is
// omitted) or resolves the policy effective on AsOf (YYYY-MM-DD) bi-temporally
// from the C0 revision log.
type GetClosePolicyRequest struct {
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetClosePolicyRequest, rejecting unknown
// fields, duplicate keys, nulls, and explicit blank asOf strings with RFC 6901
// JSON Pointer errors.
func (r *GetClosePolicyRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf := ""
	if wire.AsOf != nil {
		if strings.TrimSpace(*wire.AsOf) == "" {
			return contractjson.At("asOf", errors.New("asOf must be a valid YYYY-MM-DD date when supplied"))
		}
		asOf = *wire.AsOf
	}
	*r = GetClosePolicyRequest{AsOf: asOf}
	return nil
}

// Validate checks the optional AsOf date on GetClosePolicyRequest.
func (r GetClosePolicyRequest) Validate() error {
	if r.AsOf != "" {
		if err := validateOtherAssetEffectiveAt(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ArchiveClosePolicyRequest tombstones the active singleton ClosePolicy using
// C0 optimistic concurrency and optional provenance metadata.
type ArchiveClosePolicyRequest struct {
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveClosePolicyRequest, rejecting unknown
// fields, duplicate keys, missing required fields, nulls, and explicit blank
// optional fields with RFC 6901 JSON Pointer errors.
func (r *ArchiveClosePolicyRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		EffectiveAt      string   `json:"effectiveAt"`
		ExpectedRevision Revision `json:"expectedRevision"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
		SourceDocID      *string  `json:"sourceDocId,omitempty"`
		ProposalID       *string  `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	actorID, err := decodeOtherAssetOptionalString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOtherAssetOptionalString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOtherAssetOptionalString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = ArchiveClosePolicyRequest{
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchiveClosePolicyRequest fields without mutating r.
func (r ArchiveClosePolicyRequest) Validate() error {
	if err := validateOtherAssetEffectiveAt(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateClosePolicyProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateClosePolicyProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateClosePolicyProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}
