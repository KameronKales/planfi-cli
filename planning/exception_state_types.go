package planning

import (
	"crypto/sha256"
	"encoding/hex"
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
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// ExceptionStateSchemaVersion is the current VersionedEnvelope schemaVersion
	// for ExceptionState payloads.
	ExceptionStateSchemaVersion = 1

	// ExceptionStateMaxFingerprintBytes is the inclusive maximum ASCII byte
	// length for ExceptionState.Fingerprint.
	ExceptionStateMaxFingerprintBytes = 128

	// ExceptionStateMaxNoteBytes is the inclusive maximum UTF-8 byte length for
	// trimmed ExceptionState.Note.
	ExceptionStateMaxNoteBytes = 512

	// ExceptionStateMaxUpdatedByBytes is the inclusive maximum UTF-8 byte length
	// for ExceptionState.UpdatedBy.
	ExceptionStateMaxUpdatedByBytes = 128

	// FinancialExceptionSourceReconcileHousehold identifies C6 ExceptionState
	// financial payloads managed by the composed household reconciliation pass.
	FinancialExceptionSourceReconcileHousehold = "reconcile-household"

	// Canonical severities for FinancialExceptionDetail.Severity.
	FinancialExceptionSeverityInfo     = "info"
	FinancialExceptionSeverityWarning  = "warning"
	FinancialExceptionSeverityBlocking = "blocking"

	// 13 canonical reconciliation exception categories.
	FinancialExceptionCategoryUnreconciledBalance    = "unreconciled_balance"
	FinancialExceptionCategoryMissingSyncCoverage    = "missing_sync_coverage"
	FinancialExceptionCategoryStaleSyncCoverage      = "stale_sync_coverage"
	FinancialExceptionCategoryAwaitingSettlement     = "awaiting_settlement"
	FinancialExceptionCategoryAwaitingSync           = "awaiting_sync"
	FinancialExceptionCategoryAmbiguousTransfer      = "ambiguous_transfer"
	FinancialExceptionCategoryUnmatchedTransferLeg   = "unmatched_transfer_leg"
	FinancialExceptionCategoryPayrollMismatch        = "payroll_mismatch"
	FinancialExceptionCategoryPositionMismatch       = "position_mismatch"
	FinancialExceptionCategoryLoanPaymentDiscrepancy = "loan_payment_discrepancy"
	FinancialExceptionCategoryBudgetUnreconciled     = "budget_unreconciled"
	FinancialExceptionCategoryMerchantRuleConflict   = "merchant_rule_conflict"
	FinancialExceptionCategoryUnsupportedDomain      = "unsupported_domain"

	// Field bounds for FinancialExceptionDetail.
	FinancialExceptionMaxEvidenceSummaryBytes = 512
	FinancialExceptionMaxResolvedReasonBytes  = 256
	FinancialExceptionMaxSourceRuleBytes      = 128
	FinancialExceptionMaxAffectedTargets      = 64

	exceptionStateCollection         = "exceptionstate"
	exceptionStateCurrentCollection  = "v1/exceptionstate"
	exceptionStateRevisionCollection = "v1/exceptionstaterev"
)

var canonicalExceptionFingerprintRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$`)

// ValidateExceptionFingerprint validates a canonical ExceptionState fingerprint
// (1..128 ASCII bytes matching ^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$), natively
// accepting every deterministic OpportunityItem.ID as well as custom household
// exception fingerprints.
func ValidateExceptionFingerprint(fingerprint string) error {
	if err := ValidateDocumentID(fingerprint); err != nil {
		return err
	}
	if len(fingerprint) > ExceptionStateMaxFingerprintBytes || !canonicalExceptionFingerprintRe.MatchString(fingerprint) {
		return contractjson.Invalid(fmt.Errorf("fingerprint must be 1..%d ASCII characters matching ^[a-zA-Z0-9][a-zA-Z0-9._:/-]{0,127}$", ExceptionStateMaxFingerprintBytes))
	}
	return nil
}

// ExceptionStatus represents the suppression lifecycle state of an
// ExceptionState record.
type ExceptionStatus string

const (
	ExceptionStatusOpen         ExceptionStatus = "open"
	ExceptionStatusAcknowledged ExceptionStatus = "acknowledged"
	ExceptionStatusSnoozed      ExceptionStatus = "snoozed"
	ExceptionStatusResolved     ExceptionStatus = "resolved"
)

// IsValid reports whether s is one of the four canonical ExceptionStatus values.
func (s ExceptionStatus) IsValid() bool {
	switch s {
	case ExceptionStatusOpen,
		ExceptionStatusAcknowledged,
		ExceptionStatusSnoozed,
		ExceptionStatusResolved:
		return true
	default:
		return false
	}
}

// String returns the canonical ExceptionStatus wire value.
func (s ExceptionStatus) String() string { return string(s) }

// IsValidFinancialExceptionCategory reports whether category is one of the 13
// canonical reconciliation exception categories.
func IsValidFinancialExceptionCategory(category string) bool {
	switch category {
	case FinancialExceptionCategoryUnreconciledBalance,
		FinancialExceptionCategoryMissingSyncCoverage,
		FinancialExceptionCategoryStaleSyncCoverage,
		FinancialExceptionCategoryAwaitingSettlement,
		FinancialExceptionCategoryAwaitingSync,
		FinancialExceptionCategoryAmbiguousTransfer,
		FinancialExceptionCategoryUnmatchedTransferLeg,
		FinancialExceptionCategoryPayrollMismatch,
		FinancialExceptionCategoryPositionMismatch,
		FinancialExceptionCategoryLoanPaymentDiscrepancy,
		FinancialExceptionCategoryBudgetUnreconciled,
		FinancialExceptionCategoryMerchantRuleConflict,
		FinancialExceptionCategoryUnsupportedDomain:
		return true
	default:
		return false
	}
}

// IsValidFinancialExceptionSeverity reports whether severity is one of info,
// warning, or blocking.
func IsValidFinancialExceptionSeverity(severity string) bool {
	switch severity {
	case FinancialExceptionSeverityInfo,
		FinancialExceptionSeverityWarning,
		FinancialExceptionSeverityBlocking:
		return true
	default:
		return false
	}
}

// FormatReconciliationExceptionFingerprint constructs a deterministic,
// collision-free, ValidateExceptionFingerprint-compatible reconciliation
// fingerprint of the form:
//
//	recon:<category>:<from>_<through>:<ascii-slug>-<sha256-12hex>
//
// Targets are validated, deduplicated, and sorted before hashing so caller
// order never alters the fingerprint. Percent-encoded SourceTargetRef values
// are sanitized into pure ASCII slugs (never emitting '%') and the formatted
// fingerprint is always <= ExceptionStateMaxFingerprintBytes (128) ASCII bytes.
func FormatReconciliationExceptionFingerprint(category string, period DateRange, targets []SourceTargetRef, qualifiers ...string) (string, error) {
	if !IsValidFinancialExceptionCategory(category) {
		return "", contractjson.At("category", errors.New("category must be a canonical financial exception category"))
	}
	if err := period.Validate(); err != nil {
		return "", contractjson.At("period", err)
	}
	canonTargets, err := canonicalizeAffectedTargets("targets", targets)
	if err != nil {
		return "", err
	}
	var canonQualifiers []string
	if len(qualifiers) > 0 {
		canonQualifiers = make([]string, len(qualifiers))
		for i, q := range qualifiers {
			if !utf8.ValidString(q) {
				return "", contractjson.At("qualifiers", contractjson.At(strconv.Itoa(i), errors.New("qualifier must be valid UTF-8")))
			}
			if strings.IndexFunc(q, unicode.IsControl) >= 0 {
				return "", contractjson.At("qualifiers", contractjson.At(strconv.Itoa(i), errors.New("qualifier must not contain control characters")))
			}
			trimmed := strings.TrimSpace(q)
			if trimmed == "" {
				return "", contractjson.At("qualifiers", contractjson.At(strconv.Itoa(i), errors.New("qualifier must be nonblank")))
			}
			canonQualifiers[i] = trimmed
		}
	}

	type fingerprintHashInput struct {
		Category   string            `json:"category"`
		From       string            `json:"from"`
		Through    string            `json:"through"`
		Targets    []SourceTargetRef `json:"targets"`
		Qualifiers []string          `json:"qualifiers,omitempty"`
	}
	hashPayload, err := json.Marshal(fingerprintHashInput{
		Category:   category,
		From:       period.From,
		Through:    period.Through,
		Targets:    canonTargets,
		Qualifiers: canonQualifiers,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(hashPayload)
	hash12 := hex.EncodeToString(sum[:6])

	prefix := "recon:" + category + ":" + period.From + "_" + period.Through + ":"
	suffix := "-" + hash12
	maxSlugLen := ExceptionStateMaxFingerprintBytes - len(prefix) - len(suffix)
	if maxSlugLen < 1 {
		return "", contractjson.Invalid(errors.New("reconciliation fingerprint prefix exceeds maximum length"))
	}

	slugParts := make([]string, 0, len(canonTargets)+len(canonQualifiers))
	for _, ref := range canonTargets {
		kind, id, splitErr := ref.Split()
		if splitErr == nil {
			slugParts = append(slugParts, string(kind)+"_"+id)
		} else {
			slugParts = append(slugParts, string(ref))
		}
	}
	if len(slugParts) == 0 {
		slugParts = append(slugParts, canonQualifiers...)
	}
	slug := sanitizeReconciliationFingerprintSlug(strings.Join(slugParts, "_"), maxSlugLen)

	fp := prefix + slug + suffix
	if err := ValidateExceptionFingerprint(fp); err != nil {
		return "", err
	}
	return fp, nil
}

func sanitizeReconciliationFingerprintSlug(raw string, maxLen int) string {
	var b strings.Builder
	if len(raw) < maxLen {
		b.Grow(len(raw))
	} else {
		b.Grow(maxLen)
	}
	prevSep := true
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		switch {
		case 'a' <= c && c <= 'z', '0' <= c && c <= '9':
			b.WriteByte(c)
			prevSep = false
		case 'A' <= c && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
			prevSep = false
		case c == '-' || c == '_' || c == '.':
			if !prevSep {
				b.WriteByte(c)
				prevSep = true
			}
		default:
			if !prevSep {
				b.WriteByte('_')
				prevSep = true
			}
		}
		if b.Len() >= maxLen {
			break
		}
	}
	slug := strings.Trim(b.String(), "_.-")
	if len(slug) > maxLen {
		slug = strings.TrimRight(slug[:maxLen], "_.-")
	}
	if slug == "" {
		fallback := "household"
		if len(fallback) > maxLen {
			return fallback[:maxLen]
		}
		return fallback
	}
	return slug
}

func canonicalizeAffectedTargets(field string, targets []SourceTargetRef) ([]SourceTargetRef, error) {
	if len(targets) > FinancialExceptionMaxAffectedTargets {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d entries", field, FinancialExceptionMaxAffectedTargets))
	}
	if len(targets) == 0 {
		return []SourceTargetRef{}, nil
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

// FinancialExceptionDetail is the additive structured financial discrepancy
// payload carried on C6 ExceptionState (ExceptionStateSchemaVersion == 1) for
// whole-household reconciliation and completeness findings.
type FinancialExceptionDetail struct {
	Category        string            `json:"category"`
	Domain          string            `json:"domain"`
	Severity        string            `json:"severity"` // info | warning | blocking
	CloseBlocking   bool              `json:"closeBlocking"`
	FinancialImpact *USD              `json:"financialImpact,omitempty"` // omitted when unknown (never faked as $0.00)
	Period          DateRange         `json:"period"`                    // {from, through} YYYY-MM-DD
	AffectedTargets []SourceTargetRef `json:"affectedTargets"`           // sorted, deduplicated, non-empty for target findings
	EvidenceSummary string            `json:"evidenceSummary"`           // <= 512 UTF-8 bytes, secret-scanned
	SourceRule      string            `json:"sourceRule"`                // e.g. "reconcile-household"
	AutoResolved    bool              `json:"autoResolved,omitempty"`
	ResolvedReason  string            `json:"resolvedReason,omitempty"` // <= 256 UTF-8 bytes, required when autoResolved=true
}

// UnmarshalJSON strictly decodes FinancialExceptionDetail, rejecting unknown
// fields, duplicate keys, missing required fields, nulls (including null
// financialImpact or affectedTargets elements), and explicit blank optional
// resolvedReason strings with RFC 6901 JSON Pointer errors.
func (d *FinancialExceptionDetail) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Category        string          `json:"category"`
		Domain          string          `json:"domain"`
		Severity        string          `json:"severity"`
		CloseBlocking   bool            `json:"closeBlocking"`
		FinancialImpact *USD            `json:"financialImpact,omitempty"`
		Period          DateRange       `json:"period"`
		AffectedTargets json.RawMessage `json:"affectedTargets"`
		EvidenceSummary string          `json:"evidenceSummary"`
		SourceRule      string          `json:"sourceRule"`
		AutoResolved    bool            `json:"autoResolved,omitempty"`
		ResolvedReason  *string         `json:"resolvedReason,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	affectedTargets, err := decodeStrictSlice[SourceTargetRef](wire.AffectedTargets)
	if err != nil {
		return contractjson.At("affectedTargets", err)
	}
	resolvedReason, err := decodeOptionalNonblankString("resolvedReason", wire.ResolvedReason)
	if err != nil {
		return err
	}
	decoded := FinancialExceptionDetail{
		Category:        wire.Category,
		Domain:          wire.Domain,
		Severity:        wire.Severity,
		CloseBlocking:   wire.CloseBlocking,
		FinancialImpact: wire.FinancialImpact,
		Period:          wire.Period,
		AffectedTargets: affectedTargets,
		EvidenceSummary: wire.EvidenceSummary,
		SourceRule:      wire.SourceRule,
		AutoResolved:    wire.AutoResolved,
		ResolvedReason:  resolvedReason,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*d = canon
	return nil
}

// Validate checks all FinancialExceptionDetail invariants and secret scanning
// without mutating d.
func (d FinancialExceptionDetail) Validate() error {
	_, err := d.Canonical()
	return err
}

// Canonical validates d and returns a deep-cloned copy with trimmed text
// fields and sorted, deduplicated AffectedTargets.
func (d FinancialExceptionDetail) Canonical() (FinancialExceptionDetail, error) {
	if !IsValidFinancialExceptionCategory(d.Category) {
		return FinancialExceptionDetail{}, contractjson.At("category", errors.New("category must be a canonical financial exception category"))
	}
	if !equitySlugRe.MatchString(d.Domain) {
		return FinancialExceptionDetail{}, contractjson.At("domain", errors.New("domain must match ^[a-z0-9][a-z0-9._-]{0,63}$"))
	}
	if err := ValidateNoCredentialMaterial("domain", d.Domain); err != nil {
		return FinancialExceptionDetail{}, err
	}
	if !IsValidFinancialExceptionSeverity(d.Severity) {
		return FinancialExceptionDetail{}, contractjson.At("severity", errors.New("severity must be info, warning, or blocking"))
	}
	if err := d.Period.Validate(); err != nil {
		return FinancialExceptionDetail{}, contractjson.At("period", err)
	}
	affectedTargets, err := canonicalizeAffectedTargets("affectedTargets", d.AffectedTargets)
	if err != nil {
		return FinancialExceptionDetail{}, err
	}
	evidenceSummary, err := validateDecisionTextField("evidenceSummary", d.EvidenceSummary, true, FinancialExceptionMaxEvidenceSummaryBytes)
	if err != nil {
		return FinancialExceptionDetail{}, err
	}
	if err := ValidateNoCredentialMaterial("evidenceSummary", evidenceSummary); err != nil {
		return FinancialExceptionDetail{}, err
	}
	if err := ValidateDocumentID(d.SourceRule); err != nil {
		return FinancialExceptionDetail{}, contractjson.At("sourceRule", err)
	}
	if len(d.SourceRule) > FinancialExceptionMaxSourceRuleBytes {
		return FinancialExceptionDetail{}, contractjson.At("sourceRule", fmt.Errorf("sourceRule must be at most %d UTF-8 bytes", FinancialExceptionMaxSourceRuleBytes))
	}
	if err := ValidateNoCredentialMaterial("sourceRule", d.SourceRule); err != nil {
		return FinancialExceptionDetail{}, err
	}
	if d.AutoResolved && strings.TrimSpace(d.ResolvedReason) == "" {
		return FinancialExceptionDetail{}, contractjson.At("resolvedReason", errors.New("resolvedReason is required when autoResolved is true"))
	}
	resolvedReason, err := validateDecisionTextField("resolvedReason", d.ResolvedReason, false, FinancialExceptionMaxResolvedReasonBytes)
	if err != nil {
		return FinancialExceptionDetail{}, err
	}
	if resolvedReason != "" {
		if err := ValidateNoCredentialMaterial("resolvedReason", resolvedReason); err != nil {
			return FinancialExceptionDetail{}, err
		}
	}
	return FinancialExceptionDetail{
		Category:        d.Category,
		Domain:          d.Domain,
		Severity:        d.Severity,
		CloseBlocking:   d.CloseBlocking,
		FinancialImpact: cloneOtherAssetUSD(d.FinancialImpact),
		Period:          d.Period,
		AffectedTargets: affectedTargets,
		EvidenceSummary: evidenceSummary,
		SourceRule:      d.SourceRule,
		AutoResolved:    d.AutoResolved,
		ResolvedReason:  resolvedReason,
	}, nil
}

// ExceptionState is the v1 domain payload tracking quiet-mode alert handling
// (open, acknowledged, snoozed until a strict civil date, or resolved) keyed
// by canonical fingerprint.
type ExceptionState struct {
	Fingerprint  string                    `json:"fingerprint"`
	Status       ExceptionStatus           `json:"status"`
	SnoozedUntil string                    `json:"snoozedUntil,omitempty"`
	Note         string                    `json:"note,omitempty"`
	UpdatedBy    string                    `json:"updatedBy,omitempty"`
	Financial    *FinancialExceptionDetail `json:"financial,omitempty"`
}

// UnmarshalJSON strictly decodes ExceptionState, rejecting unknown fields,
// duplicate keys, missing required fields, nulls, and explicit blank optional
// fields with RFC 6901 JSON Pointer errors.
func (s *ExceptionState) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Fingerprint  string                    `json:"fingerprint"`
		Status       ExceptionStatus           `json:"status"`
		SnoozedUntil *string                   `json:"snoozedUntil,omitempty"`
		Note         *string                   `json:"note,omitempty"`
		UpdatedBy    *string                   `json:"updatedBy,omitempty"`
		Financial    *FinancialExceptionDetail `json:"financial,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	snoozedUntil, err := decodeOptionalNonblankString("snoozedUntil", wire.SnoozedUntil)
	if err != nil {
		return err
	}
	note, err := decodeOptionalNonblankString("note", wire.Note)
	if err != nil {
		return err
	}
	updatedBy, err := decodeOptionalNonblankString("updatedBy", wire.UpdatedBy)
	if err != nil {
		return err
	}
	*s = ExceptionState{
		Fingerprint:  wire.Fingerprint,
		Status:       wire.Status,
		SnoozedUntil: snoozedUntil,
		Note:         note,
		UpdatedBy:    updatedBy,
		Financial:    wire.Financial,
	}
	return nil
}

// Validate checks all ExceptionState/v1 domain invariants, snooze boundary
// presence/absence rules, and offline secret scanning without mutating s.
func (s ExceptionState) Validate() error {
	_, err := s.Canonical()
	return err
}

// Canonical validates s and returns a copy with trimmed Note.
func (s ExceptionState) Canonical() (ExceptionState, error) {
	if err := ValidateExceptionFingerprint(s.Fingerprint); err != nil {
		return ExceptionState{}, contractjson.At("fingerprint", err)
	}
	if !s.Status.IsValid() {
		return ExceptionState{}, contractjson.At("status", errors.New("status must be open, acknowledged, snoozed, or resolved"))
	}
	if s.Status == ExceptionStatusSnoozed {
		if s.SnoozedUntil == "" {
			return ExceptionState{}, contractjson.At("snoozedUntil", errors.New("snoozedUntil is required when status is snoozed"))
		}
		if err := validateDocumentCivilDate(s.SnoozedUntil); err != nil {
			return ExceptionState{}, contractjson.At("snoozedUntil", err)
		}
	} else if s.SnoozedUntil != "" {
		return ExceptionState{}, contractjson.At("snoozedUntil", errors.New("snoozedUntil is only allowed when status is snoozed"))
	}
	note, err := validateDecisionTextField("note", s.Note, false, ExceptionStateMaxNoteBytes)
	if err != nil {
		return ExceptionState{}, err
	}
	if s.UpdatedBy != "" {
		if err := ValidateDocumentID(s.UpdatedBy); err != nil {
			return ExceptionState{}, contractjson.At("updatedBy", err)
		}
		if len(s.UpdatedBy) > ExceptionStateMaxUpdatedByBytes {
			return ExceptionState{}, contractjson.At("updatedBy", fmt.Errorf("updatedBy must be at most %d UTF-8 bytes", ExceptionStateMaxUpdatedByBytes))
		}
		if err := ValidateNoSecretMaterial("updatedBy", s.UpdatedBy); err != nil {
			return ExceptionState{}, err
		}
	}
	var financialOut *FinancialExceptionDetail
	if s.Financial != nil {
		canonFin, err := s.Financial.Canonical()
		if err != nil {
			return ExceptionState{}, contractjson.At("financial", err)
		}
		if canonFin.AutoResolved && s.Status != ExceptionStatusResolved {
			return ExceptionState{}, contractjson.At("financial", contractjson.At("autoResolved", errors.New("autoResolved requires status to be resolved")))
		}
		financialOut = &canonFin
	}
	return ExceptionState{
		Fingerprint:  s.Fingerprint,
		Status:       s.Status,
		SnoozedUntil: s.SnoozedUntil,
		Note:         note,
		UpdatedBy:    s.UpdatedBy,
		Financial:    financialOut,
	}, nil
}

// SaveExceptionStateRequest creates (expectedRevision omitted) or replaces
// (expectedRevision set to the observed C0 revision) a versioned ExceptionState.
type SaveExceptionStateRequest struct {
	Payload          ExceptionState `json:"payload"`
	EffectiveAt      string         `json:"effectiveAt"`
	ExpectedRevision Revision       `json:"expectedRevision,omitempty"`
	ActorEntityID    string         `json:"actorEntityId,omitempty"`
	SourceDocID      string         `json:"sourceDocId,omitempty"`
	ProposalID       string         `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveExceptionStateRequest.
func (r *SaveExceptionStateRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          ExceptionState `json:"payload"`
		EffectiveAt      string         `json:"effectiveAt"`
		ExpectedRevision *Revision      `json:"expectedRevision,omitempty"`
		ActorEntityID    *string        `json:"actorEntityId,omitempty"`
		SourceDocID      *string        `json:"sourceDocId,omitempty"`
		ProposalID       *string        `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = SaveExceptionStateRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks SaveExceptionStateRequest without mutating r.
func (r SaveExceptionStateRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveExceptionStateRequest) Canonical() (SaveExceptionStateRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveExceptionStateRequest{}, contractjson.At("payload", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return SaveExceptionStateRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveExceptionStateRequest{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return SaveExceptionStateRequest{}, err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return SaveExceptionStateRequest{}, err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return SaveExceptionStateRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// GetExceptionStateRequest fetches the current active ExceptionState envelope
// by canonical fingerprint, or resolves the bi-temporal revision effective on
// AsOf (YYYY-MM-DD).
type GetExceptionStateRequest struct {
	Fingerprint string `json:"fingerprint"`
	AsOf        string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetExceptionStateRequest.
func (r *GetExceptionStateRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Fingerprint string  `json:"fingerprint"`
		AsOf        *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	*r = GetExceptionStateRequest{
		Fingerprint: wire.Fingerprint,
		AsOf:        asOf,
	}
	return nil
}

// Validate checks Fingerprint and optional AsOf on GetExceptionStateRequest.
func (r GetExceptionStateRequest) Validate() error {
	if err := ValidateExceptionFingerprint(r.Fingerprint); err != nil {
		return contractjson.At("fingerprint", err)
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ListExceptionStatesRequest lists active ExceptionState envelopes optionally
// filtered by status, fingerprint prefix, and bi-temporal asOf civil date.
type ListExceptionStatesRequest struct {
	Status ExceptionStatus `json:"status,omitempty"`
	Prefix string          `json:"prefix,omitempty"`
	AsOf   string          `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListExceptionStatesRequest.
func (r *ListExceptionStatesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Status *ExceptionStatus `json:"status,omitempty"`
		Prefix *string          `json:"prefix,omitempty"`
		AsOf   *string          `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var status ExceptionStatus
	if wire.Status != nil {
		if strings.TrimSpace(string(*wire.Status)) == "" {
			return contractjson.At("status", errors.New("status must be nonblank when supplied"))
		}
		status = *wire.Status
	}
	prefix, err := decodeOptionalNonblankString("prefix", wire.Prefix)
	if err != nil {
		return err
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	*r = ListExceptionStatesRequest{
		Status: status,
		Prefix: prefix,
		AsOf:   asOf,
	}
	return nil
}

// Validate checks optional status, prefix, and asOf filters on ListExceptionStatesRequest.
func (r ListExceptionStatesRequest) Validate() error {
	if r.Status != "" && !r.Status.IsValid() {
		return contractjson.At("status", errors.New("status must be open, acknowledged, snoozed, or resolved"))
	}
	if r.Prefix != "" {
		if err := ValidateExceptionFingerprint(r.Prefix); err != nil {
			return contractjson.At("prefix", err)
		}
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// ArchiveExceptionStateRequest tombstones an active ExceptionState using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveExceptionStateRequest struct {
	Fingerprint      string   `json:"fingerprint"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveExceptionStateRequest.
func (r *ArchiveExceptionStateRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Fingerprint      string   `json:"fingerprint"`
		EffectiveAt      string   `json:"effectiveAt"`
		ExpectedRevision Revision `json:"expectedRevision"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
		SourceDocID      *string  `json:"sourceDocId,omitempty"`
		ProposalID       *string  `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = ArchiveExceptionStateRequest{
		Fingerprint:      wire.Fingerprint,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	return nil
}

// Validate checks ArchiveExceptionStateRequest fields without mutating r.
func (r ArchiveExceptionStateRequest) Validate() error {
	if err := ValidateExceptionFingerprint(r.Fingerprint); err != nil {
		return contractjson.At("fingerprint", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", err)
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}
