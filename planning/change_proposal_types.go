package planning

import (
	"bytes"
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
	// ChangeProposalSchemaVersion is the current VersionedEnvelope schemaVersion
	// for ChangeProposal payloads.
	ChangeProposalSchemaVersion = 1

	// ChangeProposalMaxIDBytes is the inclusive maximum ASCII byte length for
	// canonical ChangeProposal identifiers.
	ChangeProposalMaxIDBytes = 64

	// ChangeProposalMaxTitleBytes is the inclusive maximum UTF-8 byte length for
	// trimmed ChangeProposal.Title values.
	ChangeProposalMaxTitleBytes = 160

	// ChangeProposalMaxSummaryBytes is the inclusive maximum UTF-8 byte length
	// for trimmed ChangeProposal.Summary values.
	ChangeProposalMaxSummaryBytes = 1024

	// ChangeProposalMaxProposedByBytes is the inclusive maximum UTF-8 byte length
	// for trimmed ChangeProposal.ProposedBy values.
	ChangeProposalMaxProposedByBytes = 128

	// ChangeProposalMaxRejectedByBytes is the inclusive maximum UTF-8 byte length
	// for trimmed ChangeProposal.RejectedBy values.
	ChangeProposalMaxRejectedByBytes = 128

	// ChangeProposalMaxRejectionReasonBytes is the inclusive maximum UTF-8 byte
	// length for trimmed ChangeProposal.RejectionReason values.
	ChangeProposalMaxRejectionReasonBytes = 512

	// ChangeProposalMaxOperations is the inclusive maximum number of operations
	// permitted in a single ChangeProposal batch.
	ChangeProposalMaxOperations = 50

	// ChangeProposalMaxApprovedBy is the inclusive maximum number of unique
	// approving HouseholdEntity IDs permitted on a ChangeProposal or commit
	// request.
	ChangeProposalMaxApprovedBy = 10

	changeProposalCollection         = "changeproposal"
	changeProposalCurrentCollection  = "v1/changeproposal"
	changeProposalRevisionCollection = "v1/changeproposalrev"
)

var canonicalChangeProposalIDRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$`)

// ValidateChangeProposalID validates a canonical ChangeProposal identifier
// (1..64 ASCII bytes matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$).
func ValidateChangeProposalID(id string) error {
	if err := ValidateDocumentID(id); err != nil {
		return err
	}
	if len(id) > ChangeProposalMaxIDBytes || !canonicalChangeProposalIDRe.MatchString(id) {
		return contractjson.Invalid(fmt.Errorf("id must be 1..%d ASCII characters matching ^[a-zA-Z0-9][a-zA-Z0-9._:-]{0,63}$", ChangeProposalMaxIDBytes))
	}
	return nil
}

// ChangeProposalStatus represents the lifecycle state of a ChangeProposal.
type ChangeProposalStatus string

const (
	ChangeProposalStatusPending   ChangeProposalStatus = "pending"
	ChangeProposalStatusCommitted ChangeProposalStatus = "committed"
	ChangeProposalStatusRejected  ChangeProposalStatus = "rejected"
)

// IsValid reports whether s is one of pending, committed, or rejected.
func (s ChangeProposalStatus) IsValid() bool {
	switch s {
	case ChangeProposalStatusPending,
		ChangeProposalStatusCommitted,
		ChangeProposalStatusRejected:
		return true
	default:
		return false
	}
}

// String returns the canonical ChangeProposalStatus wire value.
func (s ChangeProposalStatus) String() string { return string(s) }

// Authoritative 22 C1-C5 and C10 C0 target operation verbs permitted inside a
// ChangeProposal/v1 batch (11 save-* and 11 archive-* across all 11 pure C0
// domains). Any other verb fails closed with ErrInvalidInput at /operations/i/op.
const (
	ChangeProposalOpSaveHouseholdEntity     = "save-household-entity"
	ChangeProposalOpArchiveHouseholdEntity  = "archive-household-entity"
	ChangeProposalOpSaveEstateInstrument    = "save-estate-instrument"
	ChangeProposalOpArchiveEstateInstrument = "archive-estate-instrument"
	ChangeProposalOpSaveOwnershipEdge       = "save-ownership-edge"
	ChangeProposalOpArchiveOwnershipEdge    = "archive-ownership-edge"
	ChangeProposalOpSaveDocumentRef         = "save-document-ref"
	ChangeProposalOpArchiveDocumentRef      = "archive-document-ref"
	ChangeProposalOpSaveAdvisorContact      = "save-advisor-contact"
	ChangeProposalOpArchiveAdvisorContact   = "archive-advisor-contact"
	ChangeProposalOpSaveOtherAsset          = "save-other-asset"
	ChangeProposalOpArchiveOtherAsset       = "archive-other-asset"
	ChangeProposalOpSaveInsurancePolicy     = "save-insurance-policy"
	ChangeProposalOpArchiveInsurancePolicy  = "archive-insurance-policy"
	ChangeProposalOpSaveHouseholdMandate    = "save-household-mandate"
	ChangeProposalOpArchiveHouseholdMandate = "archive-household-mandate"
	ChangeProposalOpSaveHouseholdGoal       = "save-household-goal"
	ChangeProposalOpArchiveHouseholdGoal    = "archive-household-goal"
	ChangeProposalOpSaveLifeEvent           = "save-life-event"
	ChangeProposalOpArchiveLifeEvent        = "archive-life-event"
	ChangeProposalOpSaveBaselinePlan        = "save-baseline-plan"
	ChangeProposalOpArchiveBaselinePlan     = "archive-baseline-plan"
)

var changeProposalOpDomains = map[string]string{
	ChangeProposalOpSaveHouseholdEntity:     "household-entity",
	ChangeProposalOpArchiveHouseholdEntity:  "household-entity",
	ChangeProposalOpSaveEstateInstrument:    "estate-instrument",
	ChangeProposalOpArchiveEstateInstrument: "estate-instrument",
	ChangeProposalOpSaveOwnershipEdge:       "ownership-edge",
	ChangeProposalOpArchiveOwnershipEdge:    "ownership-edge",
	ChangeProposalOpSaveDocumentRef:         "document-ref",
	ChangeProposalOpArchiveDocumentRef:      "document-ref",
	ChangeProposalOpSaveAdvisorContact:      "advisor-contact",
	ChangeProposalOpArchiveAdvisorContact:   "advisor-contact",
	ChangeProposalOpSaveOtherAsset:          "other-asset",
	ChangeProposalOpArchiveOtherAsset:       "other-asset",
	ChangeProposalOpSaveInsurancePolicy:     "insurance-policy",
	ChangeProposalOpArchiveInsurancePolicy:  "insurance-policy",
	ChangeProposalOpSaveHouseholdMandate:    "household-mandate",
	ChangeProposalOpArchiveHouseholdMandate: "household-mandate",
	ChangeProposalOpSaveHouseholdGoal:       "household-goal",
	ChangeProposalOpArchiveHouseholdGoal:    "household-goal",
	ChangeProposalOpSaveLifeEvent:           "household-life-event",
	ChangeProposalOpArchiveLifeEvent:        "household-life-event",
	ChangeProposalOpSaveBaselinePlan:        "baseline-plan",
	ChangeProposalOpArchiveBaselinePlan:     "baseline-plan",
}

// ChangeProposalOpDomain returns the authoritative C0 public domain name for op
// if op is one of the 22 supported C1-C5 and C10 ChangeProposal target verbs.
func ChangeProposalOpDomain(op string) (string, bool) {
	domain, ok := changeProposalOpDomains[op]
	return domain, ok
}

// IsSupportedChangeProposalOp reports whether op is in the 22-verb C1-C5 and
// C10 ChangeProposal/v1 allowlist.
func IsSupportedChangeProposalOp(op string) bool {
	_, ok := changeProposalOpDomains[op]
	return ok
}

// IsChangeProposalArchiveOp reports whether op is one of the 11 supported
// archive-* ChangeProposal target verbs.
func IsChangeProposalArchiveOp(op string) bool {
	return IsSupportedChangeProposalOp(op) && strings.HasPrefix(op, "archive-")
}

// IsChangeProposalSaveOp reports whether op is one of the 11 supported save-*
// ChangeProposal target verbs.
func IsChangeProposalSaveOp(op string) bool {
	return IsSupportedChangeProposalOp(op) && strings.HasPrefix(op, "save-")
}

// ChangeProposalSupportedOps returns a sorted copy of all 22 authoritative
// C1-C5 and C10 C0 operation verbs permitted in ChangeProposal/v1.
func ChangeProposalSupportedOps() []string {
	ops := make([]string, 0, len(changeProposalOpDomains))
	for op := range changeProposalOpDomains {
		ops = append(ops, op)
	}
	slices.Sort(ops)
	return ops
}

// ChangeProposalOperation represents one staged C1-C5 or C10 save-* or
// archive-* mutation inside a ChangeProposal batch.
type ChangeProposalOperation struct {
	Op               string            `json:"op"`
	TargetRef        AuditLogTargetRef `json:"targetRef"`
	ExpectedRevision Revision          `json:"expectedRevision,omitempty"`
	EffectiveAt      string            `json:"effectiveAt,omitempty"`
	Payload          json.RawMessage   `json:"payload,omitempty"`
}

// UnmarshalJSON strictly decodes ChangeProposalOperation, rejecting unknown
// fields, duplicate keys, missing required fields, nulls, and explicit blank
// optional fields with RFC 6901 JSON Pointer errors.
func (op *ChangeProposalOperation) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Op               string            `json:"op"`
		TargetRef        AuditLogTargetRef `json:"targetRef"`
		ExpectedRevision *Revision         `json:"expectedRevision,omitempty"`
		EffectiveAt      *string           `json:"effectiveAt,omitempty"`
		Payload          json.RawMessage   `json:"payload,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	var payload json.RawMessage
	if len(wire.Payload) > 0 {
		payload = bytes.Clone(wire.Payload)
	}
	*op = ChangeProposalOperation{
		Op:               wire.Op,
		TargetRef:        wire.TargetRef,
		ExpectedRevision: expectedRev,
		EffectiveAt:      effectiveAt,
		Payload:          payload,
	}
	return nil
}

// Validate checks ChangeProposalOperation invariants without mutating op.
func (op ChangeProposalOperation) Validate() error {
	_, err := op.Canonical()
	return err
}

// Canonical validates op and returns a cloned copy with trimmed raw Payload.
func (op ChangeProposalOperation) Canonical() (ChangeProposalOperation, error) {
	domain, ok := ChangeProposalOpDomain(op.Op)
	if !ok {
		return ChangeProposalOperation{}, contractjson.At("op", fmt.Errorf("unsupported change proposal operation %q", op.Op))
	}
	if err := validateProposalTargetRef(op.Op, domain, op.TargetRef); err != nil {
		return ChangeProposalOperation{}, err
	}
	if op.EffectiveAt != "" {
		if err := validateDocumentCivilDate(op.EffectiveAt); err != nil {
			return ChangeProposalOperation{}, contractjson.At("effectiveAt", err)
		}
	}

	var payload json.RawMessage
	if IsChangeProposalArchiveOp(op.Op) {
		if len(op.Payload) > 0 {
			return ChangeProposalOperation{}, contractjson.At("payload", errors.New("payload must be omitted for archive operations"))
		}
		if op.ExpectedRevision.IsEmpty() {
			return ChangeProposalOperation{}, contractjson.At("expectedRevision", errors.New("expectedRevision is required for archive operations"))
		}
		if _, err := storage.ParseCanonicalRevision(op.ExpectedRevision.String()); err != nil {
			return ChangeProposalOperation{}, contractjson.At("expectedRevision", err)
		}
	} else {
		if !op.ExpectedRevision.IsEmpty() {
			if _, err := storage.ParseCanonicalRevision(op.ExpectedRevision.String()); err != nil {
				return ChangeProposalOperation{}, contractjson.At("expectedRevision", err)
			}
		}
		cleanPayload, err := validateProposalPayloadObject(op.Payload)
		if err != nil {
			return ChangeProposalOperation{}, contractjson.At("payload", err)
		}
		payload = cleanPayload
	}

	return ChangeProposalOperation{
		Op: op.Op,
		TargetRef: AuditLogTargetRef{
			Domain:   op.TargetRef.Domain,
			KeyParts: slices.Clone(op.TargetRef.KeyParts),
		},
		ExpectedRevision: op.ExpectedRevision,
		EffectiveAt:      op.EffectiveAt,
		Payload:          payload,
	}, nil
}

func validateProposalTargetRef(op, expectedDomain string, ref AuditLogTargetRef) error {
	if err := ref.Validate(); err != nil {
		return contractjson.At("targetRef", err)
	}
	if ref.Domain != expectedDomain {
		return contractjson.At("targetRef", contractjson.At("domain", fmt.Errorf("domain %q does not match operation %q (expected %q)", ref.Domain, op, expectedDomain)))
	}
	if len(ref.KeyParts) != 1 {
		return contractjson.At("targetRef", contractjson.At("keyParts", fmt.Errorf("domain %q requires exactly 1 keyPart", expectedDomain)))
	}
	keyPart := ref.KeyParts[0]
	switch expectedDomain {
	case "household-mandate":
		if keyPart != HouseholdMandateDefaultID {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", fmt.Errorf("household-mandate keyPart must be %q", HouseholdMandateDefaultID))))
		}
	case "ownership-edge":
		canon, err := ParseAssetRef(keyPart)
		if err != nil {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", err)))
		}
		if string(canon) != keyPart {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", fmt.Errorf("ownership-edge keyPart %q must be canonical (%q)", keyPart, canon))))
		}
	case "household-entity", "estate-instrument":
		if !inventoryLabel(keyPart) {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", errors.New("keyPart must be a nonempty label without surrounding whitespace or control characters"))))
		}
	case "household-goal":
		if err := ValidateHouseholdGoalID(keyPart); err != nil {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", err)))
		}
	case "household-life-event":
		if err := ValidateHouseholdLifeEventID(keyPart); err != nil {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", err)))
		}
	case "baseline-plan":
		if err := ValidateBaselinePlanID(keyPart); err != nil {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", err)))
		}
	default:
		if err := ValidateDocumentID(keyPart); err != nil {
			return contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At("0", err)))
		}
	}
	return nil
}

func validateProposalPayloadObject(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, contractjson.Invalid(errors.New("payload is required for save operations"))
	}
	if bytes.Equal(trimmed, []byte("null")) {
		return nil, contractjson.Invalid(errors.New("payload cannot be null"))
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	val, err := contractjson.ReadValue(dec)
	if err != nil {
		return nil, err
	}
	if _, ok := val.(map[string]any); !ok {
		return nil, contractjson.Invalid(errors.New("payload must be a JSON object"))
	}
	return bytes.Clone(trimmed), nil
}

// CommittedProposalRevision records the resulting C0 revision envelope metadata
// written for one operation when a ChangeProposal commits atomically.
type CommittedProposalRevision struct {
	Index       int               `json:"index"`
	Op          string            `json:"op"`
	TargetRef   AuditLogTargetRef `json:"targetRef"`
	Revision    Revision          `json:"revision"`
	Status      EnvelopeStatus    `json:"status"`
	EffectiveAt string            `json:"effectiveAt"`
	RecordedAt  string            `json:"recordedAt"`
}

// UnmarshalJSON strictly decodes CommittedProposalRevision.
func (r *CommittedProposalRevision) UnmarshalJSON(raw []byte) error {
	type wire CommittedProposalRevision
	return contractjson.Object(raw, (*wire)(r))
}

// Validate checks CommittedProposalRevision invariants without mutating r.
func (r CommittedProposalRevision) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy.
func (r CommittedProposalRevision) Canonical() (CommittedProposalRevision, error) {
	if r.Index < 0 || r.Index >= ChangeProposalMaxOperations {
		return CommittedProposalRevision{}, contractjson.At("index", fmt.Errorf("index must be between 0 and %d", ChangeProposalMaxOperations-1))
	}
	domain, ok := ChangeProposalOpDomain(r.Op)
	if !ok {
		return CommittedProposalRevision{}, contractjson.At("op", fmt.Errorf("unsupported change proposal operation %q", r.Op))
	}
	if err := validateProposalTargetRef(r.Op, domain, r.TargetRef); err != nil {
		return CommittedProposalRevision{}, err
	}
	if _, err := storage.ParseCanonicalRevision(r.Revision.String()); err != nil {
		return CommittedProposalRevision{}, contractjson.At("revision", err)
	}
	expectedStatus := EnvelopeStatusActive
	if IsChangeProposalArchiveOp(r.Op) {
		expectedStatus = EnvelopeStatusTombstoned
	}
	if r.Status != expectedStatus {
		return CommittedProposalRevision{}, contractjson.At("status", fmt.Errorf("status must be %q for operation %q", expectedStatus, r.Op))
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return CommittedProposalRevision{}, contractjson.At("effectiveAt", err)
	}
	if _, err := ValidateDocumentUTCInstant(r.RecordedAt); err != nil {
		return CommittedProposalRevision{}, contractjson.At("recordedAt", err)
	}
	out := r
	out.TargetRef = AuditLogTargetRef{
		Domain:   r.TargetRef.Domain,
		KeyParts: slices.Clone(r.TargetRef.KeyParts),
	}
	return out, nil
}

// ChangeProposal is the v1 domain payload for a staged multi-record household
// mutation batch supporting dry-run diff previews and atomic commit or reject
// lifecycle transitions.
type ChangeProposal struct {
	ID                   string                      `json:"id"`
	Status               ChangeProposalStatus        `json:"status"`
	Title                string                      `json:"title"`
	Summary              string                      `json:"summary,omitempty"`
	SourceDocumentRefID  string                      `json:"sourceDocumentRefId,omitempty"`
	ProposedBy           string                      `json:"proposedBy"`
	ProposedAt           string                      `json:"proposedAt"`
	EffectiveAt          string                      `json:"effectiveAt"`
	Operations           []ChangeProposalOperation   `json:"operations"`
	ApprovedBy           []string                    `json:"approvedBy,omitempty"`
	StandingAuthID       string                      `json:"standingAuthId,omitempty"`
	StandingAuthRevision Revision                    `json:"standingAuthRevision,omitempty"`
	CommittedAt          string                      `json:"committedAt,omitempty"`
	CommittedRevisions   []CommittedProposalRevision `json:"committedRevisions,omitempty"`
	RejectedBy           string                      `json:"rejectedBy,omitempty"`
	RejectedAt           string                      `json:"rejectedAt,omitempty"`
	RejectionReason      string                      `json:"rejectionReason,omitempty"`
}

// UnmarshalJSON strictly decodes ChangeProposal, rejecting unknown fields,
// duplicate keys, missing required fields, nulls, and explicit blank or empty
// optional terminal fields with RFC 6901 JSON Pointer errors.
func (p *ChangeProposal) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                   string               `json:"id"`
		Status               ChangeProposalStatus `json:"status"`
		Title                string               `json:"title"`
		Summary              *string              `json:"summary,omitempty"`
		SourceDocumentRefID  *string              `json:"sourceDocumentRefId,omitempty"`
		ProposedBy           string               `json:"proposedBy"`
		ProposedAt           string               `json:"proposedAt"`
		EffectiveAt          string               `json:"effectiveAt"`
		Operations           json.RawMessage      `json:"operations"`
		ApprovedBy           json.RawMessage      `json:"approvedBy,omitempty"`
		StandingAuthID       *string              `json:"standingAuthId,omitempty"`
		StandingAuthRevision *Revision            `json:"standingAuthRevision,omitempty"`
		CommittedAt          *string              `json:"committedAt,omitempty"`
		CommittedRevisions   json.RawMessage      `json:"committedRevisions,omitempty"`
		RejectedBy           *string              `json:"rejectedBy,omitempty"`
		RejectedAt           *string              `json:"rejectedAt,omitempty"`
		RejectionReason      *string              `json:"rejectionReason,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	summary, err := decodeOptionalNonblankString("summary", wire.Summary)
	if err != nil {
		return err
	}
	sourceDocRefID, err := decodeOptionalNonblankString("sourceDocumentRefId", wire.SourceDocumentRefID)
	if err != nil {
		return err
	}
	ops, err := decodeStrictObjectSlice[ChangeProposalOperation](wire.Operations)
	if err != nil {
		return contractjson.At("operations", err)
	}
	var approvedBy []string
	if len(wire.ApprovedBy) > 0 {
		approvedBy, err = decodeStrictStringSlice(wire.ApprovedBy)
		if err != nil {
			return contractjson.At("approvedBy", err)
		}
		if len(approvedBy) == 0 {
			return contractjson.At("approvedBy", errors.New("approvedBy must be omitted when empty"))
		}
	}
	committedAt, err := decodeOptionalNonblankString("committedAt", wire.CommittedAt)
	if err != nil {
		return err
	}
	standingAuthID, err := decodeOptionalNonblankString("standingAuthId", wire.StandingAuthID)
	if err != nil {
		return err
	}
	standingAuthRev, err := decodeOptionalRevision("standingAuthRevision", wire.StandingAuthRevision)
	if err != nil {
		return err
	}
	var committedRevisions []CommittedProposalRevision
	if len(wire.CommittedRevisions) > 0 {
		committedRevisions, err = decodeStrictObjectSlice[CommittedProposalRevision](wire.CommittedRevisions)
		if err != nil {
			return contractjson.At("committedRevisions", err)
		}
		if len(committedRevisions) == 0 {
			return contractjson.At("committedRevisions", errors.New("committedRevisions must be omitted when empty"))
		}
	}
	rejectedBy, err := decodeOptionalNonblankString("rejectedBy", wire.RejectedBy)
	if err != nil {
		return err
	}
	rejectedAt, err := decodeOptionalNonblankString("rejectedAt", wire.RejectedAt)
	if err != nil {
		return err
	}
	rejectionReason, err := decodeOptionalNonblankString("rejectionReason", wire.RejectionReason)
	if err != nil {
		return err
	}
	*p = ChangeProposal{
		ID:                   wire.ID,
		Status:               wire.Status,
		Title:                wire.Title,
		Summary:              summary,
		SourceDocumentRefID:  sourceDocRefID,
		ProposedBy:           wire.ProposedBy,
		ProposedAt:           wire.ProposedAt,
		EffectiveAt:          wire.EffectiveAt,
		Operations:           ops,
		ApprovedBy:           approvedBy,
		StandingAuthID:       standingAuthID,
		StandingAuthRevision: standingAuthRev,
		CommittedAt:          committedAt,
		CommittedRevisions:   committedRevisions,
		RejectedBy:           rejectedBy,
		RejectedAt:           rejectedAt,
		RejectionReason:      rejectionReason,
	}
	return nil
}

// Validate checks all ChangeProposal/v1 domain invariants, operation allowlist
// and bounds, mutually exclusive terminal metadata, and offline secret scanning
// without mutating p.
func (p ChangeProposal) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a cloned copy with trimmed text fields,
// canonicalized operations, and sorted ascending approvedBy when committed.
func (p ChangeProposal) Canonical() (ChangeProposal, error) {
	if err := ValidateChangeProposalID(p.ID); err != nil {
		return ChangeProposal{}, contractjson.At("id", err)
	}
	if !p.Status.IsValid() {
		return ChangeProposal{}, contractjson.At("status", errors.New("status must be pending, committed, or rejected"))
	}
	title, err := validateDecisionTextField("title", p.Title, true, ChangeProposalMaxTitleBytes)
	if err != nil {
		return ChangeProposal{}, err
	}
	summary, err := validateDecisionTextField("summary", p.Summary, false, ChangeProposalMaxSummaryBytes)
	if err != nil {
		return ChangeProposal{}, err
	}
	if p.SourceDocumentRefID != "" {
		if err := ValidateDocumentID(p.SourceDocumentRefID); err != nil {
			return ChangeProposal{}, contractjson.At("sourceDocumentRefId", err)
		}
		if err := ValidateNoSecretMaterial("sourceDocumentRefId", p.SourceDocumentRefID); err != nil {
			return ChangeProposal{}, err
		}
	}
	proposedBy, err := validateDecisionTextField("proposedBy", p.ProposedBy, true, ChangeProposalMaxProposedByBytes)
	if err != nil {
		return ChangeProposal{}, err
	}
	proposedTime, err := ValidateDocumentUTCInstant(p.ProposedAt)
	if err != nil {
		return ChangeProposal{}, contractjson.At("proposedAt", err)
	}
	if err := validateDocumentCivilDate(p.EffectiveAt); err != nil {
		return ChangeProposal{}, contractjson.At("effectiveAt", err)
	}
	ops, err := canonicalizeChangeProposalOperations(p.Operations)
	if err != nil {
		return ChangeProposal{}, err
	}

	var (
		approvedBy         []string
		standingAuthID     string
		standingAuthRev    Revision
		committedAt        string
		committedRevisions []CommittedProposalRevision
		rejectedBy         string
		rejectedAt         string
		rejectionReason    string
	)

	switch p.Status {
	case ChangeProposalStatusPending:
		if len(p.ApprovedBy) > 0 {
			return ChangeProposal{}, contractjson.At("approvedBy", errors.New("approvedBy is only allowed when status is committed"))
		}
		if p.StandingAuthID != "" {
			return ChangeProposal{}, contractjson.At("standingAuthId", errors.New("standingAuthId is only allowed when status is committed"))
		}
		if !p.StandingAuthRevision.IsEmpty() {
			return ChangeProposal{}, contractjson.At("standingAuthRevision", errors.New("standingAuthRevision is only allowed when status is committed"))
		}
		if p.CommittedAt != "" {
			return ChangeProposal{}, contractjson.At("committedAt", errors.New("committedAt is only allowed when status is committed"))
		}
		if len(p.CommittedRevisions) > 0 {
			return ChangeProposal{}, contractjson.At("committedRevisions", errors.New("committedRevisions is only allowed when status is committed"))
		}
		if p.RejectedBy != "" {
			return ChangeProposal{}, contractjson.At("rejectedBy", errors.New("rejectedBy is only allowed when status is rejected"))
		}
		if p.RejectedAt != "" {
			return ChangeProposal{}, contractjson.At("rejectedAt", errors.New("rejectedAt is only allowed when status is rejected"))
		}
		if p.RejectionReason != "" {
			return ChangeProposal{}, contractjson.At("rejectionReason", errors.New("rejectionReason is only allowed when status is rejected"))
		}
	case ChangeProposalStatusCommitted:
		if p.RejectedBy != "" {
			return ChangeProposal{}, contractjson.At("rejectedBy", errors.New("rejectedBy is only allowed when status is rejected"))
		}
		if p.RejectedAt != "" {
			return ChangeProposal{}, contractjson.At("rejectedAt", errors.New("rejectedAt is only allowed when status is rejected"))
		}
		if p.RejectionReason != "" {
			return ChangeProposal{}, contractjson.At("rejectionReason", errors.New("rejectionReason is only allowed when status is rejected"))
		}
		hasApprovedBy := len(p.ApprovedBy) > 0
		hasStandingAuth := p.StandingAuthID != "" || !p.StandingAuthRevision.IsEmpty()
		if hasApprovedBy && hasStandingAuth {
			return ChangeProposal{}, contractjson.At("standingAuthId", errors.New("approvedBy and standingAuthId/standingAuthRevision are mutually exclusive"))
		}
		if hasStandingAuth {
			if err := ValidateStandingAuthGrantID(p.StandingAuthID); err != nil {
				return ChangeProposal{}, contractjson.At("standingAuthId", err)
			}
			if p.StandingAuthRevision.IsEmpty() {
				return ChangeProposal{}, contractjson.At("standingAuthRevision", errors.New("standingAuthRevision is required when standingAuthId is set"))
			}
			if _, err := storage.ParseCanonicalRevision(p.StandingAuthRevision.String()); err != nil {
				return ChangeProposal{}, contractjson.At("standingAuthRevision", err)
			}
			standingAuthID = p.StandingAuthID
			standingAuthRev = p.StandingAuthRevision
		} else {
			approvedBy, err = canonicalizeProposalApprovedBy(p.ApprovedBy)
			if err != nil {
				return ChangeProposal{}, err
			}
		}
		if p.CommittedAt == "" {
			return ChangeProposal{}, contractjson.At("committedAt", errors.New("committedAt is required when status is committed"))
		}
		committedTime, err := ValidateDocumentUTCInstant(p.CommittedAt)
		if err != nil {
			return ChangeProposal{}, contractjson.At("committedAt", err)
		}
		if committedTime.Before(proposedTime) {
			return ChangeProposal{}, contractjson.At("committedAt", errors.New("committedAt must not precede proposedAt"))
		}
		committedAt = p.CommittedAt
		committedRevisions, err = canonicalizeCommittedProposalRevisions(p.CommittedRevisions, ops)
		if err != nil {
			return ChangeProposal{}, err
		}
	case ChangeProposalStatusRejected:
		if len(p.ApprovedBy) > 0 {
			return ChangeProposal{}, contractjson.At("approvedBy", errors.New("approvedBy is only allowed when status is committed"))
		}
		if p.StandingAuthID != "" {
			return ChangeProposal{}, contractjson.At("standingAuthId", errors.New("standingAuthId is only allowed when status is committed"))
		}
		if !p.StandingAuthRevision.IsEmpty() {
			return ChangeProposal{}, contractjson.At("standingAuthRevision", errors.New("standingAuthRevision is only allowed when status is committed"))
		}
		if p.CommittedAt != "" {
			return ChangeProposal{}, contractjson.At("committedAt", errors.New("committedAt is only allowed when status is committed"))
		}
		if len(p.CommittedRevisions) > 0 {
			return ChangeProposal{}, contractjson.At("committedRevisions", errors.New("committedRevisions is only allowed when status is committed"))
		}
		rejectedBy, err = validateDecisionTextField("rejectedBy", p.RejectedBy, true, ChangeProposalMaxRejectedByBytes)
		if err != nil {
			return ChangeProposal{}, err
		}
		if p.RejectedAt == "" {
			return ChangeProposal{}, contractjson.At("rejectedAt", errors.New("rejectedAt is required when status is rejected"))
		}
		rejectedTime, err := ValidateDocumentUTCInstant(p.RejectedAt)
		if err != nil {
			return ChangeProposal{}, contractjson.At("rejectedAt", err)
		}
		if rejectedTime.Before(proposedTime) {
			return ChangeProposal{}, contractjson.At("rejectedAt", errors.New("rejectedAt must not precede proposedAt"))
		}
		rejectedAt = p.RejectedAt
		rejectionReason, err = validateDecisionTextField("rejectionReason", p.RejectionReason, false, ChangeProposalMaxRejectionReasonBytes)
		if err != nil {
			return ChangeProposal{}, err
		}
	}

	return ChangeProposal{
		ID:                   p.ID,
		Status:               p.Status,
		Title:                title,
		Summary:              summary,
		SourceDocumentRefID:  p.SourceDocumentRefID,
		ProposedBy:           proposedBy,
		ProposedAt:           p.ProposedAt,
		EffectiveAt:          p.EffectiveAt,
		Operations:           ops,
		ApprovedBy:           approvedBy,
		StandingAuthID:       standingAuthID,
		StandingAuthRevision: standingAuthRev,
		CommittedAt:          committedAt,
		CommittedRevisions:   committedRevisions,
		RejectedBy:           rejectedBy,
		RejectedAt:           rejectedAt,
		RejectionReason:      rejectionReason,
	}, nil
}

func canonicalizeChangeProposalOperations(ops []ChangeProposalOperation) ([]ChangeProposalOperation, error) {
	if len(ops) == 0 {
		return nil, contractjson.At("operations", errors.New("operations must contain between 1 and 50 entries"))
	}
	if len(ops) > ChangeProposalMaxOperations {
		return nil, contractjson.At("operations", fmt.Errorf("operations exceeds maximum of %d entries", ChangeProposalMaxOperations))
	}
	out := make([]ChangeProposalOperation, 0, len(ops))
	for i, op := range ops {
		canon, err := op.Canonical()
		if err != nil {
			return nil, contractjson.At("operations", contractjson.At(strconv.Itoa(i), err))
		}
		out = append(out, canon)
	}
	return slices.Clip(out), nil
}

func canonicalizeProposalApprovedBy(approvedBy []string) ([]string, error) {
	if len(approvedBy) == 0 {
		return nil, contractjson.At("approvedBy", fmt.Errorf("approvedBy must contain between 1 and %d entityIds", ChangeProposalMaxApprovedBy))
	}
	return canonicalizeDecisionApprovedBy(approvedBy)
}

func canonicalizeCommittedProposalRevisions(revs []CommittedProposalRevision, ops []ChangeProposalOperation) ([]CommittedProposalRevision, error) {
	if len(revs) != len(ops) {
		return nil, contractjson.At("committedRevisions", fmt.Errorf("committedRevisions length (%d) must match operations length (%d)", len(revs), len(ops)))
	}
	out := make([]CommittedProposalRevision, 0, len(revs))
	for i, rev := range revs {
		idx := strconv.Itoa(i)
		canon, err := rev.Canonical()
		if err != nil {
			return nil, contractjson.At("committedRevisions", contractjson.At(idx, err))
		}
		if canon.Index != i {
			return nil, contractjson.At("committedRevisions", contractjson.At(idx, contractjson.At("index", fmt.Errorf("index must equal %d", i))))
		}
		if canon.Op != ops[i].Op {
			return nil, contractjson.At("committedRevisions", contractjson.At(idx, contractjson.At("op", fmt.Errorf("op %q must match operations[%d].op %q", canon.Op, i, ops[i].Op))))
		}
		if canon.TargetRef.Domain != ops[i].TargetRef.Domain || !slices.Equal(canon.TargetRef.KeyParts, ops[i].TargetRef.KeyParts) {
			return nil, contractjson.At("committedRevisions", contractjson.At(idx, contractjson.At("targetRef", fmt.Errorf("targetRef must match operations[%d].targetRef", i))))
		}
		out = append(out, canon)
	}
	return slices.Clip(out), nil
}

// ChangeProposalFieldChangeKind identifies the leaf-level JSON diff mutation
// kind emitted by computeCanonicalFieldChanges.
type ChangeProposalFieldChangeKind string

const (
	ChangeProposalFieldAdd     ChangeProposalFieldChangeKind = "add"
	ChangeProposalFieldReplace ChangeProposalFieldChangeKind = "replace"
	ChangeProposalFieldRemove  ChangeProposalFieldChangeKind = "remove"
)

// IsValid reports whether k is add, replace, or remove.
func (k ChangeProposalFieldChangeKind) IsValid() bool {
	switch k {
	case ChangeProposalFieldAdd, ChangeProposalFieldReplace, ChangeProposalFieldRemove:
		return true
	default:
		return false
	}
}

// String returns the canonical ChangeProposalFieldChangeKind wire value.
func (k ChangeProposalFieldChangeKind) String() string { return string(k) }

// ChangeProposalFieldChange describes one deterministic RFC 6901 leaf-level
// field change between pre- and post-operation canonical JSON records.
type ChangeProposalFieldChange struct {
	Pointer string                        `json:"pointer"`
	Kind    ChangeProposalFieldChangeKind `json:"kind"`
	Before  json.RawMessage               `json:"before,omitempty"`
	After   json.RawMessage               `json:"after,omitempty"`
}

// UnmarshalJSON strictly decodes ChangeProposalFieldChange.
func (c *ChangeProposalFieldChange) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Pointer string                        `json:"pointer"`
		Kind    ChangeProposalFieldChangeKind `json:"kind"`
		Before  json.RawMessage               `json:"before,omitempty"`
		After   json.RawMessage               `json:"after,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var before, after json.RawMessage
	if len(wire.Before) > 0 {
		before = bytes.Clone(wire.Before)
	}
	if len(wire.After) > 0 {
		after = bytes.Clone(wire.After)
	}
	*c = ChangeProposalFieldChange{
		Pointer: wire.Pointer,
		Kind:    wire.Kind,
		Before:  before,
		After:   after,
	}
	return nil
}

// Validate checks ChangeProposalFieldChange invariants without mutating c.
func (c ChangeProposalFieldChange) Validate() error {
	_, err := c.Canonical()
	return err
}

// Canonical validates c and returns a cloned copy with trimmed raw values.
func (c ChangeProposalFieldChange) Canonical() (ChangeProposalFieldChange, error) {
	if err := validateRFC6901Pointer(c.Pointer); err != nil {
		return ChangeProposalFieldChange{}, contractjson.At("pointer", err)
	}
	if !c.Kind.IsValid() {
		return ChangeProposalFieldChange{}, contractjson.At("kind", errors.New("kind must be add, replace, or remove"))
	}
	beforeTrim := bytes.TrimSpace(c.Before)
	afterTrim := bytes.TrimSpace(c.After)
	switch c.Kind {
	case ChangeProposalFieldAdd:
		if len(beforeTrim) > 0 {
			return ChangeProposalFieldChange{}, contractjson.At("before", errors.New("before must be omitted when kind is add"))
		}
		if len(afterTrim) == 0 || !json.Valid(afterTrim) {
			return ChangeProposalFieldChange{}, contractjson.At("after", errors.New("after must be valid JSON when kind is add"))
		}
	case ChangeProposalFieldRemove:
		if len(beforeTrim) == 0 || !json.Valid(beforeTrim) {
			return ChangeProposalFieldChange{}, contractjson.At("before", errors.New("before must be valid JSON when kind is remove"))
		}
		if len(afterTrim) > 0 {
			return ChangeProposalFieldChange{}, contractjson.At("after", errors.New("after must be omitted when kind is remove"))
		}
	case ChangeProposalFieldReplace:
		if len(beforeTrim) == 0 || !json.Valid(beforeTrim) {
			return ChangeProposalFieldChange{}, contractjson.At("before", errors.New("before must be valid JSON when kind is replace"))
		}
		if len(afterTrim) == 0 || !json.Valid(afterTrim) {
			return ChangeProposalFieldChange{}, contractjson.At("after", errors.New("after must be valid JSON when kind is replace"))
		}
	}
	var before, after json.RawMessage
	if len(beforeTrim) > 0 {
		before = bytes.Clone(beforeTrim)
	}
	if len(afterTrim) > 0 {
		after = bytes.Clone(afterTrim)
	}
	return ChangeProposalFieldChange{
		Pointer: c.Pointer,
		Kind:    c.Kind,
		Before:  before,
		After:   after,
	}, nil
}

func validateRFC6901Pointer(pointer string) error {
	if pointer == "" {
		return nil
	}
	if !utf8.ValidString(pointer) {
		return contractjson.Invalid(errors.New("pointer must be valid UTF-8"))
	}
	if strings.IndexFunc(pointer, unicode.IsControl) >= 0 {
		return contractjson.Invalid(errors.New("pointer must not contain control characters"))
	}
	if pointer[0] != '/' {
		return contractjson.Invalid(errors.New("pointer must be empty or start with '/'"))
	}
	for i := 0; i < len(pointer); i++ {
		if pointer[i] == '~' {
			if i+1 >= len(pointer) || (pointer[i+1] != '0' && pointer[i+1] != '1') {
				return contractjson.Invalid(errors.New("pointer contains invalid RFC 6901 escape sequence"))
			}
			i++
		}
	}
	return nil
}

// ChangeProposalOperationAction classifies the net state transition produced
// by one operation in a ChangeProposalDiffPreview.
type ChangeProposalOperationAction string

const (
	ChangeProposalActionCreate  ChangeProposalOperationAction = "create"
	ChangeProposalActionUpdate  ChangeProposalOperationAction = "update"
	ChangeProposalActionArchive ChangeProposalOperationAction = "archive"
	ChangeProposalActionNoop    ChangeProposalOperationAction = "noop"
)

// IsValid reports whether a is create, update, archive, or noop.
func (a ChangeProposalOperationAction) IsValid() bool {
	switch a {
	case ChangeProposalActionCreate,
		ChangeProposalActionUpdate,
		ChangeProposalActionArchive,
		ChangeProposalActionNoop:
		return true
	default:
		return false
	}
}

// String returns the canonical ChangeProposalOperationAction wire value.
func (a ChangeProposalOperationAction) String() string { return string(a) }

// ChangeProposalOperationDiff reports the dry-run outcome and sorted ascending
// RFC 6901 leaf fieldChanges for a single operation in a ChangeProposal batch.
type ChangeProposalOperationDiff struct {
	Index            int                           `json:"index"`
	Op               string                        `json:"op"`
	TargetRef        AuditLogTargetRef             `json:"targetRef"`
	Action           ChangeProposalOperationAction `json:"action"`
	CurrentRevision  Revision                      `json:"currentRevision,omitempty"`
	ExpectedRevision Revision                      `json:"expectedRevision,omitempty"`
	EffectiveAt      string                        `json:"effectiveAt"`
	FieldChanges     []ChangeProposalFieldChange   `json:"fieldChanges"`
}

// UnmarshalJSON strictly decodes ChangeProposalOperationDiff.
func (d *ChangeProposalOperationDiff) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Index            int                           `json:"index"`
		Op               string                        `json:"op"`
		TargetRef        AuditLogTargetRef             `json:"targetRef"`
		Action           ChangeProposalOperationAction `json:"action"`
		CurrentRevision  *Revision                     `json:"currentRevision,omitempty"`
		ExpectedRevision *Revision                     `json:"expectedRevision,omitempty"`
		EffectiveAt      string                        `json:"effectiveAt"`
		FieldChanges     json.RawMessage               `json:"fieldChanges"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	currentRev, err := decodeOptionalRevision("currentRevision", wire.CurrentRevision)
	if err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	fieldChanges, err := decodeStrictObjectSlice[ChangeProposalFieldChange](wire.FieldChanges)
	if err != nil {
		return contractjson.At("fieldChanges", err)
	}
	*d = ChangeProposalOperationDiff{
		Index:            wire.Index,
		Op:               wire.Op,
		TargetRef:        wire.TargetRef,
		Action:           wire.Action,
		CurrentRevision:  currentRev,
		ExpectedRevision: expectedRev,
		EffectiveAt:      wire.EffectiveAt,
		FieldChanges:     fieldChanges,
	}
	return nil
}

// Validate checks ChangeProposalOperationDiff invariants without mutating d.
func (d ChangeProposalOperationDiff) Validate() error {
	_, err := d.Canonical()
	return err
}

// Canonical validates d and returns a cloned copy with non-nil FieldChanges.
func (d ChangeProposalOperationDiff) Canonical() (ChangeProposalOperationDiff, error) {
	if d.Index < 0 || d.Index >= ChangeProposalMaxOperations {
		return ChangeProposalOperationDiff{}, contractjson.At("index", fmt.Errorf("index must be between 0 and %d", ChangeProposalMaxOperations-1))
	}
	domain, ok := ChangeProposalOpDomain(d.Op)
	if !ok {
		return ChangeProposalOperationDiff{}, contractjson.At("op", fmt.Errorf("unsupported change proposal operation %q", d.Op))
	}
	if err := validateProposalTargetRef(d.Op, domain, d.TargetRef); err != nil {
		return ChangeProposalOperationDiff{}, err
	}
	if !d.Action.IsValid() {
		return ChangeProposalOperationDiff{}, contractjson.At("action", errors.New("action must be create, update, archive, or noop"))
	}
	if IsChangeProposalArchiveOp(d.Op) && d.Action != ChangeProposalActionArchive {
		return ChangeProposalOperationDiff{}, contractjson.At("action", errors.New("action must be archive for archive operations"))
	}
	if IsChangeProposalSaveOp(d.Op) && d.Action == ChangeProposalActionArchive {
		return ChangeProposalOperationDiff{}, contractjson.At("action", errors.New("action cannot be archive for save operations"))
	}
	if !d.CurrentRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(d.CurrentRevision.String()); err != nil {
			return ChangeProposalOperationDiff{}, contractjson.At("currentRevision", err)
		}
	}
	if !d.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(d.ExpectedRevision.String()); err != nil {
			return ChangeProposalOperationDiff{}, contractjson.At("expectedRevision", err)
		}
	}
	if err := validateDocumentCivilDate(d.EffectiveAt); err != nil {
		return ChangeProposalOperationDiff{}, contractjson.At("effectiveAt", err)
	}
	changes := make([]ChangeProposalFieldChange, 0, len(d.FieldChanges))
	for i, fc := range d.FieldChanges {
		canon, err := fc.Canonical()
		if err != nil {
			return ChangeProposalOperationDiff{}, contractjson.At("fieldChanges", contractjson.At(strconv.Itoa(i), err))
		}
		if i > 0 && canon.Pointer <= changes[i-1].Pointer {
			return ChangeProposalOperationDiff{}, contractjson.At("fieldChanges", contractjson.At(strconv.Itoa(i), contractjson.At("pointer", errors.New("fieldChanges must be strictly sorted ascending by pointer"))))
		}
		changes = append(changes, canon)
	}
	return ChangeProposalOperationDiff{
		Index: d.Index,
		Op:    d.Op,
		TargetRef: AuditLogTargetRef{
			Domain:   d.TargetRef.Domain,
			KeyParts: slices.Clone(d.TargetRef.KeyParts),
		},
		Action:           d.Action,
		CurrentRevision:  d.CurrentRevision,
		ExpectedRevision: d.ExpectedRevision,
		EffectiveAt:      d.EffectiveAt,
		FieldChanges:     changes,
	}, nil
}

// ChangeProposalValidationError reports a structured proposal-level or
// per-operation dry-run failure inside ChangeProposalDiffPreview.
type ChangeProposalValidationError struct {
	OperationIndex *int   `json:"operationIndex,omitempty"`
	Pointer        string `json:"pointer,omitempty"`
	Code           string `json:"code"`
	Message        string `json:"message"`
}

// UnmarshalJSON strictly decodes ChangeProposalValidationError.
func (e *ChangeProposalValidationError) UnmarshalJSON(raw []byte) error {
	var wire struct {
		OperationIndex *int    `json:"operationIndex,omitempty"`
		Pointer        *string `json:"pointer,omitempty"`
		Code           string  `json:"code"`
		Message        string  `json:"message"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	pointer, err := decodeOptionalNonblankString("pointer", wire.Pointer)
	if err != nil {
		return err
	}
	var opIdx *int
	if wire.OperationIndex != nil {
		v := *wire.OperationIndex
		opIdx = &v
	}
	*e = ChangeProposalValidationError{
		OperationIndex: opIdx,
		Pointer:        pointer,
		Code:           wire.Code,
		Message:        wire.Message,
	}
	return nil
}

// Validate checks ChangeProposalValidationError invariants without mutating e.
func (e ChangeProposalValidationError) Validate() error {
	_, err := e.Canonical()
	return err
}

// Canonical validates e and returns a cloned copy with trimmed Message.
func (e ChangeProposalValidationError) Canonical() (ChangeProposalValidationError, error) {
	var opIdx *int
	if e.OperationIndex != nil {
		if *e.OperationIndex < 0 || *e.OperationIndex >= ChangeProposalMaxOperations {
			return ChangeProposalValidationError{}, contractjson.At("operationIndex", fmt.Errorf("operationIndex must be between 0 and %d", ChangeProposalMaxOperations-1))
		}
		v := *e.OperationIndex
		opIdx = &v
	}
	if e.Pointer != "" {
		if err := validateRFC6901Pointer(e.Pointer); err != nil {
			return ChangeProposalValidationError{}, contractjson.At("pointer", err)
		}
	}
	if err := ValidateDocumentID(e.Code); err != nil {
		return ChangeProposalValidationError{}, contractjson.At("code", err)
	}
	msg, err := validateDecisionTextField("message", e.Message, true, ChangeProposalMaxSummaryBytes)
	if err != nil {
		return ChangeProposalValidationError{}, err
	}
	return ChangeProposalValidationError{
		OperationIndex: opIdx,
		Pointer:        e.Pointer,
		Code:           e.Code,
		Message:        msg,
	}, nil
}

// ChangeProposalDiffPreview is the deterministic read-only output of
// PreviewChangeProposal and the preview payload embedded in
// StageChangeProposalResult.
type ChangeProposalDiffPreview struct {
	ProposalID       string                          `json:"proposalId,omitempty"`
	Valid            bool                            `json:"valid"`
	OperationCount   int                             `json:"operationCount"`
	Operations       []ChangeProposalOperationDiff   `json:"operations"`
	ValidationErrors []ChangeProposalValidationError `json:"validationErrors"`
}

// UnmarshalJSON strictly decodes ChangeProposalDiffPreview.
func (p *ChangeProposalDiffPreview) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ProposalID       *string         `json:"proposalId,omitempty"`
		Valid            bool            `json:"valid"`
		OperationCount   int             `json:"operationCount"`
		Operations       json.RawMessage `json:"operations"`
		ValidationErrors json.RawMessage `json:"validationErrors"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	ops, err := decodeStrictObjectSlice[ChangeProposalOperationDiff](wire.Operations)
	if err != nil {
		return contractjson.At("operations", err)
	}
	valErrs, err := decodeStrictObjectSlice[ChangeProposalValidationError](wire.ValidationErrors)
	if err != nil {
		return contractjson.At("validationErrors", err)
	}
	*p = ChangeProposalDiffPreview{
		ProposalID:       proposalID,
		Valid:            wire.Valid,
		OperationCount:   wire.OperationCount,
		Operations:       ops,
		ValidationErrors: valErrs,
	}
	return nil
}

// Validate checks ChangeProposalDiffPreview invariants without mutating p.
func (p ChangeProposalDiffPreview) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a cloned copy with non-nil slices.
func (p ChangeProposalDiffPreview) Canonical() (ChangeProposalDiffPreview, error) {
	if p.ProposalID != "" {
		if err := ValidateChangeProposalID(p.ProposalID); err != nil {
			return ChangeProposalDiffPreview{}, contractjson.At("proposalId", err)
		}
	}
	if p.OperationCount < 1 || p.OperationCount > ChangeProposalMaxOperations {
		return ChangeProposalDiffPreview{}, contractjson.At("operationCount", fmt.Errorf("operationCount must be between 1 and %d", ChangeProposalMaxOperations))
	}
	if len(p.Operations) > p.OperationCount {
		return ChangeProposalDiffPreview{}, contractjson.At("operations", fmt.Errorf("operations length (%d) exceeds operationCount (%d)", len(p.Operations), p.OperationCount))
	}
	ops := make([]ChangeProposalOperationDiff, 0, len(p.Operations))
	for i, opDiff := range p.Operations {
		canon, err := opDiff.Canonical()
		if err != nil {
			return ChangeProposalDiffPreview{}, contractjson.At("operations", contractjson.At(strconv.Itoa(i), err))
		}
		if canon.Index >= p.OperationCount {
			return ChangeProposalDiffPreview{}, contractjson.At("operations", contractjson.At(strconv.Itoa(i), contractjson.At("index", fmt.Errorf("index (%d) must be less than operationCount (%d)", canon.Index, p.OperationCount))))
		}
		ops = append(ops, canon)
	}
	valErrs := make([]ChangeProposalValidationError, 0, len(p.ValidationErrors))
	for i, ve := range p.ValidationErrors {
		canon, err := ve.Canonical()
		if err != nil {
			return ChangeProposalDiffPreview{}, contractjson.At("validationErrors", contractjson.At(strconv.Itoa(i), err))
		}
		valErrs = append(valErrs, canon)
	}
	if p.Valid && len(valErrs) > 0 {
		return ChangeProposalDiffPreview{}, contractjson.At("valid", errors.New("valid cannot be true when validationErrors is nonempty"))
	}
	if !p.Valid && len(valErrs) == 0 {
		return ChangeProposalDiffPreview{}, contractjson.At("validationErrors", errors.New("validationErrors must be nonempty when valid is false"))
	}
	if p.Valid && len(ops) != p.OperationCount {
		return ChangeProposalDiffPreview{}, contractjson.At("operations", fmt.Errorf("operations length (%d) must equal operationCount (%d) when valid is true", len(ops), p.OperationCount))
	}
	return ChangeProposalDiffPreview{
		ProposalID:       p.ProposalID,
		Valid:            p.Valid,
		OperationCount:   p.OperationCount,
		Operations:       ops,
		ValidationErrors: valErrs,
	}, nil
}

// StageChangeProposalRequest stages a new pending ChangeProposal after
// validating every operation via dry-run overlay simulation.
type StageChangeProposalRequest struct {
	ID                  string                    `json:"id"`
	Title               string                    `json:"title"`
	Summary             string                    `json:"summary,omitempty"`
	SourceDocumentRefID string                    `json:"sourceDocumentRefId,omitempty"`
	ProposedBy          string                    `json:"proposedBy"`
	EffectiveAt         string                    `json:"effectiveAt"`
	Operations          []ChangeProposalOperation `json:"operations"`
	ActorEntityID       string                    `json:"actorEntityId,omitempty"`
}

// UnmarshalJSON strictly decodes StageChangeProposalRequest.
func (r *StageChangeProposalRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                  string          `json:"id"`
		Title               string          `json:"title"`
		Summary             *string         `json:"summary,omitempty"`
		SourceDocumentRefID *string         `json:"sourceDocumentRefId,omitempty"`
		ProposedBy          string          `json:"proposedBy"`
		EffectiveAt         string          `json:"effectiveAt"`
		Operations          json.RawMessage `json:"operations"`
		ActorEntityID       *string         `json:"actorEntityId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	summary, err := decodeOptionalNonblankString("summary", wire.Summary)
	if err != nil {
		return err
	}
	sourceDocRefID, err := decodeOptionalNonblankString("sourceDocumentRefId", wire.SourceDocumentRefID)
	if err != nil {
		return err
	}
	ops, err := decodeStrictObjectSlice[ChangeProposalOperation](wire.Operations)
	if err != nil {
		return contractjson.At("operations", err)
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	*r = StageChangeProposalRequest{
		ID:                  wire.ID,
		Title:               wire.Title,
		Summary:             summary,
		SourceDocumentRefID: sourceDocRefID,
		ProposedBy:          wire.ProposedBy,
		EffectiveAt:         wire.EffectiveAt,
		Operations:          ops,
		ActorEntityID:       actorID,
	}
	return nil
}

// Validate checks StageChangeProposalRequest invariants without mutating r.
func (r StageChangeProposalRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with trimmed text fields and
// canonicalized operations.
func (r StageChangeProposalRequest) Canonical() (StageChangeProposalRequest, error) {
	if err := ValidateChangeProposalID(r.ID); err != nil {
		return StageChangeProposalRequest{}, contractjson.At("id", err)
	}
	title, err := validateDecisionTextField("title", r.Title, true, ChangeProposalMaxTitleBytes)
	if err != nil {
		return StageChangeProposalRequest{}, err
	}
	summary, err := validateDecisionTextField("summary", r.Summary, false, ChangeProposalMaxSummaryBytes)
	if err != nil {
		return StageChangeProposalRequest{}, err
	}
	if r.SourceDocumentRefID != "" {
		if err := ValidateDocumentID(r.SourceDocumentRefID); err != nil {
			return StageChangeProposalRequest{}, contractjson.At("sourceDocumentRefId", err)
		}
		if err := ValidateNoSecretMaterial("sourceDocumentRefId", r.SourceDocumentRefID); err != nil {
			return StageChangeProposalRequest{}, err
		}
	}
	proposedBy, err := validateDecisionTextField("proposedBy", r.ProposedBy, true, ChangeProposalMaxProposedByBytes)
	if err != nil {
		return StageChangeProposalRequest{}, err
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return StageChangeProposalRequest{}, contractjson.At("effectiveAt", err)
	}
	ops, err := canonicalizeChangeProposalOperations(r.Operations)
	if err != nil {
		return StageChangeProposalRequest{}, err
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return StageChangeProposalRequest{}, err
	}
	if r.ActorEntityID != "" {
		if err := ValidateNoSecretMaterial("actorEntityId", r.ActorEntityID); err != nil {
			return StageChangeProposalRequest{}, err
		}
	}
	return StageChangeProposalRequest{
		ID:                  r.ID,
		Title:               title,
		Summary:             summary,
		SourceDocumentRefID: r.SourceDocumentRefID,
		ProposedBy:          proposedBy,
		EffectiveAt:         r.EffectiveAt,
		Operations:          ops,
		ActorEntityID:       r.ActorEntityID,
	}, nil
}

// StageChangeProposalResult is returned by StageChangeProposal once dry-run
// validation passes and the pending proposal envelope is persisted.
type StageChangeProposalResult struct {
	Proposal    VersionedEnvelope[ChangeProposal] `json:"proposal"`
	DiffPreview ChangeProposalDiffPreview         `json:"diffPreview"`
}

// UnmarshalJSON strictly decodes StageChangeProposalResult.
func (r *StageChangeProposalResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Proposal    json.RawMessage           `json:"proposal"`
		DiffPreview ChangeProposalDiffPreview `json:"diffPreview"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	proposal, err := decodeStrictChangeProposalEnvelope(wire.Proposal)
	if err != nil {
		return contractjson.At("proposal", err)
	}
	*r = StageChangeProposalResult{
		Proposal:    proposal,
		DiffPreview: wire.DiffPreview,
	}
	return nil
}

// Validate checks StageChangeProposalResult invariants without mutating r.
func (r StageChangeProposalResult) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy.
func (r StageChangeProposalResult) Canonical() (StageChangeProposalResult, error) {
	proposal, err := canonicalizeChangeProposalEnvelope(r.Proposal, ChangeProposalStatusPending)
	if err != nil {
		return StageChangeProposalResult{}, contractjson.At("proposal", err)
	}
	diffPreview, err := r.DiffPreview.Canonical()
	if err != nil {
		return StageChangeProposalResult{}, contractjson.At("diffPreview", err)
	}
	if !diffPreview.Valid {
		return StageChangeProposalResult{}, contractjson.At("diffPreview", contractjson.At("valid", errors.New("staged proposal diffPreview must be valid")))
	}
	if diffPreview.ProposalID != "" && diffPreview.ProposalID != proposal.Payload.ID {
		return StageChangeProposalResult{}, contractjson.At("diffPreview", contractjson.At("proposalId", errors.New("diffPreview proposalId must match proposal payload id")))
	}
	if diffPreview.OperationCount != len(proposal.Payload.Operations) {
		return StageChangeProposalResult{}, contractjson.At("diffPreview", contractjson.At("operationCount", errors.New("diffPreview operationCount must match proposal operations length")))
	}
	return StageChangeProposalResult{
		Proposal:    proposal,
		DiffPreview: diffPreview,
	}, nil
}

// PreviewChangeProposalRequest evaluates dry-run validation and leaf-level
// diffs for either an existing staged ProposalID or an inline Draft (mutually
// exclusive).
type PreviewChangeProposalRequest struct {
	ProposalID string                      `json:"proposalId,omitempty"`
	Draft      *StageChangeProposalRequest `json:"draft,omitempty"`
}

// UnmarshalJSON strictly decodes PreviewChangeProposalRequest.
func (r *PreviewChangeProposalRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ProposalID *string                     `json:"proposalId,omitempty"`
		Draft      *StageChangeProposalRequest `json:"draft,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return err
	}
	*r = PreviewChangeProposalRequest{
		ProposalID: proposalID,
		Draft:      wire.Draft,
	}
	return nil
}

// Validate checks PreviewChangeProposalRequest invariants without mutating r.
func (r PreviewChangeProposalRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r (enforcing mutual exclusion between ProposalID and
// Draft) and returns a cloned copy.
func (r PreviewChangeProposalRequest) Canonical() (PreviewChangeProposalRequest, error) {
	hasID := r.ProposalID != ""
	hasDraft := r.Draft != nil
	if !hasID && !hasDraft {
		return PreviewChangeProposalRequest{}, contractjson.Invalid(errors.New("either proposalId or draft must be supplied"))
	}
	if hasID && hasDraft {
		return PreviewChangeProposalRequest{}, contractjson.At("draft", errors.New("proposalId and draft are mutually exclusive"))
	}
	if hasID {
		if err := ValidateChangeProposalID(r.ProposalID); err != nil {
			return PreviewChangeProposalRequest{}, contractjson.At("proposalId", err)
		}
		return PreviewChangeProposalRequest{ProposalID: r.ProposalID}, nil
	}
	canonDraft, err := r.Draft.Canonical()
	if err != nil {
		return PreviewChangeProposalRequest{}, contractjson.At("draft", err)
	}
	return PreviewChangeProposalRequest{Draft: &canonDraft}, nil
}

// GetChangeProposalRequest fetches the current active ChangeProposal envelope
// by ID, or resolves the bi-temporal revision effective on AsOf (YYYY-MM-DD).
type GetChangeProposalRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetChangeProposalRequest.
func (r *GetChangeProposalRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID   string  `json:"id"`
		AsOf *string `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	*r = GetChangeProposalRequest{
		ID:   wire.ID,
		AsOf: asOf,
	}
	return nil
}

// Validate checks GetChangeProposalRequest without mutating r.
func (r GetChangeProposalRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy.
func (r GetChangeProposalRequest) Canonical() (GetChangeProposalRequest, error) {
	if err := ValidateChangeProposalID(r.ID); err != nil {
		return GetChangeProposalRequest{}, contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return GetChangeProposalRequest{}, contractjson.At("asOf", err)
		}
	}
	return r, nil
}

// ListChangeProposalsRequest lists ChangeProposal envelopes optionally filtered
// by status, sourceDocumentRefId, and bi-temporal asOf civil date.
type ListChangeProposalsRequest struct {
	Status              ChangeProposalStatus `json:"status,omitempty"`
	SourceDocumentRefID string               `json:"sourceDocumentRefId,omitempty"`
	AsOf                string               `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListChangeProposalsRequest.
func (r *ListChangeProposalsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Status              *ChangeProposalStatus `json:"status,omitempty"`
		SourceDocumentRefID *string               `json:"sourceDocumentRefId,omitempty"`
		AsOf                *string               `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var status ChangeProposalStatus
	if wire.Status != nil {
		if strings.TrimSpace(string(*wire.Status)) == "" {
			return contractjson.At("status", errors.New("status must be nonblank when supplied"))
		}
		status = *wire.Status
	}
	sourceDocRefID, err := decodeOptionalNonblankString("sourceDocumentRefId", wire.SourceDocumentRefID)
	if err != nil {
		return err
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	*r = ListChangeProposalsRequest{
		Status:              status,
		SourceDocumentRefID: sourceDocRefID,
		AsOf:                asOf,
	}
	return nil
}

// Validate checks optional filters on ListChangeProposalsRequest without mutating r.
func (r ListChangeProposalsRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy.
func (r ListChangeProposalsRequest) Canonical() (ListChangeProposalsRequest, error) {
	if r.Status != "" && !r.Status.IsValid() {
		return ListChangeProposalsRequest{}, contractjson.At("status", errors.New("status must be pending, committed, or rejected"))
	}
	if r.SourceDocumentRefID != "" {
		if err := ValidateDocumentID(r.SourceDocumentRefID); err != nil {
			return ListChangeProposalsRequest{}, contractjson.At("sourceDocumentRefId", err)
		}
		if err := ValidateNoSecretMaterial("sourceDocumentRefId", r.SourceDocumentRefID); err != nil {
			return ListChangeProposalsRequest{}, err
		}
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return ListChangeProposalsRequest{}, contractjson.At("asOf", err)
		}
	}
	return r, nil
}

// CommitChangeProposalRequest atomically applies a pending ChangeProposal after
// explicit human approval (approvedBy) or host-scoped standing authorization
// (standingAuth, mutually exclusive with approvedBy).
type CommitChangeProposalRequest struct {
	ID                     string               `json:"id"`
	ExpectedRevision       Revision             `json:"expectedRevision"`
	ApprovedBy             []string             `json:"approvedBy,omitempty"`
	StandingAuth           *StandingAuthContext `json:"standingAuth,omitempty"`
	ExpectedSnapshotDigest string               `json:"expectedSnapshotDigest,omitempty"`
	ActorEntityID          string               `json:"actorEntityId,omitempty"`
	EffectiveAt            string               `json:"effectiveAt,omitempty"`
}

// UnmarshalJSON strictly decodes CommitChangeProposalRequest.
func (r *CommitChangeProposalRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                     string          `json:"id"`
		ExpectedRevision       Revision        `json:"expectedRevision"`
		ApprovedBy             json.RawMessage `json:"approvedBy,omitempty"`
		StandingAuth           json.RawMessage `json:"standingAuth,omitempty"`
		ExpectedSnapshotDigest *string         `json:"expectedSnapshotDigest,omitempty"`
		ActorEntityID          *string         `json:"actorEntityId,omitempty"`
		EffectiveAt            *string         `json:"effectiveAt,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var approvedBy []string
	if len(wire.ApprovedBy) > 0 {
		var err error
		approvedBy, err = decodeStrictStringSlice(wire.ApprovedBy)
		if err != nil {
			return contractjson.At("approvedBy", err)
		}
		if len(approvedBy) == 0 {
			return contractjson.At("approvedBy", errors.New("approvedBy must contain between 1 and 10 entries"))
		}
	}
	standingAuth, err := decodeOptionalStandingAuthContext("standingAuth", wire.StandingAuth)
	if err != nil {
		return err
	}
	expectedDigest, err := decodeOptionalNonblankString("expectedSnapshotDigest", wire.ExpectedSnapshotDigest)
	if err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	*r = CommitChangeProposalRequest{
		ID:                     wire.ID,
		ExpectedRevision:       wire.ExpectedRevision,
		ApprovedBy:             approvedBy,
		StandingAuth:           standingAuth,
		ExpectedSnapshotDigest: expectedDigest,
		ActorEntityID:          actorID,
		EffectiveAt:            effectiveAt,
	}
	return nil
}

// Validate checks CommitChangeProposalRequest invariants without mutating r.
func (r CommitChangeProposalRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy with ApprovedBy sorted ascending.
func (r CommitChangeProposalRequest) Canonical() (CommitChangeProposalRequest, error) {
	if err := ValidateChangeProposalID(r.ID); err != nil {
		return CommitChangeProposalRequest{}, contractjson.At("id", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return CommitChangeProposalRequest{}, contractjson.At("expectedRevision", err)
	}
	if r.ExpectedSnapshotDigest != "" {
		if err := ValidateDocumentSHA256(r.ExpectedSnapshotDigest); err != nil {
			return CommitChangeProposalRequest{}, contractjson.At("expectedSnapshotDigest", fmt.Errorf("expectedSnapshotDigest must be exactly %d lowercase hexadecimal characters [0-9a-f]", DocumentSHA256HexLen))
		}
	}
	hasApprovedBy := len(r.ApprovedBy) > 0
	hasStandingAuth := r.StandingAuth != nil
	if hasApprovedBy && hasStandingAuth {
		return CommitChangeProposalRequest{}, contractjson.At("standingAuth", errors.New("approvedBy and standingAuth are mutually exclusive"))
	}
	var (
		approvedBy   []string
		standingAuth *StandingAuthContext
		err          error
	)
	if hasStandingAuth {
		canonSA, saErr := r.StandingAuth.Canonical()
		if saErr != nil {
			return CommitChangeProposalRequest{}, contractjson.At("standingAuth", saErr)
		}
		if r.ExpectedSnapshotDigest != "" && canonSA.ExpectedSnapshotDigest != "" && r.ExpectedSnapshotDigest != canonSA.ExpectedSnapshotDigest {
			return CommitChangeProposalRequest{}, contractjson.At("expectedSnapshotDigest", errors.New("expectedSnapshotDigest conflicts with standingAuth.expectedSnapshotDigest"))
		}
		if canonSA.ExpectedSnapshotDigest == "" && r.ExpectedSnapshotDigest == "" {
			return CommitChangeProposalRequest{}, contractjson.At("standingAuth", contractjson.At("expectedSnapshotDigest", errors.New("expectedSnapshotDigest is required when committing with standingAuth")))
		}
		standingAuth = &canonSA
	} else {
		approvedBy, err = canonicalizeProposalApprovedBy(r.ApprovedBy)
		if err != nil {
			return CommitChangeProposalRequest{}, err
		}
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return CommitChangeProposalRequest{}, err
	}
	if r.ActorEntityID != "" {
		if err := ValidateNoSecretMaterial("actorEntityId", r.ActorEntityID); err != nil {
			return CommitChangeProposalRequest{}, err
		}
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return CommitChangeProposalRequest{}, contractjson.At("effectiveAt", err)
		}
	}
	return CommitChangeProposalRequest{
		ID:                     r.ID,
		ExpectedRevision:       r.ExpectedRevision,
		ApprovedBy:             approvedBy,
		StandingAuth:           cloneStandingAuthContext(standingAuth),
		ExpectedSnapshotDigest: r.ExpectedSnapshotDigest,
		ActorEntityID:          r.ActorEntityID,
		EffectiveAt:            r.EffectiveAt,
	}, nil
}

// CommitChangeProposalResult is returned by CommitChangeProposal once every
// operation and the committed proposal envelope persist atomically.
type CommitChangeProposalResult struct {
	Proposal           VersionedEnvelope[ChangeProposal] `json:"proposal"`
	CommittedRevisions []CommittedProposalRevision       `json:"committedRevisions"`
}

// UnmarshalJSON strictly decodes CommitChangeProposalResult.
func (r *CommitChangeProposalResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Proposal           json.RawMessage `json:"proposal"`
		CommittedRevisions json.RawMessage `json:"committedRevisions"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	proposal, err := decodeStrictChangeProposalEnvelope(wire.Proposal)
	if err != nil {
		return contractjson.At("proposal", err)
	}
	revs, err := decodeStrictObjectSlice[CommittedProposalRevision](wire.CommittedRevisions)
	if err != nil {
		return contractjson.At("committedRevisions", err)
	}
	*r = CommitChangeProposalResult{
		Proposal:           proposal,
		CommittedRevisions: revs,
	}
	return nil
}

// Validate checks CommitChangeProposalResult invariants without mutating r.
func (r CommitChangeProposalResult) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a cloned copy.
func (r CommitChangeProposalResult) Canonical() (CommitChangeProposalResult, error) {
	proposal, err := canonicalizeChangeProposalEnvelope(r.Proposal, ChangeProposalStatusCommitted)
	if err != nil {
		return CommitChangeProposalResult{}, contractjson.At("proposal", err)
	}
	revs, err := canonicalizeCommittedProposalRevisions(r.CommittedRevisions, proposal.Payload.Operations)
	if err != nil {
		return CommitChangeProposalResult{}, err
	}
	for i := range revs {
		if revs[i].Revision != proposal.Payload.CommittedRevisions[i].Revision ||
			revs[i].Status != proposal.Payload.CommittedRevisions[i].Status ||
			revs[i].EffectiveAt != proposal.Payload.CommittedRevisions[i].EffectiveAt ||
			revs[i].RecordedAt != proposal.Payload.CommittedRevisions[i].RecordedAt {
			return CommitChangeProposalResult{}, contractjson.At("committedRevisions", contractjson.At(strconv.Itoa(i), errors.New("committedRevisions entry must match proposal payload committedRevisions")))
		}
	}
	return CommitChangeProposalResult{
		Proposal:           proposal,
		CommittedRevisions: revs,
	}, nil
}

// RejectChangeProposalRequest transitions a pending ChangeProposal to rejected
// without mutating any canonical household tables.
type RejectChangeProposalRequest struct {
	ID               string   `json:"id"`
	ExpectedRevision Revision `json:"expectedRevision"`
	RejectedBy       string   `json:"rejectedBy"`
	RejectionReason  string   `json:"rejectionReason,omitempty"`
	EffectiveAt      string   `json:"effectiveAt,omitempty"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
}

// UnmarshalJSON strictly decodes RejectChangeProposalRequest.
func (r *RejectChangeProposalRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string   `json:"id"`
		ExpectedRevision Revision `json:"expectedRevision"`
		RejectedBy       string   `json:"rejectedBy"`
		RejectionReason  *string  `json:"rejectionReason,omitempty"`
		EffectiveAt      *string  `json:"effectiveAt,omitempty"`
		ActorEntityID    *string  `json:"actorEntityId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	rejectionReason, err := decodeOptionalNonblankString("rejectionReason", wire.RejectionReason)
	if err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return err
	}
	*r = RejectChangeProposalRequest{
		ID:               wire.ID,
		ExpectedRevision: wire.ExpectedRevision,
		RejectedBy:       wire.RejectedBy,
		RejectionReason:  rejectionReason,
		EffectiveAt:      effectiveAt,
		ActorEntityID:    actorID,
	}
	return nil
}

// Validate checks RejectChangeProposalRequest invariants without mutating r.
func (r RejectChangeProposalRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with trimmed text fields.
func (r RejectChangeProposalRequest) Canonical() (RejectChangeProposalRequest, error) {
	if err := ValidateChangeProposalID(r.ID); err != nil {
		return RejectChangeProposalRequest{}, contractjson.At("id", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return RejectChangeProposalRequest{}, contractjson.At("expectedRevision", err)
	}
	rejectedBy, err := validateDecisionTextField("rejectedBy", r.RejectedBy, true, ChangeProposalMaxRejectedByBytes)
	if err != nil {
		return RejectChangeProposalRequest{}, err
	}
	rejectionReason, err := validateDecisionTextField("rejectionReason", r.RejectionReason, false, ChangeProposalMaxRejectionReasonBytes)
	if err != nil {
		return RejectChangeProposalRequest{}, err
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return RejectChangeProposalRequest{}, contractjson.At("effectiveAt", err)
		}
	}
	if err := validateOptionalProvenanceID("actorEntityId", r.ActorEntityID); err != nil {
		return RejectChangeProposalRequest{}, err
	}
	if r.ActorEntityID != "" {
		if err := ValidateNoSecretMaterial("actorEntityId", r.ActorEntityID); err != nil {
			return RejectChangeProposalRequest{}, err
		}
	}
	return RejectChangeProposalRequest{
		ID:               r.ID,
		ExpectedRevision: r.ExpectedRevision,
		RejectedBy:       rejectedBy,
		RejectionReason:  rejectionReason,
		EffectiveAt:      r.EffectiveAt,
		ActorEntityID:    r.ActorEntityID,
	}, nil
}

func decodeStrictChangeProposalEnvelope(raw json.RawMessage) (VersionedEnvelope[ChangeProposal], error) {
	var wire struct {
		SchemaVersion int            `json:"schemaVersion"`
		Revision      Revision       `json:"revision"`
		Status        EnvelopeStatus `json:"status"`
		EffectiveAt   string         `json:"effectiveAt"`
		RecordedAt    string         `json:"recordedAt"`
		ActorEntityID *string        `json:"actorEntityId,omitempty"`
		SourceDocID   *string        `json:"sourceDocId,omitempty"`
		ProposalID    *string        `json:"proposalId,omitempty"`
		Payload       ChangeProposal `json:"payload"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return VersionedEnvelope[ChangeProposal]{}, err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return VersionedEnvelope[ChangeProposal]{}, err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return VersionedEnvelope[ChangeProposal]{}, err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return VersionedEnvelope[ChangeProposal]{}, err
	}
	return VersionedEnvelope[ChangeProposal]{
		SchemaVersion: wire.SchemaVersion,
		Revision:      wire.Revision,
		Status:        wire.Status,
		EffectiveAt:   wire.EffectiveAt,
		RecordedAt:    wire.RecordedAt,
		ActorEntityID: actorID,
		SourceDocID:   sourceDocID,
		ProposalID:    proposalID,
		Payload:       wire.Payload,
	}, nil
}

func canonicalizeChangeProposalEnvelope(env VersionedEnvelope[ChangeProposal], expectedStatus ChangeProposalStatus) (VersionedEnvelope[ChangeProposal], error) {
	if env.SchemaVersion > ChangeProposalSchemaVersion {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("schemaVersion", fmt.Errorf("%w: got %d, max supported %d", ErrUnsupportedSchemaVersion, env.SchemaVersion, ChangeProposalSchemaVersion))
	}
	if env.SchemaVersion != ChangeProposalSchemaVersion {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("schemaVersion", fmt.Errorf("schemaVersion must be %d", ChangeProposalSchemaVersion))
	}
	if _, err := storage.ParseCanonicalRevision(env.Revision.String()); err != nil {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("revision", err)
	}
	if env.Status != EnvelopeStatusActive {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("status", fmt.Errorf("status must be %q", EnvelopeStatusActive))
	}
	if err := validateDocumentCivilDate(env.EffectiveAt); err != nil {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("effectiveAt", err)
	}
	if _, err := ValidateDocumentUTCInstant(env.RecordedAt); err != nil {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("recordedAt", err)
	}
	if err := validateOptionalProvenanceID("actorEntityId", env.ActorEntityID); err != nil {
		return VersionedEnvelope[ChangeProposal]{}, err
	}
	if err := validateOptionalProvenanceID("sourceDocId", env.SourceDocID); err != nil {
		return VersionedEnvelope[ChangeProposal]{}, err
	}
	if err := validateOptionalProvenanceID("proposalId", env.ProposalID); err != nil {
		return VersionedEnvelope[ChangeProposal]{}, err
	}
	payload, err := env.Payload.Canonical()
	if err != nil {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("payload", err)
	}
	if expectedStatus != "" && payload.Status != expectedStatus {
		return VersionedEnvelope[ChangeProposal]{}, contractjson.At("payload", contractjson.At("status", fmt.Errorf("status must be %q", expectedStatus)))
	}
	out := env
	out.Payload = payload
	return out, nil
}
