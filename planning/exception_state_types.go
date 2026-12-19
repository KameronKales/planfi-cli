package planning

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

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

// ExceptionState is the v1 domain payload tracking quiet-mode alert handling
// (open, acknowledged, snoozed until a strict civil date, or resolved) keyed
// by canonical fingerprint.
type ExceptionState struct {
	Fingerprint  string          `json:"fingerprint"`
	Status       ExceptionStatus `json:"status"`
	SnoozedUntil string          `json:"snoozedUntil,omitempty"`
	Note         string          `json:"note,omitempty"`
	UpdatedBy    string          `json:"updatedBy,omitempty"`
}

// UnmarshalJSON strictly decodes ExceptionState, rejecting unknown fields,
// duplicate keys, missing required fields, nulls, and explicit blank optional
// fields with RFC 6901 JSON Pointer errors.
func (s *ExceptionState) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Fingerprint  string          `json:"fingerprint"`
		Status       ExceptionStatus `json:"status"`
		SnoozedUntil *string         `json:"snoozedUntil,omitempty"`
		Note         *string         `json:"note,omitempty"`
		UpdatedBy    *string         `json:"updatedBy,omitempty"`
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
	return ExceptionState{
		Fingerprint:  s.Fingerprint,
		Status:       s.Status,
		SnoozedUntil: s.SnoozedUntil,
		Note:         note,
		UpdatedBy:    s.UpdatedBy,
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
