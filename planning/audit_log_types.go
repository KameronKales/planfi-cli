package planning

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const (
	// DefaultAuditLogLimit is the default page size when AuditLogRequest.Limit is omitted.
	DefaultAuditLogLimit = 50
	// MinAuditLogLimit is the minimum explicit page size for AuditLogRequest.
	MinAuditLogLimit = 1
	// MaxAuditLogLimit is the maximum page size for AuditLogRequest.
	MaxAuditLogLimit = 200
)

// AuditLogTargetRef identifies a versioned household record by its stable public
// domain identifier and ordered key parts (for example, domain "document-ref"
// with keyParts ["deed-a"], or "household-currency-record" with [kind, id]).
type AuditLogTargetRef struct {
	Domain   string   `json:"domain"`
	KeyParts []string `json:"keyParts"`
}

func (ref *AuditLogTargetRef) UnmarshalJSON(raw []byte) error {
	type wire AuditLogTargetRef
	return contractjson.Object(raw, (*wire)(ref))
}

// Validate checks that ref names a nonblank domain and at least one valid key part.
func (ref AuditLogTargetRef) Validate() error {
	if err := ValidateDocumentID(ref.Domain); err != nil {
		return contractjson.At("domain", err)
	}
	if len(ref.KeyParts) == 0 {
		return contractjson.At("keyParts", errors.New("keyParts must contain at least one key part"))
	}
	for i, part := range ref.KeyParts {
		idx := strconv.Itoa(i)
		if part == "" {
			return contractjson.At("keyParts", contractjson.At(idx, errors.New("key part must be nonempty")))
		}
		if !utf8.ValidString(part) {
			return contractjson.At("keyParts", contractjson.At(idx, errors.New("key part must be valid UTF-8")))
		}
		if strings.IndexFunc(part, unicode.IsControl) >= 0 {
			return contractjson.At("keyParts", contractjson.At(idx, errors.New("key part must not contain control characters")))
		}
		if len(part) > MaxDocumentURIBytes {
			return contractjson.At("keyParts", contractjson.At(idx, fmt.Errorf("key part exceeds %d UTF-8 bytes", MaxDocumentURIBytes)))
		}
	}
	return nil
}

// AuditLogEntry records strictly metadata-only C0 revision envelope attributes
// for a single immutable household revision. Payload bodies, local URIs, and
// advisor contact details are intentionally excluded from this contract.
type AuditLogEntry struct {
	TargetRef     AuditLogTargetRef `json:"targetRef"`
	Revision      Revision          `json:"revision"`
	Status        EnvelopeStatus    `json:"status"`
	EffectiveAt   string            `json:"effectiveAt"`
	RecordedAt    string            `json:"recordedAt"`
	ActorEntityID string            `json:"actorEntityId,omitempty"`
	SourceDocID   string            `json:"sourceDocId,omitempty"`
	ProposalID    string            `json:"proposalId,omitempty"`
}

func (e *AuditLogEntry) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef     AuditLogTargetRef `json:"targetRef"`
		Revision      Revision          `json:"revision"`
		Status        EnvelopeStatus    `json:"status"`
		EffectiveAt   string            `json:"effectiveAt"`
		RecordedAt    string            `json:"recordedAt"`
		ActorEntityID *string           `json:"actorEntityId,omitempty"`
		SourceDocID   *string           `json:"sourceDocId,omitempty"`
		ProposalID    *string           `json:"proposalId,omitempty"`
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
	*e = AuditLogEntry{
		TargetRef:     wire.TargetRef,
		Revision:      wire.Revision,
		Status:        wire.Status,
		EffectiveAt:   wire.EffectiveAt,
		RecordedAt:    wire.RecordedAt,
		ActorEntityID: actorID,
		SourceDocID:   sourceDocID,
		ProposalID:    proposalID,
	}
	return nil
}

// Validate checks that e carries valid metadata-only C0 envelope fields.
func (e AuditLogEntry) Validate() error {
	if err := e.TargetRef.Validate(); err != nil {
		return contractjson.At("targetRef", err)
	}
	if _, err := storage.ParseCanonicalRevision(e.Revision.String()); err != nil {
		return contractjson.At("revision", err)
	}
	if e.Status != EnvelopeStatusActive && e.Status != EnvelopeStatusTombstoned {
		return contractjson.At("status", fmt.Errorf("status must be %q or %q", EnvelopeStatusActive, EnvelopeStatusTombstoned))
	}
	if err := validateDocumentCivilDate(e.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ValidateRecordedAt(e.RecordedAt); err != nil {
		return contractjson.At("recordedAt", err)
	}
	if err := validateOptionalProvenanceID("actorEntityId", e.ActorEntityID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("sourceDocId", e.SourceDocID); err != nil {
		return err
	}
	if err := validateOptionalProvenanceID("proposalId", e.ProposalID); err != nil {
		return err
	}
	return nil
}

// CompareAuditLogEntry defines the canonical ascending sort order for audit log
// rows: recorded UTC instant, canonical domain, keyParts in byte order, and
// numeric revision.
func CompareAuditLogEntry(a, b AuditLogEntry) int {
	aTime, aErr := storage.ValidateRecordedAt(a.RecordedAt)
	bTime, bErr := storage.ValidateRecordedAt(b.RecordedAt)
	if aErr == nil && bErr == nil {
		if c := aTime.Compare(bTime); c != 0 {
			return c
		}
	} else if c := strings.Compare(a.RecordedAt, b.RecordedAt); c != 0 {
		return c
	}
	if c := strings.Compare(a.TargetRef.Domain, b.TargetRef.Domain); c != 0 {
		return c
	}
	if c := slices.Compare(a.TargetRef.KeyParts, b.TargetRef.KeyParts); c != 0 {
		return c
	}
	aRev, aRevErr := storage.ParseCanonicalRevision(a.Revision.String())
	bRev, bRevErr := storage.ParseCanonicalRevision(b.Revision.String())
	if aRevErr == nil && bRevErr == nil {
		return cmp.Compare(aRev, bRev)
	}
	return strings.Compare(a.Revision.String(), b.Revision.String())
}

// AuditLogRequest queries immutable C0 revision envelopes across covered
// household domains using conjunctive filters, optional ViewScope or
// composable VisibilityPolicy redaction (mutually exclusive; defaulting to
// ViewScopeFull when both are omitted), and cursor pagination.
type AuditLogRequest struct {
	TargetRef        *AuditLogTargetRef `json:"targetRef,omitempty"`
	ActorEntityID    string             `json:"actorEntityId,omitempty"`
	SourceDocID      string             `json:"sourceDocId,omitempty"`
	ProposalID       string             `json:"proposalId,omitempty"`
	RecordedFrom     string             `json:"recordedFrom,omitempty"`
	RecordedUntil    string             `json:"recordedUntil,omitempty"`
	Limit            int                `json:"limit,omitempty"`
	After            string             `json:"after,omitempty"`
	ViewScope        ViewScope          `json:"viewScope,omitempty"`
	VisibilityPolicy *VisibilityPolicy  `json:"visibilityPolicy,omitempty"`
}

func (r *AuditLogRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef        *AuditLogTargetRef `json:"targetRef,omitempty"`
		ActorEntityID    *string            `json:"actorEntityId,omitempty"`
		SourceDocID      *string            `json:"sourceDocId,omitempty"`
		ProposalID       *string            `json:"proposalId,omitempty"`
		RecordedFrom     *string            `json:"recordedFrom,omitempty"`
		RecordedUntil    *string            `json:"recordedUntil,omitempty"`
		Limit            *int               `json:"limit,omitempty"`
		After            *string            `json:"after,omitempty"`
		ViewScope        *ViewScope         `json:"viewScope,omitempty"`
		VisibilityPolicy *VisibilityPolicy  `json:"visibilityPolicy,omitempty"`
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
	recordedFrom, err := decodeOptionalNonblankString("recordedFrom", wire.RecordedFrom)
	if err != nil {
		return err
	}
	recordedUntil, err := decodeOptionalNonblankString("recordedUntil", wire.RecordedUntil)
	if err != nil {
		return err
	}
	limit := 0
	if wire.Limit != nil {
		if *wire.Limit < MinAuditLogLimit || *wire.Limit > MaxAuditLogLimit {
			return contractjson.At("limit", fmt.Errorf("limit must be between %d and %d", MinAuditLogLimit, MaxAuditLogLimit))
		}
		limit = *wire.Limit
	}
	after, err := decodeOptionalNonblankString("after", wire.After)
	if err != nil {
		return err
	}
	var viewScope ViewScope
	if wire.ViewScope != nil {
		viewScope = *wire.ViewScope
	}
	if _, err := ResolveRequestVisibilityPolicy(viewScope, wire.VisibilityPolicy, ViewScopeFull); err != nil {
		return err
	}
	*r = AuditLogRequest{
		TargetRef:        wire.TargetRef,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
		RecordedFrom:     recordedFrom,
		RecordedUntil:    recordedUntil,
		Limit:            limit,
		After:            after,
		ViewScope:        viewScope,
		VisibilityPolicy: wire.VisibilityPolicy,
	}
	return nil
}

// EffectiveLimit returns the resolved page size, defaulting an omitted limit
// (0) to DefaultAuditLogLimit (50).
func (r AuditLogRequest) EffectiveLimit() int {
	if r.Limit == 0 {
		return DefaultAuditLogLimit
	}
	return r.Limit
}

// EffectiveViewScope returns the resolved ViewScope, defaulting an omitted
// ViewScope ("") to ViewScopeFull.
func (r AuditLogRequest) EffectiveViewScope() ViewScope {
	if r.ViewScope == "" {
		return ViewScopeFull
	}
	return r.ViewScope
}

// Validate checks filter fields, limit bounds (default 50, valid 1..200),
// and the half-open [recordedFrom, recordedUntil) interval.
func (r AuditLogRequest) Validate() error {
	if r.TargetRef != nil {
		if err := r.TargetRef.Validate(); err != nil {
			return contractjson.At("targetRef", err)
		}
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
	var fromTime, untilTime time.Time
	hasFrom := r.RecordedFrom != ""
	hasUntil := r.RecordedUntil != ""
	if hasFrom {
		var err error
		fromTime, err = storage.ValidateRecordedAt(r.RecordedFrom)
		if err != nil {
			return contractjson.At("recordedFrom", err)
		}
	}
	if hasUntil {
		var err error
		untilTime, err = storage.ValidateRecordedAt(r.RecordedUntil)
		if err != nil {
			return contractjson.At("recordedUntil", err)
		}
	}
	if hasFrom && hasUntil && !fromTime.Before(untilTime) {
		return contractjson.At("recordedUntil", errors.New("recordedUntil must be strictly after recordedFrom for half-open [recordedFrom, recordedUntil)"))
	}
	if r.Limit < 0 || r.Limit > MaxAuditLogLimit {
		return contractjson.At("limit", fmt.Errorf("limit must be between %d and %d", MinAuditLogLimit, MaxAuditLogLimit))
	}
	if err := validateDocumentText("after", r.After, false, MaxDocumentURIBytes, false); err != nil {
		return err
	}
	if _, err := ResolveRequestVisibilityPolicy(r.ViewScope, r.VisibilityPolicy, ViewScopeFull); err != nil {
		return err
	}
	return nil
}

// AuditLogResult is the deterministic paginated output of AuditLog.
// ScopeMeta is omitted for pure 6-preset requests to preserve bit-for-bit C8
// preset output parity and populated with ViewScopeCustom and the canonical
// 64-hex PolicyDigest for custom VisibilityPolicy/v1 projections.
type AuditLogResult struct {
	Entries        []AuditLogEntry      `json:"entries"`
	CoveredDomains []string             `json:"coveredDomains"`
	NextCursor     string               `json:"nextCursor,omitempty"`
	ScopeMeta      *ScopeProjectionMeta `json:"scopeMeta,omitempty"`
}

func (res *AuditLogResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Entries        []AuditLogEntry      `json:"entries"`
		CoveredDomains []string             `json:"coveredDomains"`
		NextCursor     *string              `json:"nextCursor,omitempty"`
		ScopeMeta      *ScopeProjectionMeta `json:"scopeMeta,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	nextCursor, err := decodeOptionalNonblankString("nextCursor", wire.NextCursor)
	if err != nil {
		return err
	}
	*res = AuditLogResult{
		Entries:        wire.Entries,
		CoveredDomains: wire.CoveredDomains,
		NextCursor:     nextCursor,
		ScopeMeta:      wire.ScopeMeta,
	}
	return nil
}

func (res AuditLogResult) Validate() error {
	for i, entry := range res.Entries {
		if err := entry.Validate(); err != nil {
			return contractjson.At("entries", contractjson.At(strconv.Itoa(i), err))
		}
	}
	for i, domain := range res.CoveredDomains {
		if err := ValidateDocumentID(domain); err != nil {
			return contractjson.At("coveredDomains", contractjson.At(strconv.Itoa(i), err))
		}
	}
	if err := validateDocumentText("nextCursor", res.NextCursor, false, MaxDocumentURIBytes, false); err != nil {
		return err
	}
	if res.ScopeMeta != nil {
		if err := res.ScopeMeta.Validate(); err != nil {
			return contractjson.At("scopeMeta", err)
		}
	}
	return nil
}
