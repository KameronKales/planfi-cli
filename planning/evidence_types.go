package planning

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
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
	// EvidenceRefSchemaVersion is the current VersionedEnvelope schemaVersion
	// for C11 EvidenceRef payloads.
	EvidenceRefSchemaVersion = 1

	// ExtractionIntakeSchemaVersion is the current VersionedEnvelope schemaVersion
	// for C11 ExtractionIntake payloads.
	ExtractionIntakeSchemaVersion = 1

	// C0 dual-table collection names aligned with internal/storage/022.sql and
	// internal/storage/c11_verify.go.
	EvidenceRefCollection              = "v1/evidenceref"
	EvidenceRefRevisionCollection      = "v1/evidencerefrev"
	ExtractionIntakeCollection         = "v1/extractionintake"
	ExtractionIntakeRevisionCollection = "v1/extractionintakerev"

	evidenceRefCollection              = EvidenceRefCollection
	evidenceRefRevisionCollection      = EvidenceRefRevisionCollection
	extractionIntakeCollection         = ExtractionIntakeCollection
	extractionIntakeRevisionCollection = ExtractionIntakeRevisionCollection

	// Tax year bounds for tax:<year>[/<entityId>] EvidenceTargetRefs.
	EvidenceMinTaxYear = 1900
	EvidenceMaxTaxYear = 2200

	// Authority rank bounds (1 = highest authority, 1000 = lowest authority).
	EvidenceMinAuthorityRank = DataSourceMinAuthorityRank
	EvidenceMaxAuthorityRank = DataSourceMaxAuthorityRank

	// Advisory model confidence bounds in basis points (0..10000 = 0.00%..100.00%).
	// ModelConfidenceBps is strictly advisory and NEVER affects verification,
	// conflict resolution precedence, tie-breaking, or human approval gates.
	EvidenceMinModelConfidenceBps = 0
	EvidenceMaxModelConfidenceBps = 10000

	// Field byte and slice limits for C11 types.
	EvidenceMaxIDBytes               = 64
	EvidenceMinFieldPathBytes        = 2
	EvidenceMaxFieldPathBytes        = 256
	EvidenceMaxStringValueBytes      = 500
	EvidenceMaxLocatorSectionBytes   = 160
	EvidenceMaxLocatorLineOrBoxBytes = 80
	EvidenceMaxLocatorAnchorBytes    = 160
	EvidenceMaxExtractionAgentBytes  = 80
	EvidenceMaxNoteBytes             = 500
	EvidenceMaxSourceRecordIDBytes   = 384
	EvidenceMaxRelatedRevisions      = 64
	ExtractionIntakeMinFacts         = 1
	ExtractionIntakeMaxFacts         = 500
	ExtractionIntakeMaxUnextracted   = 256
	ExtractionIntakeMaxWarnings      = 128
	ExtractionIntakeMaxWarningBytes  = 500
	EvidenceConflictMaxTargets       = 100
	EvidenceConflictMaxFieldPaths    = 100
	EvidenceDiscoverMaxTargets       = 100

	evidenceRefDigestDomain      = "planfi-c11-evidence-ref-digest-v1"
	extractionIntakeDigestDomain = "planfi-c11-extraction-intake-content-digest-v1"
)

var (
	evidenceIDRe    = regexp.MustCompile(`^[a-z0-9][a-z0-9._:-]{0,63}$`)
	characterSpanRe = regexp.MustCompile(`^[0-9]+:[0-9]+$`)
)

// ValidateEvidenceID validates a canonical C11 EvidenceRef identifier
// (1..64 ASCII bytes matching ^[a-z0-9][a-z0-9._:-]{0,63}$) and rejects
// embedded credential or secret material.
func ValidateEvidenceID(id string) error {
	if !evidenceIDRe.MatchString(id) {
		return contractjson.Invalid(errors.New("id must match ^[a-z0-9][a-z0-9._:-]{0,63}$"))
	}
	if err := ValidateNoCredentialMaterial("", id); err != nil {
		return err
	}
	return nil
}

// ValidateExtractionIntakeID validates a canonical C11 ExtractionIntake
// identifier (1..64 ASCII bytes matching ^[a-z0-9][a-z0-9._:-]{0,63}$) and
// rejects embedded credential or secret material.
func ValidateExtractionIntakeID(id string) error {
	return ValidateEvidenceID(id)
}

// EvidenceTargetKind identifies the canonical lowercase prefix of an
// EvidenceTargetRef across all 15 supported household domains (8 A1
// SourceTargetKinds plus 7 C1-C5 planning/governance/tax/scenario kinds).
type EvidenceTargetKind string

const (
	EvidenceTargetBank       EvidenceTargetKind = "bank"
	EvidenceTargetCard       EvidenceTargetKind = "card"
	EvidenceTargetAccount    EvidenceTargetKind = "account"
	EvidenceTargetLoan       EvidenceTargetKind = "loan"
	EvidenceTargetProperty   EvidenceTargetKind = "property"
	EvidenceTargetOther      EvidenceTargetKind = "other"
	EvidenceTargetGrant      EvidenceTargetKind = "grant"
	EvidenceTargetEntity     EvidenceTargetKind = "entity"
	EvidenceTargetPolicy     EvidenceTargetKind = "policy"
	EvidenceTargetInstrument EvidenceTargetKind = "instrument"
	EvidenceTargetOwnership  EvidenceTargetKind = "ownership"
	EvidenceTargetMandate    EvidenceTargetKind = "mandate"
	EvidenceTargetDoc        EvidenceTargetKind = "doc"
	EvidenceTargetTax        EvidenceTargetKind = "tax"
	EvidenceTargetScenario   EvidenceTargetKind = "scenario"
)

// IsValid reports whether k is one of the 15 canonical EvidenceTargetKind values.
func (k EvidenceTargetKind) IsValid() bool {
	switch k {
	case EvidenceTargetBank,
		EvidenceTargetCard,
		EvidenceTargetAccount,
		EvidenceTargetLoan,
		EvidenceTargetProperty,
		EvidenceTargetOther,
		EvidenceTargetGrant,
		EvidenceTargetEntity,
		EvidenceTargetPolicy,
		EvidenceTargetInstrument,
		EvidenceTargetOwnership,
		EvidenceTargetMandate,
		EvidenceTargetDoc,
		EvidenceTargetTax,
		EvidenceTargetScenario:
		return true
	default:
		return false
	}
}

// String returns the canonical lowercase wire value for k.
func (k EvidenceTargetKind) String() string { return string(k) }

// ToAssetRefKind returns the byte-identical C1 AssetRefKind for the 7 shared
// kinds (account, property, policy, grant, other, entity, doc).
func (k EvidenceTargetKind) ToAssetRefKind() (AssetRefKind, bool) {
	switch k {
	case EvidenceTargetAccount:
		return AssetRefAccount, true
	case EvidenceTargetProperty:
		return AssetRefProperty, true
	case EvidenceTargetPolicy:
		return AssetRefPolicy, true
	case EvidenceTargetGrant:
		return AssetRefGrant, true
	case EvidenceTargetOther:
		return AssetRefOther, true
	case EvidenceTargetEntity:
		return AssetRefEntity, true
	case EvidenceTargetDoc:
		return AssetRefDoc, true
	default:
		return "", false
	}
}

// ToSourceTargetKind returns the byte-identical A1 SourceTargetKind for the 8
// shared kinds (bank, card, account, loan, property, other, grant, entity).
func (k EvidenceTargetKind) ToSourceTargetKind() (SourceTargetKind, bool) {
	switch k {
	case EvidenceTargetBank:
		return SourceTargetBank, true
	case EvidenceTargetCard:
		return SourceTargetCard, true
	case EvidenceTargetAccount:
		return SourceTargetAccount, true
	case EvidenceTargetLoan:
		return SourceTargetLoan, true
	case EvidenceTargetProperty:
		return SourceTargetProperty, true
	case EvidenceTargetOther:
		return SourceTargetOther, true
	case EvidenceTargetGrant:
		return SourceTargetGrant, true
	case EvidenceTargetEntity:
		return SourceTargetEntity, true
	default:
		return "", false
	}
}

// RequiresHumanApproval reports whether conflicts on this target kind always
// require explicit human approval (legal, governance, insurance, or tax domains).
func (k EvidenceTargetKind) RequiresHumanApproval() bool {
	switch k {
	case EvidenceTargetInstrument,
		EvidenceTargetOwnership,
		EvidenceTargetPolicy,
		EvidenceTargetMandate,
		EvidenceTargetTax:
		return true
	default:
		return false
	}
}

// EvidenceTargetRef is a canonical lossless typed household reference encoded
// as "<kind>:<encoded-id>". Percent-encoding is byte-identical to AssetRef and
// SourceTargetRef: ASCII [A-Za-z0-9._~-] are emitted literally and every other
// UTF-8 byte is encoded as uppercase %HH.
type EvidenceTargetRef string

// ParseTaxEvidenceTargetID validates the decoded identifier of a tax
// EvidenceTargetRef ("<year>" or "<year>/<entityId>") with year in 1900..2200.
func ParseTaxEvidenceTargetID(id string) (int, string, error) {
	if id == "" {
		return 0, "", contractjson.Invalid(errors.New("tax evidence target ID must be <year> or <year>/<entityId>"))
	}
	yearStr, entityID, hasSlash := strings.Cut(id, "/")
	if len(yearStr) != 4 {
		return 0, "", contractjson.Invalid(fmt.Errorf("tax target year %q must be a 4-digit integer between %d and %d", yearStr, EvidenceMinTaxYear, EvidenceMaxTaxYear))
	}
	for i := 0; i < 4; i++ {
		if yearStr[i] < '0' || yearStr[i] > '9' {
			return 0, "", contractjson.Invalid(fmt.Errorf("tax target year %q must be a 4-digit integer between %d and %d", yearStr, EvidenceMinTaxYear, EvidenceMaxTaxYear))
		}
	}
	year, err := strconv.Atoi(yearStr)
	if err != nil || year < EvidenceMinTaxYear || year > EvidenceMaxTaxYear {
		return 0, "", contractjson.Invalid(fmt.Errorf("tax target year %q must be between %d and %d", yearStr, EvidenceMinTaxYear, EvidenceMaxTaxYear))
	}
	if hasSlash {
		if entityID == "" || strings.Contains(entityID, "/") || !inventoryLabel(entityID) {
			return 0, "", contractjson.Invalid(errors.New("tax target entityId must be a nonempty label without '/' or control characters"))
		}
		if err := ValidateNoCredentialMaterial("", entityID); err != nil {
			return 0, "", err
		}
	}
	return year, entityID, nil
}

func validateEvidenceTargetRefID(kind EvidenceTargetKind, id string) error {
	if id == "" {
		return errors.New("evidence target reference ID must be nonempty")
	}
	if !utf8.ValidString(id) {
		return errors.New("evidence target reference ID must be valid UTF-8")
	}
	if strings.TrimSpace(id) != id {
		return errors.New("evidence target reference ID must not have surrounding whitespace")
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errors.New("evidence target reference ID must not contain control characters")
	}
	if kind == EvidenceTargetTax {
		if _, _, err := ParseTaxEvidenceTargetID(id); err != nil {
			return err
		}
	}
	return nil
}

// FormatEvidenceTargetRef constructs a canonical EvidenceTargetRef from a kind
// prefix and raw ID using percent-encoding byte-identical to AssetRef and
// SourceTargetRef.
func FormatEvidenceTargetRef(kind EvidenceTargetKind, id string) (EvidenceTargetRef, error) {
	if !kind.IsValid() {
		return "", contractjson.Invalid(fmt.Errorf("evidence target kind %q is not one of the 15 supported kinds", kind))
	}
	if err := validateEvidenceTargetRefID(kind, id); err != nil {
		return "", contractjson.Invalid(err)
	}
	return EvidenceTargetRef(string(kind) + ":" + encodePercentUnreserved(id)), nil
}

// ParseEvidenceTargetRef validates and returns a canonical EvidenceTargetRef.
// It decodes percent-escapes exactly once and rejects malformed UTF-8, control
// characters, surrounding ID whitespace, empty IDs, unknown or non-lowercase
// prefixes, extra raw colons, escaped unreserved bytes, lowercase hex escapes,
// and malformed tax:<year>[/<entityId>] references.
func ParseEvidenceTargetRef(raw string) (EvidenceTargetRef, error) {
	ref, _, _, err := parseEvidenceTargetRefParts(raw)
	if err != nil {
		return "", err
	}
	return ref, nil
}

func parseEvidenceTargetRefParts(raw string) (EvidenceTargetRef, EvidenceTargetKind, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", "", contractjson.Invalid(errors.New("evidence target reference must be valid UTF-8"))
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", "", contractjson.Invalid(errors.New("evidence target reference must have format <kind>:<encoded-id>"))
	}
	kind := EvidenceTargetKind(prefix)
	if !kind.IsValid() {
		return "", "", "", contractjson.Invalid(fmt.Errorf("evidence target reference prefix %q is not one of the 15 supported kinds", prefix))
	}
	if encoded == "" {
		return "", "", "", contractjson.Invalid(errors.New("evidence target reference ID must be nonempty"))
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case c == ':':
			return "", "", "", contractjson.Invalid(errors.New("evidence target reference must not contain extra raw colons; encode ':' as %3A"))
		case isAssetRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return "", "", "", contractjson.Invalid(errors.New("evidence target reference has truncated percent-encoding"))
			}
			hi, okHi := fromUpperHex(encoded[i+1])
			lo, okLo := fromUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return "", "", "", contractjson.Invalid(errors.New("evidence target reference percent-encoding must use uppercase hexadecimal %HH"))
			}
			val := (hi << 4) | lo
			if isAssetRefUnreserved(val) {
				return "", "", "", contractjson.Invalid(fmt.Errorf("evidence target reference must not percent-encode unreserved byte %%%c%c", encoded[i+1], encoded[i+2]))
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return "", "", "", contractjson.Invalid(fmt.Errorf("evidence target reference contains unencoded non-unreserved byte 0x%02X", c))
		}
	}
	if !utf8.Valid(decoded) {
		return "", "", "", contractjson.Invalid(errors.New("evidence target reference decoded ID must be valid UTF-8"))
	}
	id := string(decoded)
	if err := validateEvidenceTargetRefID(kind, id); err != nil {
		return "", "", "", contractjson.Invalid(err)
	}
	return EvidenceTargetRef(raw), kind, id, nil
}

// Split validates r and returns its canonical kind prefix and single-decoded ID.
func (r EvidenceTargetRef) Split() (EvidenceTargetKind, string, error) {
	_, kind, id, err := parseEvidenceTargetRefParts(string(r))
	return kind, id, err
}

// Kind returns the validated EvidenceTargetKind prefix, or "" if r is invalid.
func (r EvidenceTargetRef) Kind() EvidenceTargetKind {
	_, kind, _, err := parseEvidenceTargetRefParts(string(r))
	if err != nil {
		return ""
	}
	return kind
}

// ID validates r and returns its single-decoded raw identifier.
func (r EvidenceTargetRef) ID() (string, error) {
	_, _, id, err := parseEvidenceTargetRefParts(string(r))
	return id, err
}

// IsValid reports whether r is a valid canonical EvidenceTargetRef.
func (r EvidenceTargetRef) IsValid() bool {
	_, _, _, err := parseEvidenceTargetRefParts(string(r))
	return err == nil
}

// IsEmpty reports whether r is the empty string.
func (r EvidenceTargetRef) IsEmpty() bool { return r == "" }

// String returns the raw canonical reference string.
func (r EvidenceTargetRef) String() string { return string(r) }

// Equal reports whether r and other are both valid canonical EvidenceTargetRefs
// referring to the exact same canonical reference.
func (r EvidenceTargetRef) Equal(other EvidenceTargetRef) bool {
	a, err := ParseEvidenceTargetRef(string(r))
	if err != nil {
		return false
	}
	b, err := ParseEvidenceTargetRef(string(other))
	if err != nil {
		return false
	}
	return a == b
}

// AssetRef converts r into a byte-identical C1 AssetRef when r is valid and
// uses one of the 7 shared C1 AssetRef kinds.
func (r EvidenceTargetRef) AssetRef() (AssetRef, bool) {
	canon, kind, _, err := parseEvidenceTargetRefParts(string(r))
	if err != nil {
		return "", false
	}
	if _, ok := kind.ToAssetRefKind(); !ok {
		return "", false
	}
	return AssetRef(canon), true
}

// SourceTargetRef converts r into a byte-identical A1 SourceTargetRef when r
// is valid and uses one of the 8 shared A1 SourceTargetKind values.
func (r EvidenceTargetRef) SourceTargetRef() (SourceTargetRef, bool) {
	return SourceTargetFromEvidenceTarget(r)
}

// EvidenceTargetFromAssetRef converts a valid canonical C1 AssetRef into a
// byte-identical EvidenceTargetRef without mutating AssetRef.
func EvidenceTargetFromAssetRef(ref AssetRef) (EvidenceTargetRef, error) {
	canon, err := ParseAssetRef(string(ref))
	if err != nil {
		return "", err
	}
	return EvidenceTargetRef(canon), nil
}

// EvidenceTargetFromSourceTargetRef converts a valid canonical A1
// SourceTargetRef into a byte-identical EvidenceTargetRef.
func EvidenceTargetFromSourceTargetRef(ref SourceTargetRef) (EvidenceTargetRef, error) {
	canon, err := ParseSourceTargetRef(string(ref))
	if err != nil {
		return "", err
	}
	return EvidenceTargetRef(canon), nil
}

// SourceTargetFromEvidenceTarget converts a valid EvidenceTargetRef into a
// byte-identical A1 SourceTargetRef when its kind is one of the 8 A1 kinds
// (bank, card, account, loan, property, other, grant, entity).
func SourceTargetFromEvidenceTarget(ref EvidenceTargetRef) (SourceTargetRef, bool) {
	canon, kind, _, err := parseEvidenceTargetRefParts(string(ref))
	if err != nil {
		return "", false
	}
	if _, ok := kind.ToSourceTargetKind(); !ok {
		return "", false
	}
	return SourceTargetRef(canon), true
}

// CompareEvidenceTargetRef orders two EvidenceTargetRefs by canonical
// lexicographical byte order.
func CompareEvidenceTargetRef(a, b EvidenceTargetRef) int {
	return strings.Compare(string(a), string(b))
}

// SortEvidenceTargetRefs sorts refs in ascending canonical byte order.
func SortEvidenceTargetRefs(refs []EvidenceTargetRef) {
	slices.SortFunc(refs, CompareEvidenceTargetRef)
}

// MarshalJSON validates r as a canonical EvidenceTargetRef and encodes it as a JSON string.
func (r EvidenceTargetRef) MarshalJSON() ([]byte, error) {
	canonical, err := ParseEvidenceTargetRef(string(r))
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(canonical))
}

// UnmarshalJSON decodes a JSON string and validates that it is a canonical EvidenceTargetRef.
func (r *EvidenceTargetRef) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("evidence target reference must be a canonical JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(fmt.Errorf("invalid evidence target reference string: %w", err))
	}
	canonical, err := ParseEvidenceTargetRef(raw)
	if err != nil {
		return err
	}
	*r = canonical
	return nil
}

// ValidateEvidenceFieldPath validates a strict C11 RFC 6901 JSON Pointer field
// path rooted at '/' (2..256 UTF-8 bytes, valid ~0/~1 escapes, no empty
// segments, no control characters, no surrounding whitespace, and no embedded
// credential or secret material).
func ValidateEvidenceFieldPath(path string) error {
	if !utf8.ValidString(path) {
		return contractjson.Invalid(errors.New("fieldPath must be valid UTF-8"))
	}
	if strings.TrimSpace(path) != path {
		return contractjson.Invalid(errors.New("fieldPath must not have surrounding whitespace"))
	}
	if len(path) < EvidenceMinFieldPathBytes || len(path) > EvidenceMaxFieldPathBytes {
		return contractjson.Invalid(fmt.Errorf("fieldPath must be between %d and %d UTF-8 bytes", EvidenceMinFieldPathBytes, EvidenceMaxFieldPathBytes))
	}
	if strings.IndexFunc(path, unicode.IsControl) >= 0 {
		return contractjson.Invalid(errors.New("fieldPath must not contain control characters"))
	}
	if path[0] != '/' {
		return contractjson.Invalid(errors.New("fieldPath must be an RFC 6901 JSON Pointer starting with '/'"))
	}
	segments := strings.Split(path[1:], "/")
	for _, seg := range segments {
		if seg == "" {
			return contractjson.Invalid(errors.New("fieldPath must not contain empty segments"))
		}
		for i := 0; i < len(seg); i++ {
			if seg[i] == '~' {
				if i+1 >= len(seg) || (seg[i+1] != '0' && seg[i+1] != '1') {
					return contractjson.Invalid(errors.New("fieldPath contains invalid RFC 6901 escape sequence"))
				}
				i++
			}
		}
	}
	if err := ValidateNoCredentialMaterial("", path); err != nil {
		return err
	}
	return nil
}

// EvidenceQualityState is the closed enum of 5 persisted observation quality
// states stored on EvidenceRef/v1 records.
type EvidenceQualityState string

const (
	EvidenceQualityAuthoritativeObserved EvidenceQualityState = "authoritative_observed"
	EvidenceQualityManualAttested        EvidenceQualityState = "manual_attested"
	EvidenceQualityInferred              EvidenceQualityState = "inferred"
	EvidenceQualityEstimated             EvidenceQualityState = "estimated"
	EvidenceQualityUnverifiedExtraction  EvidenceQualityState = "unverified_extraction"
)

// IsValid reports whether s is one of the 5 persisted EvidenceQualityState values.
func (s EvidenceQualityState) IsValid() bool {
	switch s {
	case EvidenceQualityAuthoritativeObserved,
		EvidenceQualityManualAttested,
		EvidenceQualityInferred,
		EvidenceQualityEstimated,
		EvidenceQualityUnverifiedExtraction:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s EvidenceQualityState) String() string { return string(s) }

// EffectiveEvidenceState is the closed enum of all 7 evaluated AC-2 evidence
// states returned by AssessEvidenceConflicts and DiscoverMissingEvidence.
type EffectiveEvidenceState string

const (
	EffectiveEvidenceAuthoritativeObserved EffectiveEvidenceState = "authoritative_observed"
	EffectiveEvidenceManualAttested        EffectiveEvidenceState = "manual_attested"
	EffectiveEvidenceInferred              EffectiveEvidenceState = "inferred"
	EffectiveEvidenceEstimated             EffectiveEvidenceState = "estimated"
	EffectiveEvidenceUnverifiedExtraction  EffectiveEvidenceState = "unverified_extraction"
	EffectiveEvidenceConflicting           EffectiveEvidenceState = "conflicting"
	EffectiveEvidenceMissing               EffectiveEvidenceState = "missing"
)

// IsValid reports whether s is one of the 7 canonical EffectiveEvidenceState values.
func (s EffectiveEvidenceState) IsValid() bool {
	switch s {
	case EffectiveEvidenceAuthoritativeObserved,
		EffectiveEvidenceManualAttested,
		EffectiveEvidenceInferred,
		EffectiveEvidenceEstimated,
		EffectiveEvidenceUnverifiedExtraction,
		EffectiveEvidenceConflicting,
		EffectiveEvidenceMissing:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s EffectiveEvidenceState) String() string { return string(s) }

// EvidenceVerificationStatus is the closed enum of 4 verification lifecycle states.
type EvidenceVerificationStatus string

const (
	EvidenceVerificationUnverified EvidenceVerificationStatus = "unverified"
	EvidenceVerificationVerified   EvidenceVerificationStatus = "verified"
	EvidenceVerificationRejected   EvidenceVerificationStatus = "rejected"
	EvidenceVerificationSuperseded EvidenceVerificationStatus = "superseded"
)

// IsValid reports whether s is one of the 4 canonical EvidenceVerificationStatus values.
func (s EvidenceVerificationStatus) IsValid() bool {
	switch s {
	case EvidenceVerificationUnverified,
		EvidenceVerificationVerified,
		EvidenceVerificationRejected,
		EvidenceVerificationSuperseded:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s EvidenceVerificationStatus) String() string { return string(s) }

// EvidenceExtractionMethod is the closed enum of 7 provenance extraction methods.
type EvidenceExtractionMethod string

const (
	EvidenceMethodAuthoritativeFeed  EvidenceExtractionMethod = "authoritative_feed"
	EvidenceMethodStructuredParser   EvidenceExtractionMethod = "structured_parser"
	EvidenceMethodOCRExtraction      EvidenceExtractionMethod = "ocr_extraction"
	EvidenceMethodLLMExtraction      EvidenceExtractionMethod = "llm_extraction"
	EvidenceMethodHybridExtraction   EvidenceExtractionMethod = "hybrid_extraction"
	EvidenceMethodManualEntry        EvidenceExtractionMethod = "manual_entry"
	EvidenceMethodDerivedCalculation EvidenceExtractionMethod = "derived_calculation"
)

// IsValid reports whether m is one of the 7 canonical EvidenceExtractionMethod values.
func (m EvidenceExtractionMethod) IsValid() bool {
	switch m {
	case EvidenceMethodAuthoritativeFeed,
		EvidenceMethodStructuredParser,
		EvidenceMethodOCRExtraction,
		EvidenceMethodLLMExtraction,
		EvidenceMethodHybridExtraction,
		EvidenceMethodManualEntry,
		EvidenceMethodDerivedCalculation:
		return true
	default:
		return false
	}
}

// IsAutomatedExtraction reports whether m is an automated document extraction
// method (ocr_extraction, llm_extraction, or hybrid_extraction) that cannot be
// persisted as authoritative_observed or verified without explicit human verification.
func (m EvidenceExtractionMethod) IsAutomatedExtraction() bool {
	switch m {
	case EvidenceMethodOCRExtraction,
		EvidenceMethodLLMExtraction,
		EvidenceMethodHybridExtraction:
		return true
	default:
		return false
	}
}

// RequiresLocatorWithDocument reports whether m requires an EvidenceLocator
// whenever a documentRefId is supplied.
func (m EvidenceExtractionMethod) RequiresLocatorWithDocument() bool {
	switch m {
	case EvidenceMethodStructuredParser,
		EvidenceMethodOCRExtraction,
		EvidenceMethodLLMExtraction,
		EvidenceMethodHybridExtraction:
		return true
	default:
		return false
	}
}

// AllowsIntake reports whether m is permitted on ExtractionIntake/v1 records.
func (m EvidenceExtractionMethod) AllowsIntake() bool {
	switch m {
	case EvidenceMethodStructuredParser,
		EvidenceMethodOCRExtraction,
		EvidenceMethodLLMExtraction,
		EvidenceMethodHybridExtraction,
		EvidenceMethodManualEntry:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for m.
func (m EvidenceExtractionMethod) String() string { return string(m) }

// EvidenceValueKind is the closed enum of 7 exact typed value kinds.
type EvidenceValueKind string

const (
	EvidenceValueUSD            EvidenceValueKind = "usd"
	EvidenceValueCurrencyAmount EvidenceValueKind = "currency_amount"
	EvidenceValueBps            EvidenceValueKind = "bps"
	EvidenceValueDate           EvidenceValueKind = "date"
	EvidenceValueInteger        EvidenceValueKind = "integer"
	EvidenceValueBoolean        EvidenceValueKind = "boolean"
	EvidenceValueString         EvidenceValueKind = "string"
)

// IsValid reports whether k is one of the 7 canonical EvidenceValueKind values.
func (k EvidenceValueKind) IsValid() bool {
	switch k {
	case EvidenceValueUSD,
		EvidenceValueCurrencyAmount,
		EvidenceValueBps,
		EvidenceValueDate,
		EvidenceValueInteger,
		EvidenceValueBoolean,
		EvidenceValueString:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for k.
func (k EvidenceValueKind) String() string { return string(k) }

// ExtractionDocumentProfile is the closed enum of 8 AC-3 document extraction profiles.
type ExtractionDocumentProfile string

const (
	ExtractionProfileTrust              ExtractionDocumentProfile = "trust"
	ExtractionProfileWill               ExtractionDocumentProfile = "will"
	ExtractionProfilePropertyDeed       ExtractionDocumentProfile = "property_deed"
	ExtractionProfileInsurancePolicy    ExtractionDocumentProfile = "insurance_policy"
	ExtractionProfileBrokerageStatement ExtractionDocumentProfile = "brokerage_statement"
	ExtractionProfilePayrollRecord      ExtractionDocumentProfile = "payroll_record"
	ExtractionProfileTaxDocument        ExtractionDocumentProfile = "tax_document"
	ExtractionProfileLoanStatement      ExtractionDocumentProfile = "loan_statement"
)

// IsValid reports whether p is one of the 8 canonical ExtractionDocumentProfile values.
func (p ExtractionDocumentProfile) IsValid() bool {
	switch p {
	case ExtractionProfileTrust,
		ExtractionProfileWill,
		ExtractionProfilePropertyDeed,
		ExtractionProfileInsurancePolicy,
		ExtractionProfileBrokerageStatement,
		ExtractionProfilePayrollRecord,
		ExtractionProfileTaxDocument,
		ExtractionProfileLoanStatement:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for p.
func (p ExtractionDocumentProfile) String() string { return string(p) }

// AllowedDocumentKinds returns the C2 DocumentKind values compatible with p.
func (p ExtractionDocumentProfile) AllowedDocumentKinds() []DocumentKind {
	switch p {
	case ExtractionProfileTrust:
		return []DocumentKind{DocumentKindTrust}
	case ExtractionProfileWill:
		return []DocumentKind{DocumentKindWill}
	case ExtractionProfilePropertyDeed:
		return []DocumentKind{DocumentKindDeed}
	case ExtractionProfileInsurancePolicy:
		return []DocumentKind{DocumentKindPolicyDec}
	case ExtractionProfileBrokerageStatement:
		return []DocumentKind{DocumentKindStatement}
	case ExtractionProfilePayrollRecord:
		return []DocumentKind{DocumentKindPaystub, DocumentKindW2}
	case ExtractionProfileTaxDocument:
		return []DocumentKind{DocumentKind1040, DocumentKindW2}
	case ExtractionProfileLoanStatement:
		return []DocumentKind{DocumentKindStatement}
	default:
		return nil
	}
}

// MatchesDocumentKind reports whether a C2 DocumentRef of kind is compatible
// with extraction profile p.
func (p ExtractionDocumentProfile) MatchesDocumentKind(kind DocumentKind) bool {
	return slices.Contains(p.AllowedDocumentKinds(), kind)
}

// IntakeCompleteness classifies whether an ExtractionIntake captured a partial
// or complete set of expected facts from a document.
type IntakeCompleteness string

const (
	IntakeCompletenessPartial  IntakeCompleteness = "partial"
	IntakeCompletenessComplete IntakeCompleteness = "complete"
)

// IsValid reports whether c is partial or complete.
func (c IntakeCompleteness) IsValid() bool {
	return c == IntakeCompletenessPartial || c == IntakeCompletenessComplete
}

// String returns the canonical wire value for c.
func (c IntakeCompleteness) String() string { return string(c) }

// EvidenceScope is the closed enum of 6 AC-4 missing-information discovery scopes.
type EvidenceScope string

const (
	EvidenceScopeEstateOwnership EvidenceScope = "estate_ownership"
	EvidenceScopeInsuranceRisk   EvidenceScope = "insurance_risk"
	EvidenceScopeRealEstateDebt  EvidenceScope = "real_estate_debt"
	EvidenceScopeRetirementTax   EvidenceScope = "retirement_tax"
	EvidenceScopeCashIngestion   EvidenceScope = "cash_ingestion"
	EvidenceScopePayrollIncome   EvidenceScope = "payroll_income"
)

// IsValid reports whether s is one of the 6 canonical EvidenceScope values.
func (s EvidenceScope) IsValid() bool {
	switch s {
	case EvidenceScopeEstateOwnership,
		EvidenceScopeInsuranceRisk,
		EvidenceScopeRealEstateDebt,
		EvidenceScopeRetirementTax,
		EvidenceScopeCashIngestion,
		EvidenceScopePayrollIncome:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s EvidenceScope) String() string { return string(s) }

// AllEvidenceScopes returns all 6 canonical EvidenceScopes in deterministic order.
func AllEvidenceScopes() []EvidenceScope {
	return []EvidenceScope{
		EvidenceScopeEstateOwnership,
		EvidenceScopeInsuranceRisk,
		EvidenceScopeRealEstateDebt,
		EvidenceScopeRetirementTax,
		EvidenceScopeCashIngestion,
		EvidenceScopePayrollIncome,
	}
}

// MissingEvidencePriority ranks missing-evidence discovery findings.
type MissingEvidencePriority string

const (
	MissingEvidencePriorityCritical MissingEvidencePriority = "critical"
	MissingEvidencePriorityHigh     MissingEvidencePriority = "high"
	MissingEvidencePriorityMedium   MissingEvidencePriority = "medium"
	MissingEvidencePriorityLow      MissingEvidencePriority = "low"
)

// IsValid reports whether p is critical, high, medium, or low.
func (p MissingEvidencePriority) IsValid() bool {
	switch p {
	case MissingEvidencePriorityCritical,
		MissingEvidencePriorityHigh,
		MissingEvidencePriorityMedium,
		MissingEvidencePriorityLow:
		return true
	default:
		return false
	}
}

// Rank returns the deterministic sort order (1 = critical .. 4 = low).
func (p MissingEvidencePriority) Rank() int {
	switch p {
	case MissingEvidencePriorityCritical:
		return 1
	case MissingEvidencePriorityHigh:
		return 2
	case MissingEvidencePriorityMedium:
		return 3
	case MissingEvidencePriorityLow:
		return 4
	default:
		return 99
	}
}

// String returns the canonical wire value for p.
func (p MissingEvidencePriority) String() string { return string(p) }

// VerifyEvidenceAction classifies a human verification decision on an EvidenceRef.
type VerifyEvidenceAction string

const (
	VerifyEvidenceActionVerify VerifyEvidenceAction = "verify"
	VerifyEvidenceActionReject VerifyEvidenceAction = "reject"
)

// IsValid reports whether a is verify or reject.
func (a VerifyEvidenceAction) IsValid() bool {
	return a == VerifyEvidenceActionVerify || a == VerifyEvidenceActionReject
}

// String returns the canonical wire value for a.
func (a VerifyEvidenceAction) String() string { return string(a) }

// EvidenceConflictStatus summarizes the conflict state of a field assessment.
type EvidenceConflictStatus string

const (
	EvidenceConflictStatusNone                  EvidenceConflictStatus = "none"
	EvidenceConflictStatusCorroborated          EvidenceConflictStatus = "corroborated"
	EvidenceConflictStatusAuthorityResolvable   EvidenceConflictStatus = "authority_resolvable"
	EvidenceConflictStatusHumanApprovalRequired EvidenceConflictStatus = "human_approval_required"
)

// IsValid reports whether s is a canonical EvidenceConflictStatus.
func (s EvidenceConflictStatus) IsValid() bool {
	switch s {
	case EvidenceConflictStatusNone,
		EvidenceConflictStatusCorroborated,
		EvidenceConflictStatusAuthorityResolvable,
		EvidenceConflictStatusHumanApprovalRequired:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s EvidenceConflictStatus) String() string { return string(s) }

// EvidenceConflictCode classifies why a field assessment is flagged.
type EvidenceConflictCode string

const (
	EvidenceConflictCodeValueDisagreement          EvidenceConflictCode = "value_disagreement"
	EvidenceConflictCodeUnverifiedPendingSupersede EvidenceConflictCode = "unverified_pending_supersession"
	EvidenceConflictCodeDocumentDigestDrift        EvidenceConflictCode = "document_digest_drift"
)

// IsValid reports whether c is a canonical EvidenceConflictCode.
func (c EvidenceConflictCode) IsValid() bool {
	switch c {
	case EvidenceConflictCodeValueDisagreement,
		EvidenceConflictCodeUnverifiedPendingSupersede,
		EvidenceConflictCodeDocumentDigestDrift:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for c.
func (c EvidenceConflictCode) String() string { return string(c) }

// EvidenceResolutionPolicy selects how ResolveEvidenceConflict resolves a conflict.
type EvidenceResolutionPolicy string

const (
	EvidenceResolutionPolicyAuthorityPrecedence EvidenceResolutionPolicy = "authority_precedence"
	EvidenceResolutionPolicyHumanApproval       EvidenceResolutionPolicy = "human_approval"
)

// IsValid reports whether p is authority_precedence or human_approval.
func (p EvidenceResolutionPolicy) IsValid() bool {
	return p == EvidenceResolutionPolicyAuthorityPrecedence || p == EvidenceResolutionPolicyHumanApproval
}

// String returns the canonical wire value for p.
func (p EvidenceResolutionPolicy) String() string { return string(p) }

// EvidenceLoserAction selects the terminal lifecycle state applied to losing
// observations in ResolveEvidenceConflict.
type EvidenceLoserAction string

const (
	EvidenceLoserActionSuperseded EvidenceLoserAction = "superseded"
	EvidenceLoserActionRejected   EvidenceLoserAction = "rejected"
)

// IsValid reports whether a is superseded or rejected.
func (a EvidenceLoserAction) IsValid() bool {
	return a == EvidenceLoserActionSuperseded || a == EvidenceLoserActionRejected
}

// String returns the canonical wire value for a.
func (a EvidenceLoserAction) String() string { return string(a) }

// ExtractionIntakeStatus classifies the outcome of IntakeDocumentExtraction.
type ExtractionIntakeStatus string

const (
	ExtractionIntakeStatusCreated   ExtractionIntakeStatus = "created"
	ExtractionIntakeStatusUpdated   ExtractionIntakeStatus = "updated"
	ExtractionIntakeStatusDuplicate ExtractionIntakeStatus = "duplicate"
	ExtractionIntakeStatusPreview   ExtractionIntakeStatus = "preview"
)

// IsValid reports whether s is created, updated, duplicate, or preview.
func (s ExtractionIntakeStatus) IsValid() bool {
	switch s {
	case ExtractionIntakeStatusCreated,
		ExtractionIntakeStatusUpdated,
		ExtractionIntakeStatusDuplicate,
		ExtractionIntakeStatusPreview:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for s.
func (s ExtractionIntakeStatus) String() string { return string(s) }

// MissingEvidenceCode classifies each finding returned by DiscoverMissingEvidence.
type MissingEvidenceCode string

const (
	MissingEvidenceCodeMissing             MissingEvidenceCode = "missing_evidence"
	MissingEvidenceCodeUnverifiedReview    MissingEvidenceCode = "unverified_extraction_requires_review"
	MissingEvidenceCodeConflictingResolve  MissingEvidenceCode = "conflicting_evidence_requires_resolution"
	MissingEvidenceCodeDocumentChanged     MissingEvidenceCode = "source_document_changed"
	MissingEvidenceCodeStaleSourceCoverage MissingEvidenceCode = "stale_source_coverage"
)

// IsValid reports whether c is a canonical MissingEvidenceCode.
func (c MissingEvidenceCode) IsValid() bool {
	switch c {
	case MissingEvidenceCodeMissing,
		MissingEvidenceCodeUnverifiedReview,
		MissingEvidenceCodeConflictingResolve,
		MissingEvidenceCodeDocumentChanged,
		MissingEvidenceCodeStaleSourceCoverage:
		return true
	default:
		return false
	}
}

// String returns the canonical wire value for c.
func (c MissingEvidenceCode) String() string { return string(c) }

// EvidenceValue carries an exact typed financial or factual value without
// floating-point rounding. Exactly one typed field must be populated matching Kind.
type EvidenceValue struct {
	Kind           EvidenceValueKind `json:"kind"`
	USD            *USD              `json:"usd,omitempty"`
	CurrencyAmount *CurrencyAmount   `json:"currencyAmount,omitempty"`
	Bps            *int              `json:"bps,omitempty"`
	Date           string            `json:"date,omitempty"`
	Integer        *int64            `json:"integer,omitempty"`
	Boolean        *bool             `json:"boolean,omitempty"`
	String         *string           `json:"string,omitempty"`
}

// UnmarshalJSON strictly decodes EvidenceValue, rejecting unknown fields,
// nulls, missing or multiple typed fields, and credential/secret material.
func (v *EvidenceValue) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Kind           EvidenceValueKind `json:"kind"`
		USD            *USD              `json:"usd,omitempty"`
		CurrencyAmount json.RawMessage   `json:"currencyAmount,omitempty"`
		Bps            *int              `json:"bps,omitempty"`
		Date           *string           `json:"date,omitempty"`
		Integer        *int64            `json:"integer,omitempty"`
		Boolean        *bool             `json:"boolean,omitempty"`
		String         *string           `json:"string,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var ccy *CurrencyAmount
	if len(wire.CurrencyAmount) > 0 {
		var ccyWire struct {
			Currency string `json:"currency"`
			Amount   string `json:"amount"`
		}
		if err := contractjson.Object(wire.CurrencyAmount, &ccyWire); err != nil {
			return contractjson.At("currencyAmount", err)
		}
		ccy = &CurrencyAmount{
			Currency: ccyWire.Currency,
			Amount:   ccyWire.Amount,
		}
	}
	dateVal := ""
	if wire.Date != nil {
		if strings.TrimSpace(*wire.Date) == "" {
			return contractjson.At("date", errors.New("date must be nonblank when supplied"))
		}
		dateVal = *wire.Date
	}
	decoded := EvidenceValue{
		Kind:           wire.Kind,
		USD:            wire.USD,
		CurrencyAmount: ccy,
		Bps:            wire.Bps,
		Date:           dateVal,
		Integer:        wire.Integer,
		Boolean:        wire.Boolean,
		String:         wire.String,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*v = canon
	return nil
}

// Validate checks EvidenceValue invariants without mutating v.
func (v EvidenceValue) Validate() error {
	_, err := v.Canonical()
	return err
}

// Canonical validates v and returns a deep-cloned normalized copy.
func (v EvidenceValue) Canonical() (EvidenceValue, error) {
	if !v.Kind.IsValid() {
		return EvidenceValue{}, contractjson.At("kind", errors.New("kind must be usd, currency_amount, bps, date, integer, boolean, or string"))
	}
	rejectExtra := func(present bool, field string) error {
		if present {
			return contractjson.At(field, fmt.Errorf("%s must be omitted when kind is %q", field, v.Kind))
		}
		return nil
	}
	switch v.Kind {
	case EvidenceValueUSD:
		if v.USD == nil {
			return EvidenceValue{}, contractjson.At("usd", errors.New("usd is required when kind is usd"))
		}
		if err := firstError(
			rejectExtra(v.CurrencyAmount != nil, "currencyAmount"),
			rejectExtra(v.Bps != nil, "bps"),
			rejectExtra(v.Date != "", "date"),
			rejectExtra(v.Integer != nil, "integer"),
			rejectExtra(v.Boolean != nil, "boolean"),
			rejectExtra(v.String != nil, "string"),
		); err != nil {
			return EvidenceValue{}, err
		}
		return EvidenceValue{Kind: EvidenceValueUSD, USD: cloneOtherAssetUSD(v.USD)}, nil

	case EvidenceValueCurrencyAmount:
		if v.CurrencyAmount == nil {
			return EvidenceValue{}, contractjson.At("currencyAmount", errors.New("currencyAmount is required when kind is currency_amount"))
		}
		if err := firstError(
			rejectExtra(v.USD != nil, "usd"),
			rejectExtra(v.Bps != nil, "bps"),
			rejectExtra(v.Date != "", "date"),
			rejectExtra(v.Integer != nil, "integer"),
			rejectExtra(v.Boolean != nil, "boolean"),
			rejectExtra(v.String != nil, "string"),
		); err != nil {
			return EvidenceValue{}, err
		}
		minor, err := v.CurrencyAmount.MinorUnits()
		if err != nil {
			return EvidenceValue{}, contractjson.At("currencyAmount", contractjson.Invalid(err))
		}
		norm := currencyAmount(v.CurrencyAmount.Currency, minor)
		return EvidenceValue{Kind: EvidenceValueCurrencyAmount, CurrencyAmount: &norm}, nil

	case EvidenceValueBps:
		if v.Bps == nil {
			return EvidenceValue{}, contractjson.At("bps", errors.New("bps is required when kind is bps"))
		}
		if err := firstError(
			rejectExtra(v.USD != nil, "usd"),
			rejectExtra(v.CurrencyAmount != nil, "currencyAmount"),
			rejectExtra(v.Date != "", "date"),
			rejectExtra(v.Integer != nil, "integer"),
			rejectExtra(v.Boolean != nil, "boolean"),
			rejectExtra(v.String != nil, "string"),
		); err != nil {
			return EvidenceValue{}, err
		}
		return EvidenceValue{Kind: EvidenceValueBps, Bps: cloneIntPtr(v.Bps)}, nil

	case EvidenceValueDate:
		if v.Date == "" {
			return EvidenceValue{}, contractjson.At("date", errors.New("date is required when kind is date"))
		}
		if err := firstError(
			rejectExtra(v.USD != nil, "usd"),
			rejectExtra(v.CurrencyAmount != nil, "currencyAmount"),
			rejectExtra(v.Bps != nil, "bps"),
			rejectExtra(v.Integer != nil, "integer"),
			rejectExtra(v.Boolean != nil, "boolean"),
			rejectExtra(v.String != nil, "string"),
		); err != nil {
			return EvidenceValue{}, err
		}
		if err := validateDocumentCivilDate(v.Date); err != nil {
			return EvidenceValue{}, contractjson.At("date", err)
		}
		return EvidenceValue{Kind: EvidenceValueDate, Date: v.Date}, nil

	case EvidenceValueInteger:
		if v.Integer == nil {
			return EvidenceValue{}, contractjson.At("integer", errors.New("integer is required when kind is integer"))
		}
		if err := firstError(
			rejectExtra(v.USD != nil, "usd"),
			rejectExtra(v.CurrencyAmount != nil, "currencyAmount"),
			rejectExtra(v.Bps != nil, "bps"),
			rejectExtra(v.Date != "", "date"),
			rejectExtra(v.Boolean != nil, "boolean"),
			rejectExtra(v.String != nil, "string"),
		); err != nil {
			return EvidenceValue{}, err
		}
		val := *v.Integer
		return EvidenceValue{Kind: EvidenceValueInteger, Integer: &val}, nil

	case EvidenceValueBoolean:
		if v.Boolean == nil {
			return EvidenceValue{}, contractjson.At("boolean", errors.New("boolean is required when kind is boolean"))
		}
		if err := firstError(
			rejectExtra(v.USD != nil, "usd"),
			rejectExtra(v.CurrencyAmount != nil, "currencyAmount"),
			rejectExtra(v.Bps != nil, "bps"),
			rejectExtra(v.Date != "", "date"),
			rejectExtra(v.Integer != nil, "integer"),
			rejectExtra(v.String != nil, "string"),
		); err != nil {
			return EvidenceValue{}, err
		}
		val := *v.Boolean
		return EvidenceValue{Kind: EvidenceValueBoolean, Boolean: &val}, nil

	case EvidenceValueString:
		if v.String == nil {
			return EvidenceValue{}, contractjson.At("string", errors.New("string is required when kind is string"))
		}
		if err := firstError(
			rejectExtra(v.USD != nil, "usd"),
			rejectExtra(v.CurrencyAmount != nil, "currencyAmount"),
			rejectExtra(v.Bps != nil, "bps"),
			rejectExtra(v.Date != "", "date"),
			rejectExtra(v.Integer != nil, "integer"),
			rejectExtra(v.Boolean != nil, "boolean"),
		); err != nil {
			return EvidenceValue{}, err
		}
		rawStr := *v.String
		if !utf8.ValidString(rawStr) {
			return EvidenceValue{}, contractjson.At("string", errors.New("string must be valid UTF-8"))
		}
		for _, r := range rawStr {
			if unicode.IsControl(r) && r != '\n' && r != '\t' {
				return EvidenceValue{}, contractjson.At("string", errors.New("string must not contain control characters other than newline and tab"))
			}
		}
		trimmed := strings.TrimSpace(rawStr)
		if trimmed == "" {
			return EvidenceValue{}, contractjson.At("string", errors.New("string must be nonblank"))
		}
		if len(trimmed) > EvidenceMaxStringValueBytes {
			return EvidenceValue{}, contractjson.At("string", fmt.Errorf("string must be at most %d UTF-8 bytes", EvidenceMaxStringValueBytes))
		}
		if err := ValidateNoCredentialMaterial("string", trimmed); err != nil {
			return EvidenceValue{}, err
		}
		return EvidenceValue{Kind: EvidenceValueString, String: &trimmed}, nil
	}
	return EvidenceValue{}, contractjson.At("kind", errors.New("unsupported value kind"))
}

// CanonicalValue returns the exact deterministic canonical encoding for v:
//   - usd             -> "usd:<cents>"
//   - currency_amount -> "currency:<CCY>:<minor>"
//   - bps             -> "bps:<int>"
//   - date            -> "date:<YYYY-MM-DD>"
//   - integer         -> "int:<int64>"
//   - boolean         -> "bool:<true|false>"
//   - string          -> "str:<trimmed>"
func (v EvidenceValue) CanonicalValue() (string, error) {
	canon, err := v.Canonical()
	if err != nil {
		return "", err
	}
	switch canon.Kind {
	case EvidenceValueUSD:
		return "usd:" + strconv.FormatInt(canon.USD.Cents(), 10), nil
	case EvidenceValueCurrencyAmount:
		minor, err := canon.CurrencyAmount.MinorUnits()
		if err != nil {
			return "", contractjson.At("currencyAmount", contractjson.Invalid(err))
		}
		return "currency:" + canon.CurrencyAmount.Currency + ":" + strconv.FormatInt(minor, 10), nil
	case EvidenceValueBps:
		return "bps:" + strconv.Itoa(*canon.Bps), nil
	case EvidenceValueDate:
		return "date:" + canon.Date, nil
	case EvidenceValueInteger:
		return "int:" + strconv.FormatInt(*canon.Integer, 10), nil
	case EvidenceValueBoolean:
		if *canon.Boolean {
			return "bool:true", nil
		}
		return "bool:false", nil
	case EvidenceValueString:
		return "str:" + *canon.String, nil
	default:
		return "", contractjson.At("kind", errors.New("unsupported value kind"))
	}
}

// EvidenceUSDDisagreementDelta computes the exact absolute integer-cent delta
// between two USD EvidenceValues without floating-point arithmetic. Returns
// ok=false if either value is not of kind usd.
func EvidenceUSDDisagreementDelta(a, b EvidenceValue) (USD, bool, error) {
	if a.Kind != EvidenceValueUSD || b.Kind != EvidenceValueUSD {
		return USD{}, false, nil
	}
	ca, err := a.Canonical()
	if err != nil {
		return USD{}, false, err
	}
	cb, err := b.Canonical()
	if err != nil {
		return USD{}, false, err
	}
	return exactCentsSpread(ca.USD.Cents(), cb.USD.Cents())
}

// EvidenceSliceUSDDisagreementDelta computes the exact integer-cent spread
// (max - min) across a slice of USD EvidenceValues. Returns nil, false, nil
// when fewer than 2 values are supplied or any value is not of kind usd.
func EvidenceSliceUSDDisagreementDelta(values []EvidenceValue) (*USD, bool, error) {
	if len(values) < 2 {
		return nil, false, nil
	}
	var minCents, maxCents int64
	for i, v := range values {
		if v.Kind != EvidenceValueUSD {
			return nil, false, nil
		}
		c, err := v.Canonical()
		if err != nil {
			return nil, false, err
		}
		cents := c.USD.Cents()
		if i == 0 || cents < minCents {
			minCents = cents
		}
		if i == 0 || cents > maxCents {
			maxCents = cents
		}
	}
	delta, ok, err := exactCentsSpread(minCents, maxCents)
	if err != nil || !ok {
		return nil, ok, err
	}
	return &delta, true, nil
}

func exactCentsSpread(a, b int64) (USD, bool, error) {
	lo, hi := a, b
	if lo > hi {
		lo, hi = hi, lo
	}
	diff := uint64(hi) - uint64(lo)
	if diff > math.MaxInt64 {
		return USD{}, false, contractjson.Invalid(errors.New("USD disagreement delta exceeds signed 64-bit cents"))
	}
	return USDFromCents(int64(diff)), true, nil
}

// EvidenceBpsDisagreementDelta computes the exact absolute integer basis-point
// delta between two bps EvidenceValues. Returns ok=false if either value is
// not of kind bps.
func EvidenceBpsDisagreementDelta(a, b EvidenceValue) (int, bool, error) {
	if a.Kind != EvidenceValueBps || b.Kind != EvidenceValueBps {
		return 0, false, nil
	}
	ca, err := a.Canonical()
	if err != nil {
		return 0, false, err
	}
	cb, err := b.Canonical()
	if err != nil {
		return 0, false, err
	}
	return exactBpsSpread(*ca.Bps, *cb.Bps)
}

// EvidenceSliceBpsDisagreementDelta computes the exact integer basis-point
// spread (max - min) across a slice of bps EvidenceValues. Returns nil, false,
// nil when fewer than 2 values are supplied or any value is not of kind bps.
func EvidenceSliceBpsDisagreementDelta(values []EvidenceValue) (*int, bool, error) {
	if len(values) < 2 {
		return nil, false, nil
	}
	var minBps, maxBps int
	for i, v := range values {
		if v.Kind != EvidenceValueBps {
			return nil, false, nil
		}
		c, err := v.Canonical()
		if err != nil {
			return nil, false, err
		}
		bps := *c.Bps
		if i == 0 || bps < minBps {
			minBps = bps
		}
		if i == 0 || bps > maxBps {
			maxBps = bps
		}
	}
	delta, ok, err := exactBpsSpread(minBps, maxBps)
	if err != nil || !ok {
		return nil, ok, err
	}
	return &delta, true, nil
}

func exactBpsSpread(a, b int) (int, bool, error) {
	lo, hi := int64(a), int64(b)
	if lo > hi {
		lo, hi = hi, lo
	}
	diff := uint64(hi) - uint64(lo)
	if diff > math.MaxInt {
		return 0, false, contractjson.Invalid(errors.New("bps disagreement delta exceeds signed int range"))
	}
	return int(diff), true, nil
}

// EvidenceLocator pinpoints where a fact appeared inside a referenced source
// document (page range, section heading, tax/form line or box, anchor label,
// and/or character span).
type EvidenceLocator struct {
	PageStart     *int   `json:"pageStart,omitempty"`
	PageEnd       *int   `json:"pageEnd,omitempty"`
	Section       string `json:"section,omitempty"`
	LineOrBox     string `json:"lineOrBox,omitempty"`
	AnchorLabel   string `json:"anchorLabel,omitempty"`
	CharacterSpan string `json:"characterSpan,omitempty"`
}

// UnmarshalJSON strictly decodes EvidenceLocator.
func (l *EvidenceLocator) UnmarshalJSON(raw []byte) error {
	var wire struct {
		PageStart     *int    `json:"pageStart,omitempty"`
		PageEnd       *int    `json:"pageEnd,omitempty"`
		Section       *string `json:"section,omitempty"`
		LineOrBox     *string `json:"lineOrBox,omitempty"`
		AnchorLabel   *string `json:"anchorLabel,omitempty"`
		CharacterSpan *string `json:"characterSpan,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	section, err := decodeOptionalNonblankString("section", wire.Section)
	if err != nil {
		return err
	}
	lineOrBox, err := decodeOptionalNonblankString("lineOrBox", wire.LineOrBox)
	if err != nil {
		return err
	}
	anchorLabel, err := decodeOptionalNonblankString("anchorLabel", wire.AnchorLabel)
	if err != nil {
		return err
	}
	charSpan, err := decodeOptionalNonblankString("characterSpan", wire.CharacterSpan)
	if err != nil {
		return err
	}
	decoded := EvidenceLocator{
		PageStart:     wire.PageStart,
		PageEnd:       wire.PageEnd,
		Section:       section,
		LineOrBox:     lineOrBox,
		AnchorLabel:   anchorLabel,
		CharacterSpan: charSpan,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*l = canon
	return nil
}

// Validate checks EvidenceLocator invariants without mutating l.
func (l EvidenceLocator) Validate() error {
	_, err := l.Canonical()
	return err
}

// Canonical validates l and returns a deep-cloned normalized copy.
func (l EvidenceLocator) Canonical() (EvidenceLocator, error) {
	if l.PageStart != nil && *l.PageStart < 1 {
		return EvidenceLocator{}, contractjson.At("pageStart", errors.New("pageStart must be at least 1"))
	}
	if l.PageEnd != nil {
		if l.PageStart == nil {
			return EvidenceLocator{}, contractjson.At("pageEnd", errors.New("pageEnd requires pageStart"))
		}
		if *l.PageEnd < *l.PageStart {
			return EvidenceLocator{}, contractjson.At("pageEnd", errors.New("pageEnd must be greater than or equal to pageStart"))
		}
	}
	var section, lineOrBox, anchorLabel string
	var err error
	if l.Section != "" {
		section, err = normalizeBoundedSingleLine("section", l.Section, EvidenceMaxLocatorSectionBytes)
		if err != nil {
			return EvidenceLocator{}, err
		}
		if err := ValidateNoCredentialMaterial("section", section); err != nil {
			return EvidenceLocator{}, err
		}
	}
	if l.LineOrBox != "" {
		lineOrBox, err = normalizeBoundedSingleLine("lineOrBox", l.LineOrBox, EvidenceMaxLocatorLineOrBoxBytes)
		if err != nil {
			return EvidenceLocator{}, err
		}
		if err := ValidateNoCredentialMaterial("lineOrBox", lineOrBox); err != nil {
			return EvidenceLocator{}, err
		}
	}
	if l.AnchorLabel != "" {
		anchorLabel, err = normalizeBoundedSingleLine("anchorLabel", l.AnchorLabel, EvidenceMaxLocatorAnchorBytes)
		if err != nil {
			return EvidenceLocator{}, err
		}
		if err := ValidateNoCredentialMaterial("anchorLabel", anchorLabel); err != nil {
			return EvidenceLocator{}, err
		}
	}
	if l.CharacterSpan != "" {
		if !characterSpanRe.MatchString(l.CharacterSpan) {
			return EvidenceLocator{}, contractjson.At("characterSpan", errors.New("characterSpan must match ^[0-9]+:[0-9]+$"))
		}
		startStr, endStr, _ := strings.Cut(l.CharacterSpan, ":")
		startOff, errStart := strconv.ParseInt(startStr, 10, 64)
		endOff, errEnd := strconv.ParseInt(endStr, 10, 64)
		if errStart != nil || errEnd != nil || startOff < 0 || endOff < startOff {
			return EvidenceLocator{}, contractjson.At("characterSpan", errors.New("characterSpan start must be less than or equal to end"))
		}
	}
	if l.PageStart == nil && section == "" && lineOrBox == "" && anchorLabel == "" && l.CharacterSpan == "" {
		return EvidenceLocator{}, contractjson.Invalid(errors.New("locator must specify at least one of pageStart, section, lineOrBox, anchorLabel, or characterSpan"))
	}
	return EvidenceLocator{
		PageStart:     cloneIntPtr(l.PageStart),
		PageEnd:       cloneIntPtr(l.PageEnd),
		Section:       section,
		LineOrBox:     lineOrBox,
		AnchorLabel:   anchorLabel,
		CharacterSpan: l.CharacterSpan,
	}, nil
}

// EvidenceRelatedRevision links an EvidenceRef to a specific C0 revision of a
// related household record.
type EvidenceRelatedRevision struct {
	TargetRef AuditLogTargetRef `json:"targetRef"`
	Revision  Revision          `json:"revision"`
}

// UnmarshalJSON strictly decodes EvidenceRelatedRevision.
func (r *EvidenceRelatedRevision) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef AuditLogTargetRef `json:"targetRef"`
		Revision  Revision          `json:"revision"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	decoded := EvidenceRelatedRevision{
		TargetRef: wire.TargetRef,
		Revision:  wire.Revision,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks EvidenceRelatedRevision invariants without mutating r.
func (r EvidenceRelatedRevision) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned copy.
func (r EvidenceRelatedRevision) Canonical() (EvidenceRelatedRevision, error) {
	if err := r.TargetRef.Validate(); err != nil {
		return EvidenceRelatedRevision{}, contractjson.At("targetRef", err)
	}
	if err := ValidateNoCredentialMaterial("domain", r.TargetRef.Domain); err != nil {
		return EvidenceRelatedRevision{}, contractjson.At("targetRef", err)
	}
	for i, part := range r.TargetRef.KeyParts {
		if err := ValidateNoCredentialMaterial("", part); err != nil {
			return EvidenceRelatedRevision{}, contractjson.At("targetRef", contractjson.At("keyParts", contractjson.At(strconv.Itoa(i), err)))
		}
	}
	if _, err := storage.ParseCanonicalRevision(r.Revision.String()); err != nil {
		return EvidenceRelatedRevision{}, contractjson.At("revision", contractjson.Invalid(err))
	}
	return EvidenceRelatedRevision{
		TargetRef: AuditLogTargetRef{
			Domain:   r.TargetRef.Domain,
			KeyParts: slices.Clone(r.TargetRef.KeyParts),
		},
		Revision: r.Revision,
	}, nil
}

func compareEvidenceRelatedRevision(a, b EvidenceRelatedRevision) int {
	if c := strings.Compare(a.TargetRef.Domain, b.TargetRef.Domain); c != 0 {
		return c
	}
	if c := slices.Compare(a.TargetRef.KeyParts, b.TargetRef.KeyParts); c != 0 {
		return c
	}
	ra, errA := storage.ParseCanonicalRevision(a.Revision.String())
	rb, errB := storage.ParseCanonicalRevision(b.Revision.String())
	if errA == nil && errB == nil {
		return cmp.Compare(ra, rb)
	}
	return strings.Compare(a.Revision.String(), b.Revision.String())
}

func canonicalizeEvidenceRelatedRevisions(revs []EvidenceRelatedRevision) ([]EvidenceRelatedRevision, error) {
	if len(revs) == 0 {
		return nil, nil
	}
	if len(revs) > EvidenceMaxRelatedRevisions {
		return nil, contractjson.At("relatedRevisions", fmt.Errorf("relatedRevisions exceeds maximum of %d entries", EvidenceMaxRelatedRevisions))
	}
	out := make([]EvidenceRelatedRevision, 0, len(revs))
	for i, rev := range revs {
		canon, err := rev.Canonical()
		if err != nil {
			return nil, contractjson.At("relatedRevisions", contractjson.At(strconv.Itoa(i), err))
		}
		out = append(out, canon)
	}
	slices.SortFunc(out, compareEvidenceRelatedRevision)
	for i := 1; i < len(out); i++ {
		if compareEvidenceRelatedRevision(out[i-1], out[i]) == 0 {
			return nil, contractjson.At("relatedRevisions", errors.New("relatedRevisions must not contain duplicate entries"))
		}
	}
	return slices.Clip(out), nil
}

// EvidenceRef is the v1 C0 field-level financial evidence payload persisted
// inside VersionedEnvelope[EvidenceRef] under v1/evidenceref and v1/evidencerefrev.
type EvidenceRef struct {
	ID                     string                     `json:"id"`
	TargetRef              EvidenceTargetRef          `json:"targetRef"`
	FieldPath              string                     `json:"fieldPath"`
	Value                  EvidenceValue              `json:"value"`
	CanonicalValue         string                     `json:"canonicalValue"`
	DocumentRefID          string                     `json:"documentRefId,omitempty"`
	DocumentSHA256         string                     `json:"documentSha256,omitempty"`
	DataSourceID           string                     `json:"dataSourceId,omitempty"`
	DataSourceDomain       DataSourceDomain           `json:"dataSourceDomain,omitempty"`
	SourceRecordID         string                     `json:"sourceRecordId,omitempty"`
	Locator                *EvidenceLocator           `json:"locator,omitempty"`
	EffectiveDate          string                     `json:"effectiveDate"`
	ObservedAt             string                     `json:"observedAt"`
	ExtractionMethod       EvidenceExtractionMethod   `json:"extractionMethod"`
	QualityState           EvidenceQualityState       `json:"qualityState"`
	VerificationStatus     EvidenceVerificationStatus `json:"verificationStatus"`
	AuthorityRank          *int                       `json:"authorityRank,omitempty"`
	ModelConfidenceBps     *int                       `json:"modelConfidenceBps,omitempty"`
	ExtractionAgent        string                     `json:"extractionAgent,omitempty"`
	IntakeID               string                     `json:"intakeId,omitempty"`
	VerifiedAt             string                     `json:"verifiedAt,omitempty"`
	VerifiedByEntityID     string                     `json:"verifiedByEntityId,omitempty"`
	VerificationNote       string                     `json:"verificationNote,omitempty"`
	SupersededByEvidenceID string                     `json:"supersededByEvidenceId,omitempty"`
	RelatedRevisions       []EvidenceRelatedRevision  `json:"relatedRevisions,omitempty"`
	EvidenceDigest         string                     `json:"evidenceDigest"`
	Notes                  string                     `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes EvidenceRef, rejecting unknown fields
// (including raw binary/base64 attachment fields), nulls, explicit blank
// optional strings, invalid enums/paths/refs, and credential/secret material.
func (e *EvidenceRef) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                     string                     `json:"id"`
		TargetRef              EvidenceTargetRef          `json:"targetRef"`
		FieldPath              string                     `json:"fieldPath"`
		Value                  EvidenceValue              `json:"value"`
		CanonicalValue         *string                    `json:"canonicalValue,omitempty"`
		DocumentRefID          *string                    `json:"documentRefId,omitempty"`
		DocumentSHA256         *string                    `json:"documentSha256,omitempty"`
		DataSourceID           *string                    `json:"dataSourceId,omitempty"`
		DataSourceDomain       *DataSourceDomain          `json:"dataSourceDomain,omitempty"`
		SourceRecordID         *string                    `json:"sourceRecordId,omitempty"`
		Locator                *EvidenceLocator           `json:"locator,omitempty"`
		EffectiveDate          string                     `json:"effectiveDate"`
		ObservedAt             string                     `json:"observedAt"`
		ExtractionMethod       EvidenceExtractionMethod   `json:"extractionMethod"`
		QualityState           EvidenceQualityState       `json:"qualityState"`
		VerificationStatus     EvidenceVerificationStatus `json:"verificationStatus"`
		AuthorityRank          *int                       `json:"authorityRank,omitempty"`
		ModelConfidenceBps     *int                       `json:"modelConfidenceBps,omitempty"`
		ExtractionAgent        *string                    `json:"extractionAgent,omitempty"`
		IntakeID               *string                    `json:"intakeId,omitempty"`
		VerifiedAt             *string                    `json:"verifiedAt,omitempty"`
		VerifiedByEntityID     *string                    `json:"verifiedByEntityId,omitempty"`
		VerificationNote       *string                    `json:"verificationNote,omitempty"`
		SupersededByEvidenceID *string                    `json:"supersededByEvidenceId,omitempty"`
		RelatedRevisions       json.RawMessage            `json:"relatedRevisions,omitempty"`
		EvidenceDigest         *string                    `json:"evidenceDigest,omitempty"`
		Notes                  *string                    `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	canonicalValue, err := decodeOptionalNonblankString("canonicalValue", wire.CanonicalValue)
	if err != nil {
		return err
	}
	docRefID, err := decodeOptionalNonblankString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	docSHA256, err := decodeOptionalNonblankString("documentSha256", wire.DocumentSHA256)
	if err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	var dataSourceDomain DataSourceDomain
	if wire.DataSourceDomain != nil {
		if strings.TrimSpace(string(*wire.DataSourceDomain)) == "" {
			return contractjson.At("dataSourceDomain", errors.New("dataSourceDomain must be nonblank when supplied"))
		}
		dataSourceDomain = *wire.DataSourceDomain
	}
	sourceRecordID, err := decodeOptionalNonblankString("sourceRecordId", wire.SourceRecordID)
	if err != nil {
		return err
	}
	extractionAgent, err := decodeOptionalNonblankString("extractionAgent", wire.ExtractionAgent)
	if err != nil {
		return err
	}
	intakeID, err := decodeOptionalNonblankString("intakeId", wire.IntakeID)
	if err != nil {
		return err
	}
	verifiedAt, err := decodeOptionalNonblankString("verifiedAt", wire.VerifiedAt)
	if err != nil {
		return err
	}
	verifiedByEntityID, err := decodeOptionalNonblankString("verifiedByEntityId", wire.VerifiedByEntityID)
	if err != nil {
		return err
	}
	verificationNote, err := decodeOptionalNonblankString("verificationNote", wire.VerificationNote)
	if err != nil {
		return err
	}
	supersededBy, err := decodeOptionalNonblankString("supersededByEvidenceId", wire.SupersededByEvidenceID)
	if err != nil {
		return err
	}
	relatedRevs, err := decodeStrictObjectSlice[EvidenceRelatedRevision](wire.RelatedRevisions)
	if err != nil {
		return contractjson.At("relatedRevisions", err)
	}
	evidenceDigest, err := decodeOptionalNonblankString("evidenceDigest", wire.EvidenceDigest)
	if err != nil {
		return err
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
	if err != nil {
		return err
	}
	decoded := EvidenceRef{
		ID:                     wire.ID,
		TargetRef:              wire.TargetRef,
		FieldPath:              wire.FieldPath,
		Value:                  wire.Value,
		CanonicalValue:         canonicalValue,
		DocumentRefID:          docRefID,
		DocumentSHA256:         docSHA256,
		DataSourceID:           dataSourceID,
		DataSourceDomain:       dataSourceDomain,
		SourceRecordID:         sourceRecordID,
		Locator:                wire.Locator,
		EffectiveDate:          wire.EffectiveDate,
		ObservedAt:             wire.ObservedAt,
		ExtractionMethod:       wire.ExtractionMethod,
		QualityState:           wire.QualityState,
		VerificationStatus:     wire.VerificationStatus,
		AuthorityRank:          wire.AuthorityRank,
		ModelConfidenceBps:     wire.ModelConfidenceBps,
		ExtractionAgent:        extractionAgent,
		IntakeID:               intakeID,
		VerifiedAt:             verifiedAt,
		VerifiedByEntityID:     verifiedByEntityID,
		VerificationNote:       verificationNote,
		SupersededByEvidenceID: supersededBy,
		RelatedRevisions:       relatedRevs,
		EvidenceDigest:         evidenceDigest,
		Notes:                  notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*e = canon
	return nil
}

// Validate checks EvidenceRef/v1 pure-domain invariants without mutating e.
func (e EvidenceRef) Validate() error {
	_, err := e.Canonical()
	return err
}

// ValidateStored enforces all pure-domain EvidenceRef invariants plus the
// stored-record requirements that canonicalValue, evidenceDigest, and
// documentSha256 (when documentRefId is set) are populated and exact.
func (e EvidenceRef) ValidateStored() error {
	canon, err := e.Canonical()
	if err != nil {
		return err
	}
	if e.CanonicalValue == "" {
		return contractjson.At("canonicalValue", errors.New("canonicalValue is required on stored EvidenceRef"))
	}
	if canon.DocumentRefID != "" && canon.DocumentSHA256 == "" {
		return contractjson.At("documentSha256", errors.New("documentSha256 is required on stored document-backed EvidenceRef"))
	}
	if e.EvidenceDigest == "" {
		return contractjson.At("evidenceDigest", errors.New("evidenceDigest is required on stored EvidenceRef"))
	}
	wantDigest, err := ComputeEvidenceDigest(canon)
	if err != nil {
		return err
	}
	if e.EvidenceDigest != wantDigest {
		return contractjson.At("evidenceDigest", errors.New("evidenceDigest does not match canonical digest"))
	}
	return nil
}

// Canonical validates e and returns a deep-cloned, canonically normalized copy
// with CanonicalValue populated, RelatedRevisions sorted, and EvidenceDigest
// populated whenever DocumentRefID is empty or DocumentSHA256 is set.
func (e EvidenceRef) Canonical() (EvidenceRef, error) {
	if err := ValidateEvidenceID(e.ID); err != nil {
		return EvidenceRef{}, contractjson.At("id", err)
	}
	canonTarget, err := ParseEvidenceTargetRef(string(e.TargetRef))
	if err != nil {
		return EvidenceRef{}, contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(e.FieldPath); err != nil {
		return EvidenceRef{}, contractjson.At("fieldPath", err)
	}
	canonVal, err := e.Value.Canonical()
	if err != nil {
		return EvidenceRef{}, contractjson.At("value", err)
	}
	wantCanonicalValue, err := canonVal.CanonicalValue()
	if err != nil {
		return EvidenceRef{}, contractjson.At("value", err)
	}
	if e.CanonicalValue != "" && e.CanonicalValue != wantCanonicalValue {
		return EvidenceRef{}, contractjson.At("canonicalValue", fmt.Errorf("canonicalValue %q does not match value encoding %q", e.CanonicalValue, wantCanonicalValue))
	}

	if e.DocumentRefID != "" {
		if err := ValidateDocumentID(e.DocumentRefID); err != nil {
			return EvidenceRef{}, contractjson.At("documentRefId", err)
		}
		if err := ValidateNoCredentialMaterial("documentRefId", e.DocumentRefID); err != nil {
			return EvidenceRef{}, err
		}
	}
	if e.DocumentSHA256 != "" {
		if e.DocumentRefID == "" {
			return EvidenceRef{}, contractjson.At("documentSha256", errors.New("documentSha256 requires documentRefId"))
		}
		if err := ValidateDocumentSHA256(e.DocumentSHA256); err != nil {
			return EvidenceRef{}, contractjson.At("documentSha256", err)
		}
	}

	if e.DataSourceID != "" {
		if err := ValidateDataSourceID(e.DataSourceID); err != nil {
			return EvidenceRef{}, contractjson.At("dataSourceId", err)
		}
		if !e.DataSourceDomain.IsValid() {
			return EvidenceRef{}, contractjson.At("dataSourceDomain", errors.New("dataSourceDomain is required and must be a valid A1 domain when dataSourceId is set"))
		}
	} else {
		if e.DataSourceDomain != "" {
			return EvidenceRef{}, contractjson.At("dataSourceDomain", errors.New("dataSourceDomain requires dataSourceId"))
		}
		if e.SourceRecordID != "" {
			return EvidenceRef{}, contractjson.At("sourceRecordId", errors.New("sourceRecordId requires dataSourceId"))
		}
	}
	if e.SourceRecordID != "" {
		if err := validateExternalRecordID(e.SourceRecordID, EvidenceMaxSourceRecordIDBytes); err != nil {
			return EvidenceRef{}, contractjson.At("sourceRecordId", err)
		}
		if err := ValidateNoCredentialMaterial("sourceRecordId", e.SourceRecordID); err != nil {
			return EvidenceRef{}, err
		}
	}

	if !e.ExtractionMethod.IsValid() {
		return EvidenceRef{}, contractjson.At("extractionMethod", errors.New("extractionMethod must be a valid C11 extraction method"))
	}
	if e.DocumentRefID == "" && e.DataSourceID == "" &&
		e.ExtractionMethod != EvidenceMethodManualEntry &&
		e.ExtractionMethod != EvidenceMethodDerivedCalculation {
		return EvidenceRef{}, contractjson.Invalid(errors.New("evidenceRef requires documentRefId, dataSourceId, or manual_entry/derived_calculation extractionMethod"))
	}

	var canonLocator *EvidenceLocator
	if e.Locator != nil {
		loc, err := e.Locator.Canonical()
		if err != nil {
			return EvidenceRef{}, contractjson.At("locator", err)
		}
		canonLocator = &loc
	} else if e.DocumentRefID != "" && e.ExtractionMethod.RequiresLocatorWithDocument() {
		return EvidenceRef{}, contractjson.At("locator", fmt.Errorf("locator is required for document-backed %s evidence", e.ExtractionMethod))
	}

	if err := validateDocumentCivilDate(e.EffectiveDate); err != nil {
		return EvidenceRef{}, contractjson.At("effectiveDate", err)
	}
	if _, err := ValidateDocumentUTCInstant(e.ObservedAt); err != nil {
		return EvidenceRef{}, contractjson.At("observedAt", err)
	}

	if !e.QualityState.IsValid() {
		return EvidenceRef{}, contractjson.At("qualityState", errors.New("qualityState must be authoritative_observed, manual_attested, inferred, estimated, or unverified_extraction"))
	}
	if !e.VerificationStatus.IsValid() {
		return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("verificationStatus must be unverified, verified, rejected, or superseded"))
	}

	if e.AuthorityRank != nil && (*e.AuthorityRank < EvidenceMinAuthorityRank || *e.AuthorityRank > EvidenceMaxAuthorityRank) {
		return EvidenceRef{}, contractjson.At("authorityRank", fmt.Errorf("authorityRank must be between %d and %d", EvidenceMinAuthorityRank, EvidenceMaxAuthorityRank))
	}
	if e.ModelConfidenceBps != nil && (*e.ModelConfidenceBps < EvidenceMinModelConfidenceBps || *e.ModelConfidenceBps > EvidenceMaxModelConfidenceBps) {
		return EvidenceRef{}, contractjson.At("modelConfidenceBps", fmt.Errorf("modelConfidenceBps must be between %d and %d", EvidenceMinModelConfidenceBps, EvidenceMaxModelConfidenceBps))
	}

	var extractionAgent string
	if e.ExtractionAgent != "" {
		extractionAgent, err = normalizeBoundedSingleLine("extractionAgent", e.ExtractionAgent, EvidenceMaxExtractionAgentBytes)
		if err != nil {
			return EvidenceRef{}, err
		}
		if err := ValidateNoCredentialMaterial("extractionAgent", extractionAgent); err != nil {
			return EvidenceRef{}, err
		}
	}
	if e.IntakeID != "" {
		if err := ValidateExtractionIntakeID(e.IntakeID); err != nil {
			return EvidenceRef{}, contractjson.At("intakeId", err)
		}
	}
	if e.VerifiedAt != "" {
		if _, err := ValidateDocumentUTCInstant(e.VerifiedAt); err != nil {
			return EvidenceRef{}, contractjson.At("verifiedAt", err)
		}
	}
	if e.VerifiedByEntityID != "" {
		if err := ValidateDocumentID(e.VerifiedByEntityID); err != nil {
			return EvidenceRef{}, contractjson.At("verifiedByEntityId", err)
		}
		if err := ValidateNoCredentialMaterial("verifiedByEntityId", e.VerifiedByEntityID); err != nil {
			return EvidenceRef{}, err
		}
	}
	if err := validateBoundedMultilineNote("verificationNote", e.VerificationNote, EvidenceMaxNoteBytes); err != nil {
		return EvidenceRef{}, err
	}
	if err := validateBoundedMultilineNote("notes", e.Notes, EvidenceMaxNoteBytes); err != nil {
		return EvidenceRef{}, err
	}

	// Enforce qualityState <-> verificationStatus <-> extractionMethod invariants.
	if (e.VerifiedAt != "") != (e.VerifiedByEntityID != "") {
		if e.VerifiedAt == "" {
			return EvidenceRef{}, contractjson.At("verifiedAt", errors.New("verifiedAt is required when verifiedByEntityId is set"))
		}
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("verifiedByEntityId is required when verifiedAt is set"))
	}
	hasHumanVerification := e.VerifiedAt != "" && e.VerifiedByEntityID != ""
	if e.VerificationStatus == EvidenceVerificationUnverified && hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedAt", errors.New("verifiedAt and verifiedByEntityId must be omitted when verificationStatus is unverified"))
	}
	if e.VerificationStatus == EvidenceVerificationSuperseded {
		if e.SupersededByEvidenceID == "" {
			return EvidenceRef{}, contractjson.At("supersededByEvidenceId", errors.New("supersededByEvidenceId is required when verificationStatus is superseded"))
		}
		if err := ValidateEvidenceID(e.SupersededByEvidenceID); err != nil {
			return EvidenceRef{}, contractjson.At("supersededByEvidenceId", err)
		}
		if e.SupersededByEvidenceID == e.ID {
			return EvidenceRef{}, contractjson.At("supersededByEvidenceId", errors.New("supersededByEvidenceId must not reference self"))
		}
	} else if e.SupersededByEvidenceID != "" {
		return EvidenceRef{}, contractjson.At("supersededByEvidenceId", errors.New("supersededByEvidenceId is only allowed when verificationStatus is superseded"))
	}

	if e.VerificationStatus == EvidenceVerificationRejected && !hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("rejected evidence requires both verifiedByEntityId and verifiedAt"))
	}
	if e.QualityState == EvidenceQualityUnverifiedExtraction && e.VerificationStatus == EvidenceVerificationVerified {
		return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("unverified_extraction cannot have verificationStatus verified"))
	}
	if e.ExtractionMethod.IsAutomatedExtraction() && e.VerificationStatus == EvidenceVerificationVerified && !hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("automated extractions require explicit human verification (verifiedByEntityId and verifiedAt) to be verified"))
	}
	if e.QualityState == EvidenceQualityAuthoritativeObserved {
		if e.VerificationStatus == EvidenceVerificationUnverified {
			return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("authoritative_observed cannot have verificationStatus unverified"))
		}
		if e.DataSourceID == "" && !(e.DocumentRefID != "" && hasHumanVerification) {
			return EvidenceRef{}, contractjson.At("qualityState", errors.New("authoritative_observed requires an active dataSourceId or a documentRefId with explicit human verification"))
		}
	}
	if e.QualityState == EvidenceQualityManualAttested {
		if e.VerificationStatus == EvidenceVerificationUnverified {
			return EvidenceRef{}, contractjson.At("verificationStatus", errors.New("manual_attested cannot have verificationStatus unverified"))
		}
		if !hasHumanVerification {
			return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("manual_attested requires both verifiedByEntityId and verifiedAt"))
		}
	}
	if e.VerificationStatus == EvidenceVerificationVerified && e.DataSourceID == "" && !hasHumanVerification {
		return EvidenceRef{}, contractjson.At("verifiedByEntityId", errors.New("verified evidence without dataSourceId requires both verifiedByEntityId and verifiedAt"))
	}

	relatedRevs, err := canonicalizeEvidenceRelatedRevisions(e.RelatedRevisions)
	if err != nil {
		return EvidenceRef{}, err
	}

	out := EvidenceRef{
		ID:                     e.ID,
		TargetRef:              canonTarget,
		FieldPath:              e.FieldPath,
		Value:                  canonVal,
		CanonicalValue:         wantCanonicalValue,
		DocumentRefID:          e.DocumentRefID,
		DocumentSHA256:         e.DocumentSHA256,
		DataSourceID:           e.DataSourceID,
		DataSourceDomain:       e.DataSourceDomain,
		SourceRecordID:         e.SourceRecordID,
		Locator:                canonLocator,
		EffectiveDate:          e.EffectiveDate,
		ObservedAt:             e.ObservedAt,
		ExtractionMethod:       e.ExtractionMethod,
		QualityState:           e.QualityState,
		VerificationStatus:     e.VerificationStatus,
		AuthorityRank:          cloneIntPtr(e.AuthorityRank),
		ModelConfidenceBps:     cloneIntPtr(e.ModelConfidenceBps),
		ExtractionAgent:        extractionAgent,
		IntakeID:               e.IntakeID,
		VerifiedAt:             e.VerifiedAt,
		VerifiedByEntityID:     e.VerifiedByEntityID,
		VerificationNote:       e.VerificationNote,
		SupersededByEvidenceID: e.SupersededByEvidenceID,
		RelatedRevisions:       relatedRevs,
		EvidenceDigest:         e.EvidenceDigest,
		Notes:                  e.Notes,
	}

	if out.EvidenceDigest != "" && !isLowerHex64(out.EvidenceDigest) {
		return EvidenceRef{}, contractjson.At("evidenceDigest", errors.New("evidenceDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}
	if out.DocumentRefID == "" || out.DocumentSHA256 != "" {
		wantDigest, err := ComputeEvidenceDigest(out)
		if err != nil {
			return EvidenceRef{}, err
		}
		if out.EvidenceDigest != "" && out.EvidenceDigest != wantDigest {
			return EvidenceRef{}, contractjson.At("evidenceDigest", errors.New("evidenceDigest does not match canonical digest"))
		}
		out.EvidenceDigest = wantDigest
	} else if out.EvidenceDigest != "" {
		return EvidenceRef{}, contractjson.At("documentSha256", errors.New("documentSha256 is required when evidenceDigest is pre-supplied for document-backed evidence"))
	}

	return out, nil
}

// ComputeEvidenceDigest computes the deterministic 64-character lowercase hex
// SHA-256 digest over canonical (targetRef, fieldPath, canonicalValue,
// documentRefId, documentSha256, dataSourceId, sourceRecordId, locator,
// effectiveDate, observedAt, extractionMethod). Advisory modelConfidenceBps,
// verification lifecycle fields, and notes are intentionally excluded so
// verification/replay preserves an identical tamper-evident digest.
func ComputeEvidenceDigest(e EvidenceRef) (string, error) {
	canonTarget, err := ParseEvidenceTargetRef(string(e.TargetRef))
	if err != nil {
		return "", contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(e.FieldPath); err != nil {
		return "", contractjson.At("fieldPath", err)
	}
	canonValue, err := e.Value.CanonicalValue()
	if err != nil {
		return "", contractjson.At("value", err)
	}
	if err := validateDocumentCivilDate(e.EffectiveDate); err != nil {
		return "", contractjson.At("effectiveDate", err)
	}
	obsTime, err := ValidateDocumentUTCInstant(e.ObservedAt)
	if err != nil {
		return "", contractjson.At("observedAt", err)
	}
	if !e.ExtractionMethod.IsValid() {
		return "", contractjson.At("extractionMethod", errors.New("extractionMethod must be valid"))
	}
	var canonLocator *EvidenceLocator
	if e.Locator != nil {
		loc, err := e.Locator.Canonical()
		if err != nil {
			return "", contractjson.At("locator", err)
		}
		canonLocator = &loc
	}

	h := sha256.New()
	writeDigestPart(h, "domain", evidenceRefDigestDomain)
	writeDigestPart(h, "targetRef", string(canonTarget))
	writeDigestPart(h, "fieldPath", e.FieldPath)
	writeDigestPart(h, "canonicalValue", canonValue)
	writeDigestPart(h, "documentRefId", e.DocumentRefID)
	writeDigestPart(h, "documentSha256", e.DocumentSHA256)
	writeDigestPart(h, "dataSourceId", e.DataSourceID)
	writeDigestPart(h, "sourceRecordId", e.SourceRecordID)
	writeLocatorDigestParts(h, canonLocator)
	writeDigestPart(h, "effectiveDate", e.EffectiveDate)
	writeDigestPart(h, "observedAt", obsTime.UTC().Format(time.RFC3339Nano))
	writeDigestPart(h, "extractionMethod", string(e.ExtractionMethod))
	return hex.EncodeToString(h.Sum(nil)), nil
}

func writeDigestPart(h interface{ Write([]byte) (int, error) }, label, val string) {
	fmt.Fprintf(h, "%s:%d:%s\x00", label, len(val), val)
}

func writeLocatorDigestParts(h interface{ Write([]byte) (int, error) }, loc *EvidenceLocator) {
	if loc == nil {
		writeDigestPart(h, "locator", "none")
		return
	}
	writeDigestPart(h, "locator", "set")
	if loc.PageStart != nil {
		writeDigestPart(h, "pageStart", strconv.Itoa(*loc.PageStart))
	} else {
		writeDigestPart(h, "pageStart", "")
	}
	if loc.PageEnd != nil {
		writeDigestPart(h, "pageEnd", strconv.Itoa(*loc.PageEnd))
	} else {
		writeDigestPart(h, "pageEnd", "")
	}
	writeDigestPart(h, "section", loc.Section)
	writeDigestPart(h, "lineOrBox", loc.LineOrBox)
	writeDigestPart(h, "anchorLabel", loc.AnchorLabel)
	writeDigestPart(h, "characterSpan", loc.CharacterSpan)
}

// canonicalJSONBytes parses raw JSON using json.Number and re-encodes it with
// recursively sorted object keys so digest computation is invariant to JSON
// object key order.
func canonicalJSONBytes(raw json.RawMessage) ([]byte, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	val, err := contractjson.ReadValue(dec)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := writeCanonicalJSONValue(&buf, val); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func writeCanonicalJSONValue(buf *bytes.Buffer, v any) error {
	switch tv := v.(type) {
	case nil:
		buf.WriteString("null")
	case bool:
		if tv {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case json.Number:
		buf.WriteString(tv.String())
	case string:
		b, err := json.Marshal(tv)
		if err != nil {
			return err
		}
		buf.Write(b)
	case []any:
		buf.WriteByte('[')
		for i, elem := range tv {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeCanonicalJSONValue(buf, elem); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case map[string]any:
		keys := make([]string, 0, len(tv))
		for k := range tv {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			if err := writeCanonicalJSONValue(buf, tv[k]); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		b, err := json.Marshal(tv)
		if err != nil {
			return err
		}
		buf.Write(b)
	}
	return nil
}

// ExtractedFieldFact represents one field-level fact submitted inside
// IntakeDocumentExtractionRequest.
type ExtractedFieldFact struct {
	TargetRef          EvidenceTargetRef `json:"targetRef"`
	FieldPath          string            `json:"fieldPath"`
	Value              EvidenceValue     `json:"value"`
	EffectiveDate      string            `json:"effectiveDate"`
	Locator            EvidenceLocator   `json:"locator"`
	ModelConfidenceBps *int              `json:"modelConfidenceBps,omitempty"`
	Notes              string            `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes ExtractedFieldFact.
func (f *ExtractedFieldFact) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef          EvidenceTargetRef `json:"targetRef"`
		FieldPath          string            `json:"fieldPath"`
		Value              EvidenceValue     `json:"value"`
		EffectiveDate      string            `json:"effectiveDate"`
		Locator            EvidenceLocator   `json:"locator"`
		ModelConfidenceBps *int              `json:"modelConfidenceBps,omitempty"`
		Notes              *string           `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
	if err != nil {
		return err
	}
	decoded := ExtractedFieldFact{
		TargetRef:          wire.TargetRef,
		FieldPath:          wire.FieldPath,
		Value:              wire.Value,
		EffectiveDate:      wire.EffectiveDate,
		Locator:            wire.Locator,
		ModelConfidenceBps: wire.ModelConfidenceBps,
		Notes:              notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*f = canon
	return nil
}

// Validate checks ExtractedFieldFact invariants without mutating f.
func (f ExtractedFieldFact) Validate() error {
	_, err := f.Canonical()
	return err
}

// Canonical validates f and returns a deep-cloned normalized copy.
func (f ExtractedFieldFact) Canonical() (ExtractedFieldFact, error) {
	canonTarget, err := ParseEvidenceTargetRef(string(f.TargetRef))
	if err != nil {
		return ExtractedFieldFact{}, contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(f.FieldPath); err != nil {
		return ExtractedFieldFact{}, contractjson.At("fieldPath", err)
	}
	canonVal, err := f.Value.Canonical()
	if err != nil {
		return ExtractedFieldFact{}, contractjson.At("value", err)
	}
	if err := validateDocumentCivilDate(f.EffectiveDate); err != nil {
		return ExtractedFieldFact{}, contractjson.At("effectiveDate", err)
	}
	canonLoc, err := f.Locator.Canonical()
	if err != nil {
		return ExtractedFieldFact{}, contractjson.At("locator", err)
	}
	if f.ModelConfidenceBps != nil && (*f.ModelConfidenceBps < EvidenceMinModelConfidenceBps || *f.ModelConfidenceBps > EvidenceMaxModelConfidenceBps) {
		return ExtractedFieldFact{}, contractjson.At("modelConfidenceBps", fmt.Errorf("modelConfidenceBps must be between %d and %d", EvidenceMinModelConfidenceBps, EvidenceMaxModelConfidenceBps))
	}
	if err := validateBoundedMultilineNote("notes", f.Notes, EvidenceMaxNoteBytes); err != nil {
		return ExtractedFieldFact{}, err
	}
	return ExtractedFieldFact{
		TargetRef:          canonTarget,
		FieldPath:          f.FieldPath,
		Value:              canonVal,
		EffectiveDate:      f.EffectiveDate,
		Locator:            canonLoc,
		ModelConfidenceBps: cloneIntPtr(f.ModelConfidenceBps),
		Notes:              f.Notes,
	}, nil
}

// ExtractionStagedProposal describes an optional C6 ChangeProposal staged by
// IntakeDocumentExtraction for C1-C5 household targets without mutating
// canonical records prior to explicit human commit.
type ExtractionStagedProposal struct {
	ID            string                    `json:"id"`
	Title         string                    `json:"title"`
	Summary       string                    `json:"summary,omitempty"`
	ProposedBy    string                    `json:"proposedBy"`
	EffectiveAt   string                    `json:"effectiveAt"`
	Operations    []ChangeProposalOperation `json:"operations"`
	ActorEntityID string                    `json:"actorEntityId,omitempty"`
}

// UnmarshalJSON strictly decodes ExtractionStagedProposal.
func (p *ExtractionStagedProposal) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID            string          `json:"id"`
		Title         string          `json:"title"`
		Summary       *string         `json:"summary,omitempty"`
		ProposedBy    string          `json:"proposedBy"`
		EffectiveAt   string          `json:"effectiveAt"`
		Operations    json.RawMessage `json:"operations"`
		ActorEntityID *string         `json:"actorEntityId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	summary, err := decodeOptionalNonblankString("summary", wire.Summary)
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
	decoded := ExtractionStagedProposal{
		ID:            wire.ID,
		Title:         wire.Title,
		Summary:       summary,
		ProposedBy:    wire.ProposedBy,
		EffectiveAt:   wire.EffectiveAt,
		Operations:    ops,
		ActorEntityID: actorID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*p = canon
	return nil
}

// Validate checks ExtractionStagedProposal invariants without mutating p.
func (p ExtractionStagedProposal) Validate() error {
	_, err := p.Canonical()
	return err
}

// Canonical validates p and returns a deep-cloned normalized copy.
func (p ExtractionStagedProposal) Canonical() (ExtractionStagedProposal, error) {
	if err := ValidateChangeProposalID(p.ID); err != nil {
		return ExtractionStagedProposal{}, contractjson.At("id", err)
	}
	if err := ValidateNoCredentialMaterial("id", p.ID); err != nil {
		return ExtractionStagedProposal{}, err
	}
	title, err := validateDecisionTextField("title", p.Title, true, ChangeProposalMaxTitleBytes)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := ValidateNoCredentialMaterial("title", title); err != nil {
		return ExtractionStagedProposal{}, err
	}
	summary, err := validateDecisionTextField("summary", p.Summary, false, ChangeProposalMaxSummaryBytes)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := ValidateNoCredentialMaterial("summary", summary); err != nil {
		return ExtractionStagedProposal{}, err
	}
	proposedBy, err := validateDecisionTextField("proposedBy", p.ProposedBy, true, ChangeProposalMaxProposedByBytes)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := ValidateNoCredentialMaterial("proposedBy", proposedBy); err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := validateDocumentCivilDate(p.EffectiveAt); err != nil {
		return ExtractionStagedProposal{}, contractjson.At("effectiveAt", err)
	}
	ops, err := canonicalizeChangeProposalOperations(p.Operations)
	if err != nil {
		return ExtractionStagedProposal{}, err
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", p.ActorEntityID); err != nil {
		return ExtractionStagedProposal{}, err
	}
	return ExtractionStagedProposal{
		ID:            p.ID,
		Title:         title,
		Summary:       summary,
		ProposedBy:    proposedBy,
		EffectiveAt:   p.EffectiveAt,
		Operations:    ops,
		ActorEntityID: p.ActorEntityID,
	}, nil
}

// ToStageRequest converts p into a canonical C6 StageChangeProposalRequest
// linked to documentRefID.
func (p ExtractionStagedProposal) ToStageRequest(documentRefID string) StageChangeProposalRequest {
	return StageChangeProposalRequest{
		ID:                  p.ID,
		Title:               p.Title,
		Summary:             p.Summary,
		SourceDocumentRefID: documentRefID,
		ProposedBy:          p.ProposedBy,
		EffectiveAt:         p.EffectiveAt,
		Operations:          slices.Clone(p.Operations),
		ActorEntityID:       p.ActorEntityID,
	}
}

// ExtractionIntake is the v1 C0 persisted payload under v1/extractionintake
// and v1/extractionintakerev recording one document extraction intake batch.
type ExtractionIntake struct {
	ID                   string                    `json:"id"`
	DocumentRefID        string                    `json:"documentRefId"`
	DocumentSHA256       string                    `json:"documentSha256"`
	DocumentProfile      ExtractionDocumentProfile `json:"documentProfile"`
	DataSourceID         string                    `json:"dataSourceId,omitempty"`
	ExtractionMethod     EvidenceExtractionMethod  `json:"extractionMethod"`
	ExtractionAgent      string                    `json:"extractionAgent"`
	Completeness         IntakeCompleteness        `json:"completeness"`
	ContentDigest        string                    `json:"contentDigest"`
	ExtractedEvidenceIDs []string                  `json:"extractedEvidenceIds"`
	UnextractedFields    []string                  `json:"unextractedFields,omitempty"`
	StagedProposalID     string                    `json:"stagedProposalId,omitempty"`
	ConflictCount        int                       `json:"conflictCount"`
	Warnings             []string                  `json:"warnings,omitempty"`
	ObservedAt           string                    `json:"observedAt"`
	Notes                string                    `json:"notes,omitempty"`
}

// UnmarshalJSON strictly decodes ExtractionIntake.
func (i *ExtractionIntake) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                   string                    `json:"id"`
		DocumentRefID        string                    `json:"documentRefId"`
		DocumentSHA256       string                    `json:"documentSha256"`
		DocumentProfile      ExtractionDocumentProfile `json:"documentProfile"`
		DataSourceID         *string                   `json:"dataSourceId,omitempty"`
		ExtractionMethod     EvidenceExtractionMethod  `json:"extractionMethod"`
		ExtractionAgent      string                    `json:"extractionAgent"`
		Completeness         IntakeCompleteness        `json:"completeness"`
		ContentDigest        string                    `json:"contentDigest"`
		ExtractedEvidenceIDs json.RawMessage           `json:"extractedEvidenceIds"`
		UnextractedFields    json.RawMessage           `json:"unextractedFields,omitempty"`
		StagedProposalID     *string                   `json:"stagedProposalId,omitempty"`
		ConflictCount        int                       `json:"conflictCount"`
		Warnings             json.RawMessage           `json:"warnings,omitempty"`
		ObservedAt           string                    `json:"observedAt"`
		Notes                *string                   `json:"notes,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	evIDs, err := decodeStrictStringSlice(wire.ExtractedEvidenceIDs)
	if err != nil {
		return contractjson.At("extractedEvidenceIds", err)
	}
	unextracted, err := decodeStrictStringSlice(wire.UnextractedFields)
	if err != nil {
		return contractjson.At("unextractedFields", err)
	}
	stagedProposalID, err := decodeOptionalNonblankString("stagedProposalId", wire.StagedProposalID)
	if err != nil {
		return err
	}
	warnings, err := decodeStrictStringSlice(wire.Warnings)
	if err != nil {
		return contractjson.At("warnings", err)
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
	if err != nil {
		return err
	}
	decoded := ExtractionIntake{
		ID:                   wire.ID,
		DocumentRefID:        wire.DocumentRefID,
		DocumentSHA256:       wire.DocumentSHA256,
		DocumentProfile:      wire.DocumentProfile,
		DataSourceID:         dataSourceID,
		ExtractionMethod:     wire.ExtractionMethod,
		ExtractionAgent:      wire.ExtractionAgent,
		Completeness:         wire.Completeness,
		ContentDigest:        wire.ContentDigest,
		ExtractedEvidenceIDs: evIDs,
		UnextractedFields:    unextracted,
		StagedProposalID:     stagedProposalID,
		ConflictCount:        wire.ConflictCount,
		Warnings:             warnings,
		ObservedAt:           wire.ObservedAt,
		Notes:                notes,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*i = canon
	return nil
}

// Validate checks ExtractionIntake invariants without mutating i.
func (i ExtractionIntake) Validate() error {
	_, err := i.Canonical()
	return err
}

// Canonical validates i and returns a deep-cloned normalized copy with sorted
// unique ExtractedEvidenceIDs and UnextractedFields.
func (i ExtractionIntake) Canonical() (ExtractionIntake, error) {
	if err := ValidateExtractionIntakeID(i.ID); err != nil {
		return ExtractionIntake{}, contractjson.At("id", err)
	}
	if err := ValidateDocumentID(i.DocumentRefID); err != nil {
		return ExtractionIntake{}, contractjson.At("documentRefId", err)
	}
	if err := ValidateNoCredentialMaterial("documentRefId", i.DocumentRefID); err != nil {
		return ExtractionIntake{}, err
	}
	if err := ValidateDocumentSHA256(i.DocumentSHA256); err != nil {
		return ExtractionIntake{}, contractjson.At("documentSha256", err)
	}
	if !i.DocumentProfile.IsValid() {
		return ExtractionIntake{}, contractjson.At("documentProfile", errors.New("documentProfile must be one of the 8 supported C11 document profiles"))
	}
	if i.DataSourceID != "" {
		if err := ValidateDataSourceID(i.DataSourceID); err != nil {
			return ExtractionIntake{}, contractjson.At("dataSourceId", err)
		}
	}
	if !i.ExtractionMethod.AllowsIntake() {
		return ExtractionIntake{}, contractjson.At("extractionMethod", errors.New("extractionMethod must be structured_parser, ocr_extraction, llm_extraction, hybrid_extraction, or manual_entry"))
	}
	agent, err := normalizeBoundedSingleLine("extractionAgent", i.ExtractionAgent, EvidenceMaxExtractionAgentBytes)
	if err != nil {
		return ExtractionIntake{}, err
	}
	if err := ValidateNoCredentialMaterial("extractionAgent", agent); err != nil {
		return ExtractionIntake{}, err
	}
	if !i.Completeness.IsValid() {
		return ExtractionIntake{}, contractjson.At("completeness", errors.New("completeness must be partial or complete"))
	}
	if !isLowerHex64(i.ContentDigest) {
		return ExtractionIntake{}, contractjson.At("contentDigest", errors.New("contentDigest must be a 64-character lowercase hexadecimal SHA-256 digest"))
	}
	if len(i.ExtractedEvidenceIDs) < ExtractionIntakeMinFacts {
		return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", errors.New("extractedEvidenceIds must contain at least 1 evidence ID"))
	}
	if len(i.ExtractedEvidenceIDs) > ExtractionIntakeMaxFacts {
		return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", fmt.Errorf("extractedEvidenceIds exceeds maximum of %d entries", ExtractionIntakeMaxFacts))
	}
	seenIDs := make(map[string]struct{}, len(i.ExtractedEvidenceIDs))
	evIDs := make([]string, 0, len(i.ExtractedEvidenceIDs))
	for idx, id := range i.ExtractedEvidenceIDs {
		if err := ValidateEvidenceID(id); err != nil {
			return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", contractjson.At(strconv.Itoa(idx), err))
		}
		if _, dup := seenIDs[id]; dup {
			return ExtractionIntake{}, contractjson.At("extractedEvidenceIds", contractjson.At(strconv.Itoa(idx), fmt.Errorf("duplicate evidence ID %q", id)))
		}
		seenIDs[id] = struct{}{}
		evIDs = append(evIDs, id)
	}
	slices.Sort(evIDs)

	unextracted, err := canonicalizeEvidenceFieldPaths("unextractedFields", i.UnextractedFields, ExtractionIntakeMaxUnextracted)
	if err != nil {
		return ExtractionIntake{}, err
	}
	if i.StagedProposalID != "" {
		if err := ValidateChangeProposalID(i.StagedProposalID); err != nil {
			return ExtractionIntake{}, contractjson.At("stagedProposalId", err)
		}
		if err := ValidateNoCredentialMaterial("stagedProposalId", i.StagedProposalID); err != nil {
			return ExtractionIntake{}, err
		}
	}
	if i.ConflictCount < 0 {
		return ExtractionIntake{}, contractjson.At("conflictCount", errors.New("conflictCount must be nonnegative"))
	}
	warnings, err := canonicalizeEvidenceTextSlice("warnings", i.Warnings, ExtractionIntakeMaxWarnings, ExtractionIntakeMaxWarningBytes)
	if err != nil {
		return ExtractionIntake{}, err
	}
	if _, err := ValidateDocumentUTCInstant(i.ObservedAt); err != nil {
		return ExtractionIntake{}, contractjson.At("observedAt", err)
	}
	if err := validateBoundedMultilineNote("notes", i.Notes, EvidenceMaxNoteBytes); err != nil {
		return ExtractionIntake{}, err
	}
	return ExtractionIntake{
		ID:                   i.ID,
		DocumentRefID:        i.DocumentRefID,
		DocumentSHA256:       i.DocumentSHA256,
		DocumentProfile:      i.DocumentProfile,
		DataSourceID:         i.DataSourceID,
		ExtractionMethod:     i.ExtractionMethod,
		ExtractionAgent:      agent,
		Completeness:         i.Completeness,
		ContentDigest:        i.ContentDigest,
		ExtractedEvidenceIDs: slices.Clip(evIDs),
		UnextractedFields:    unextracted,
		StagedProposalID:     i.StagedProposalID,
		ConflictCount:        i.ConflictCount,
		Warnings:             warnings,
		ObservedAt:           i.ObservedAt,
		Notes:                i.Notes,
	}, nil
}

// ComputeExtractionIntakeContentDigest computes the deterministic 64-character
// lowercase hex SHA-256 content digest for an ExtractionIntake request and its
// snapshotted DocumentRef.SHA256. The digest is invariant to fact/slice/JSON
// object key order and completely independent of advisory modelConfidenceBps.
func ComputeExtractionIntakeContentDigest(req IntakeDocumentExtractionRequest, documentSHA256 string) (string, error) {
	canon, err := req.Canonical()
	if err != nil {
		return "", err
	}
	if err := ValidateDocumentSHA256(documentSHA256); err != nil {
		return "", contractjson.At("documentSha256", err)
	}
	obsTime, err := ValidateDocumentUTCInstant(canon.ObservedAt)
	if err != nil {
		return "", contractjson.At("observedAt", err)
	}

	type digestFact struct {
		targetRef      string
		fieldPath      string
		effectiveDate  string
		canonicalValue string
		locator        EvidenceLocator
		notes          string
	}
	facts := make([]digestFact, 0, len(canon.Facts))
	for i, f := range canon.Facts {
		cv, err := f.Value.CanonicalValue()
		if err != nil {
			return "", contractjson.At("facts", contractjson.At(strconv.Itoa(i), contractjson.At("value", err)))
		}
		facts = append(facts, digestFact{
			targetRef:      string(f.TargetRef),
			fieldPath:      f.FieldPath,
			effectiveDate:  f.EffectiveDate,
			canonicalValue: cv,
			locator:        f.Locator,
			notes:          strings.TrimSpace(f.Notes),
		})
	}
	slices.SortFunc(facts, func(a, b digestFact) int {
		if c := strings.Compare(a.targetRef, b.targetRef); c != 0 {
			return c
		}
		if c := strings.Compare(a.fieldPath, b.fieldPath); c != 0 {
			return c
		}
		if c := strings.Compare(a.effectiveDate, b.effectiveDate); c != 0 {
			return c
		}
		if c := strings.Compare(a.canonicalValue, b.canonicalValue); c != 0 {
			return c
		}
		if c := compareEvidenceLocator(a.locator, b.locator); c != 0 {
			return c
		}
		return strings.Compare(a.notes, b.notes)
	})

	h := sha256.New()
	writeDigestPart(h, "domain", extractionIntakeDigestDomain)
	writeDigestPart(h, "documentRefId", canon.DocumentRefID)
	writeDigestPart(h, "documentSha256", documentSHA256)
	writeDigestPart(h, "documentProfile", string(canon.DocumentProfile))
	writeDigestPart(h, "dataSourceId", canon.DataSourceID)
	writeDigestPart(h, "extractionMethod", string(canon.ExtractionMethod))
	writeDigestPart(h, "extractionAgent", canon.ExtractionAgent)
	writeDigestPart(h, "completeness", string(canon.Completeness))
	writeDigestPart(h, "observedAt", obsTime.UTC().Format(time.RFC3339Nano))
	writeDigestPart(h, "notes", strings.TrimSpace(canon.Notes))

	writeDigestPart(h, "factCount", strconv.Itoa(len(facts)))
	for _, f := range facts {
		writeDigestPart(h, "fact.targetRef", f.targetRef)
		writeDigestPart(h, "fact.fieldPath", f.fieldPath)
		writeDigestPart(h, "fact.effectiveDate", f.effectiveDate)
		writeDigestPart(h, "fact.canonicalValue", f.canonicalValue)
		loc := f.locator
		writeLocatorDigestParts(h, &loc)
		writeDigestPart(h, "fact.notes", f.notes)
	}

	writeDigestPart(h, "unextractedCount", strconv.Itoa(len(canon.UnextractedFields)))
	for _, fp := range canon.UnextractedFields {
		writeDigestPart(h, "unextracted", fp)
	}

	if canon.ProposedChanges == nil {
		writeDigestPart(h, "proposedChanges", "none")
	} else {
		p := canon.ProposedChanges
		writeDigestPart(h, "proposedChanges", "set")
		writeDigestPart(h, "proposal.id", p.ID)
		writeDigestPart(h, "proposal.title", p.Title)
		writeDigestPart(h, "proposal.summary", p.Summary)
		writeDigestPart(h, "proposal.proposedBy", p.ProposedBy)
		writeDigestPart(h, "proposal.effectiveAt", p.EffectiveAt)
		writeDigestPart(h, "proposal.actorEntityId", p.ActorEntityID)
		writeDigestPart(h, "proposal.opCount", strconv.Itoa(len(p.Operations)))
		for i, op := range p.Operations {
			writeDigestPart(h, "proposal.op", op.Op)
			writeDigestPart(h, "proposal.targetDomain", op.TargetRef.Domain)
			writeDigestPart(h, "proposal.targetKeys", strconv.Itoa(len(op.TargetRef.KeyParts)))
			for _, kp := range op.TargetRef.KeyParts {
				writeDigestPart(h, "proposal.targetKey", kp)
			}
			writeDigestPart(h, "proposal.expectedRevision", op.ExpectedRevision.String())
			writeDigestPart(h, "proposal.opEffectiveAt", op.EffectiveAt)
			if len(op.Payload) > 0 {
				canonPayload, err := canonicalJSONBytes(op.Payload)
				if err != nil {
					return "", contractjson.At("proposedChanges", contractjson.At("operations", contractjson.At(strconv.Itoa(i), contractjson.At("payload", err))))
				}
				writeDigestPart(h, "proposal.payload", string(canonPayload))
			} else {
				writeDigestPart(h, "proposal.payload", "")
			}
		}
	}

	return hex.EncodeToString(h.Sum(nil)), nil
}

func compareIntPtr(a, b *int) int {
	switch {
	case a == nil && b == nil:
		return 0
	case a == nil:
		return -1
	case b == nil:
		return 1
	default:
		return cmp.Compare(*a, *b)
	}
}

func compareEvidenceLocator(a, b EvidenceLocator) int {
	if c := compareIntPtr(a.PageStart, b.PageStart); c != 0 {
		return c
	}
	if c := compareIntPtr(a.PageEnd, b.PageEnd); c != 0 {
		return c
	}
	if c := strings.Compare(a.Section, b.Section); c != 0 {
		return c
	}
	if c := strings.Compare(a.LineOrBox, b.LineOrBox); c != 0 {
		return c
	}
	if c := strings.Compare(a.AnchorLabel, b.AnchorLabel); c != 0 {
		return c
	}
	return strings.Compare(a.CharacterSpan, b.CharacterSpan)
}

// --- 11 C11 Operation Request & Result Types ---

// 1. save-evidence-ref

// SaveEvidenceRefRequest creates (expectedRevision omitted) or updates
// (expectedRevision set) a versioned C11 EvidenceRef.
type SaveEvidenceRefRequest struct {
	Payload          EvidenceRef `json:"payload"`
	EffectiveAt      string      `json:"effectiveAt"`
	ExpectedRevision Revision    `json:"expectedRevision,omitempty"`
	ActorEntityID    string      `json:"actorEntityId,omitempty"`
	SourceDocID      string      `json:"sourceDocId,omitempty"`
	ProposalID       string      `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes SaveEvidenceRefRequest.
func (r *SaveEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Payload          EvidenceRef `json:"payload"`
		EffectiveAt      string      `json:"effectiveAt"`
		ExpectedRevision *Revision   `json:"expectedRevision,omitempty"`
		ActorEntityID    *string     `json:"actorEntityId,omitempty"`
		SourceDocID      *string     `json:"sourceDocId,omitempty"`
		ProposalID       *string     `json:"proposalId,omitempty"`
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
	decoded := SaveEvidenceRefRequest{
		Payload:          wire.Payload,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: expectedRev,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks SaveEvidenceRefRequest invariants without mutating r.
func (r SaveEvidenceRefRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Payload canonicalized.
func (r SaveEvidenceRefRequest) Canonical() (SaveEvidenceRefRequest, error) {
	payload, err := r.Payload.Canonical()
	if err != nil {
		return SaveEvidenceRefRequest{}, contractjson.At("payload", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return SaveEvidenceRefRequest{}, contractjson.At("effectiveAt", err)
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return SaveEvidenceRefRequest{}, contractjson.At("expectedRevision", contractjson.Invalid(err))
		}
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return SaveEvidenceRefRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return SaveEvidenceRefRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return SaveEvidenceRefRequest{}, err
	}
	out := r
	out.Payload = payload
	return out, nil
}

// 2. get-evidence-ref

// GetEvidenceRefRequest fetches an EvidenceRef envelope by ID, optionally
// evaluated bi-temporally as of civil date AsOf.
type GetEvidenceRefRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetEvidenceRefRequest.
func (r *GetEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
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
	decoded := GetEvidenceRefRequest{ID: wire.ID, AsOf: asOf}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks GetEvidenceRefRequest invariants.
func (r GetEvidenceRefRequest) Validate() error {
	if err := ValidateEvidenceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// 3. list-evidence-refs

// ListEvidenceRefsRequest lists EvidenceRef envelopes filtered conjunctively
// by optional target, field path, document, data source, intake, quality state,
// verification status, and bi-temporal asOf date.
type ListEvidenceRefsRequest struct {
	TargetRef          EvidenceTargetRef          `json:"targetRef,omitempty"`
	FieldPath          string                     `json:"fieldPath,omitempty"`
	DocumentRefID      string                     `json:"documentRefId,omitempty"`
	DataSourceID       string                     `json:"dataSourceId,omitempty"`
	IntakeID           string                     `json:"intakeId,omitempty"`
	QualityState       EvidenceQualityState       `json:"qualityState,omitempty"`
	VerificationStatus EvidenceVerificationStatus `json:"verificationStatus,omitempty"`
	AsOf               string                     `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListEvidenceRefsRequest.
func (r *ListEvidenceRefsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef          *EvidenceTargetRef          `json:"targetRef,omitempty"`
		FieldPath          *string                     `json:"fieldPath,omitempty"`
		DocumentRefID      *string                     `json:"documentRefId,omitempty"`
		DataSourceID       *string                     `json:"dataSourceId,omitempty"`
		IntakeID           *string                     `json:"intakeId,omitempty"`
		QualityState       *EvidenceQualityState       `json:"qualityState,omitempty"`
		VerificationStatus *EvidenceVerificationStatus `json:"verificationStatus,omitempty"`
		AsOf               *string                     `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var targetRef EvidenceTargetRef
	if wire.TargetRef != nil {
		targetRef = *wire.TargetRef
	}
	fieldPath, err := decodeOptionalNonblankString("fieldPath", wire.FieldPath)
	if err != nil {
		return err
	}
	docRefID, err := decodeOptionalNonblankString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	intakeID, err := decodeOptionalNonblankString("intakeId", wire.IntakeID)
	if err != nil {
		return err
	}
	var qualityState EvidenceQualityState
	if wire.QualityState != nil {
		if strings.TrimSpace(string(*wire.QualityState)) == "" {
			return contractjson.At("qualityState", errors.New("qualityState must be nonblank when supplied"))
		}
		qualityState = *wire.QualityState
	}
	var verStatus EvidenceVerificationStatus
	if wire.VerificationStatus != nil {
		if strings.TrimSpace(string(*wire.VerificationStatus)) == "" {
			return contractjson.At("verificationStatus", errors.New("verificationStatus must be nonblank when supplied"))
		}
		verStatus = *wire.VerificationStatus
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := ListEvidenceRefsRequest{
		TargetRef:          targetRef,
		FieldPath:          fieldPath,
		DocumentRefID:      docRefID,
		DataSourceID:       dataSourceID,
		IntakeID:           intakeID,
		QualityState:       qualityState,
		VerificationStatus: verStatus,
		AsOf:               asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ListEvidenceRefsRequest invariants.
func (r ListEvidenceRefsRequest) Validate() error {
	if !r.TargetRef.IsEmpty() {
		if _, err := ParseEvidenceTargetRef(string(r.TargetRef)); err != nil {
			return contractjson.At("targetRef", err)
		}
	}
	if r.FieldPath != "" {
		if err := ValidateEvidenceFieldPath(r.FieldPath); err != nil {
			return contractjson.At("fieldPath", err)
		}
	}
	if r.DocumentRefID != "" {
		if err := ValidateDocumentID(r.DocumentRefID); err != nil {
			return contractjson.At("documentRefId", err)
		}
		if err := ValidateNoCredentialMaterial("documentRefId", r.DocumentRefID); err != nil {
			return err
		}
	}
	if r.DataSourceID != "" {
		if err := ValidateDataSourceID(r.DataSourceID); err != nil {
			return contractjson.At("dataSourceId", err)
		}
	}
	if r.IntakeID != "" {
		if err := ValidateExtractionIntakeID(r.IntakeID); err != nil {
			return contractjson.At("intakeId", err)
		}
	}
	if r.QualityState != "" && !r.QualityState.IsValid() {
		return contractjson.At("qualityState", errors.New("qualityState must be authoritative_observed, manual_attested, inferred, estimated, or unverified_extraction"))
	}
	if r.VerificationStatus != "" && !r.VerificationStatus.IsValid() {
		return contractjson.At("verificationStatus", errors.New("verificationStatus must be unverified, verified, rejected, or superseded"))
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// 4. archive-evidence-ref

// ArchiveEvidenceRefRequest tombstones an active EvidenceRef using C0
// optimistic concurrency and optional provenance metadata.
type ArchiveEvidenceRefRequest struct {
	ID               string   `json:"id"`
	EffectiveAt      string   `json:"effectiveAt"`
	ExpectedRevision Revision `json:"expectedRevision"`
	ActorEntityID    string   `json:"actorEntityId,omitempty"`
	SourceDocID      string   `json:"sourceDocId,omitempty"`
	ProposalID       string   `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes ArchiveEvidenceRefRequest.
func (r *ArchiveEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID               string   `json:"id"`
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
	decoded := ArchiveEvidenceRefRequest{
		ID:               wire.ID,
		EffectiveAt:      wire.EffectiveAt,
		ExpectedRevision: wire.ExpectedRevision,
		ActorEntityID:    actorID,
		SourceDocID:      sourceDocID,
		ProposalID:       proposalID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ArchiveEvidenceRefRequest invariants.
func (r ArchiveEvidenceRefRequest) Validate() error {
	if err := ValidateEvidenceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
		return contractjson.At("effectiveAt", err)
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", contractjson.Invalid(err))
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

// 5. verify-evidence-ref

// VerifyEvidenceRefRequest records an explicit human verify or reject decision
// against an active EvidenceRef using optimistic concurrency.
type VerifyEvidenceRefRequest struct {
	ID                  string               `json:"id"`
	Action              VerifyEvidenceAction `json:"action"`
	VerifiedByEntityID  string               `json:"verifiedByEntityId"`
	VerifiedAt          string               `json:"verifiedAt"`
	EffectiveAt         string               `json:"effectiveAt,omitempty"`
	PromoteQualityState EvidenceQualityState `json:"promoteQualityState,omitempty"`
	VerificationNote    string               `json:"verificationNote,omitempty"`
	ExpectedRevision    Revision             `json:"expectedRevision"`
	ActorEntityID       string               `json:"actorEntityId,omitempty"`
	SourceDocID         string               `json:"sourceDocId,omitempty"`
	ProposalID          string               `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes VerifyEvidenceRefRequest.
func (r *VerifyEvidenceRefRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                  string                `json:"id"`
		Action              VerifyEvidenceAction  `json:"action"`
		VerifiedByEntityID  string                `json:"verifiedByEntityId"`
		VerifiedAt          string                `json:"verifiedAt"`
		EffectiveAt         *string               `json:"effectiveAt,omitempty"`
		PromoteQualityState *EvidenceQualityState `json:"promoteQualityState,omitempty"`
		VerificationNote    *string               `json:"verificationNote,omitempty"`
		ExpectedRevision    Revision              `json:"expectedRevision"`
		ActorEntityID       *string               `json:"actorEntityId,omitempty"`
		SourceDocID         *string               `json:"sourceDocId,omitempty"`
		ProposalID          *string               `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	var promote EvidenceQualityState
	if wire.PromoteQualityState != nil {
		if strings.TrimSpace(string(*wire.PromoteQualityState)) == "" {
			return contractjson.At("promoteQualityState", errors.New("promoteQualityState must be nonblank when supplied"))
		}
		promote = *wire.PromoteQualityState
	}
	verificationNote, err := decodeOptionalNonblankString("verificationNote", wire.VerificationNote)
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
	decoded := VerifyEvidenceRefRequest{
		ID:                  wire.ID,
		Action:              wire.Action,
		VerifiedByEntityID:  wire.VerifiedByEntityID,
		VerifiedAt:          wire.VerifiedAt,
		EffectiveAt:         effectiveAt,
		PromoteQualityState: promote,
		VerificationNote:    verificationNote,
		ExpectedRevision:    wire.ExpectedRevision,
		ActorEntityID:       actorID,
		SourceDocID:         sourceDocID,
		ProposalID:          proposalID,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks VerifyEvidenceRefRequest invariants.
func (r VerifyEvidenceRefRequest) Validate() error {
	if err := ValidateEvidenceID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if !r.Action.IsValid() {
		return contractjson.At("action", errors.New("action must be verify or reject"))
	}
	if err := ValidateDocumentID(r.VerifiedByEntityID); err != nil {
		return contractjson.At("verifiedByEntityId", err)
	}
	if err := ValidateNoCredentialMaterial("verifiedByEntityId", r.VerifiedByEntityID); err != nil {
		return err
	}
	if _, err := ValidateDocumentUTCInstant(r.VerifiedAt); err != nil {
		return contractjson.At("verifiedAt", err)
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return contractjson.At("effectiveAt", err)
		}
	}
	if r.PromoteQualityState != "" {
		if r.Action != VerifyEvidenceActionVerify {
			return contractjson.At("promoteQualityState", errors.New("promoteQualityState is only permitted when action is verify"))
		}
		if r.PromoteQualityState != EvidenceQualityAuthoritativeObserved && r.PromoteQualityState != EvidenceQualityManualAttested {
			return contractjson.At("promoteQualityState", errors.New("promoteQualityState must be authoritative_observed or manual_attested"))
		}
	}
	if err := validateBoundedMultilineNote("verificationNote", r.VerificationNote, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
		return contractjson.At("expectedRevision", contractjson.Invalid(err))
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return err
	}
	return nil
}

// 6. assess-evidence-conflicts

// AssessEvidenceConflictsRequest evaluates active evidence quality states,
// multi-source disagreements, and DocumentRef.SHA256 drift as of AsOf.
type AssessEvidenceConflictsRequest struct {
	AsOf                 string              `json:"asOf"`
	TargetRefs           []EvidenceTargetRef `json:"targetRefs,omitempty"`
	FieldPaths           []string            `json:"fieldPaths,omitempty"`
	IncludeSourceRecords *bool               `json:"includeSourceRecords,omitempty"`
	OnlyConflicts        bool                `json:"onlyConflicts,omitempty"`
}

// EffectiveIncludeSourceRecords returns true when IncludeSourceRecords is nil
// or true, matching the AC-2 default.
func (r AssessEvidenceConflictsRequest) EffectiveIncludeSourceRecords() bool {
	return r.IncludeSourceRecords == nil || *r.IncludeSourceRecords
}

// UnmarshalJSON strictly decodes AssessEvidenceConflictsRequest.
func (r *AssessEvidenceConflictsRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf                 string          `json:"asOf"`
		TargetRefs           json.RawMessage `json:"targetRefs,omitempty"`
		FieldPaths           json.RawMessage `json:"fieldPaths,omitempty"`
		IncludeSourceRecords *bool           `json:"includeSourceRecords,omitempty"`
		OnlyConflicts        bool            `json:"onlyConflicts,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	targetRefs, err := decodeStrictSlice[EvidenceTargetRef](wire.TargetRefs)
	if err != nil {
		return contractjson.At("targetRefs", err)
	}
	fieldPaths, err := decodeStrictStringSlice(wire.FieldPaths)
	if err != nil {
		return contractjson.At("fieldPaths", err)
	}
	decoded := AssessEvidenceConflictsRequest{
		AsOf:                 wire.AsOf,
		TargetRefs:           targetRefs,
		FieldPaths:           fieldPaths,
		IncludeSourceRecords: wire.IncludeSourceRecords,
		OnlyConflicts:        wire.OnlyConflicts,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks AssessEvidenceConflictsRequest invariants without mutating r.
func (r AssessEvidenceConflictsRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with TargetRefs and FieldPaths
// sorted canonically.
func (r AssessEvidenceConflictsRequest) Canonical() (AssessEvidenceConflictsRequest, error) {
	if err := validateDocumentCivilDate(r.AsOf); err != nil {
		return AssessEvidenceConflictsRequest{}, contractjson.At("asOf", err)
	}
	targetRefs, err := canonicalizeEvidenceTargetRefs("targetRefs", r.TargetRefs, EvidenceConflictMaxTargets)
	if err != nil {
		return AssessEvidenceConflictsRequest{}, err
	}
	fieldPaths, err := canonicalizeEvidenceFieldPaths("fieldPaths", r.FieldPaths, EvidenceConflictMaxFieldPaths)
	if err != nil {
		return AssessEvidenceConflictsRequest{}, err
	}
	var inc *bool
	if r.IncludeSourceRecords != nil {
		v := *r.IncludeSourceRecords
		inc = &v
	}
	return AssessEvidenceConflictsRequest{
		AsOf:                 r.AsOf,
		TargetRefs:           targetRefs,
		FieldPaths:           fieldPaths,
		IncludeSourceRecords: inc,
		OnlyConflicts:        r.OnlyConflicts,
	}, nil
}

// EvidenceFieldObservation describes one active observation (either a stored
// EvidenceRef or a read-only A1 SourceRecord.FieldProvenance projection)
// participating in a field assessment.
type EvidenceFieldObservation struct {
	EvidenceID          string                     `json:"evidenceId"`
	Revision            Revision                   `json:"revision,omitempty"`
	CanonicalValue      string                     `json:"canonicalValue"`
	Value               *EvidenceValue             `json:"value,omitempty"`
	EffectiveDate       string                     `json:"effectiveDate"`
	ObservedAt          string                     `json:"observedAt"`
	ExtractionMethod    EvidenceExtractionMethod   `json:"extractionMethod"`
	QualityState        EvidenceQualityState       `json:"qualityState"`
	VerificationStatus  EvidenceVerificationStatus `json:"verificationStatus"`
	DocumentRefID       string                     `json:"documentRefId,omitempty"`
	DataSourceID        string                     `json:"dataSourceId,omitempty"`
	DataSourceDomain    DataSourceDomain           `json:"dataSourceDomain,omitempty"`
	SourceRecordID      string                     `json:"sourceRecordId,omitempty"`
	AuthorityRank       *int                       `json:"authorityRank,omitempty"`
	ModelConfidenceBps  *int                       `json:"modelConfidenceBps,omitempty"`
	PrecedenceTier      int                        `json:"precedenceTier"`
	DocumentDigestDrift bool                       `json:"documentDigestDrift,omitempty"`
	ProjectedFromSource bool                       `json:"projectedFromSource,omitempty"`
}

// UnmarshalJSON strictly decodes EvidenceFieldObservation.
func (o *EvidenceFieldObservation) UnmarshalJSON(raw []byte) error {
	var wire struct {
		EvidenceID          string                     `json:"evidenceId"`
		Revision            *Revision                  `json:"revision,omitempty"`
		CanonicalValue      string                     `json:"canonicalValue"`
		Value               *EvidenceValue             `json:"value,omitempty"`
		EffectiveDate       string                     `json:"effectiveDate"`
		ObservedAt          string                     `json:"observedAt"`
		ExtractionMethod    EvidenceExtractionMethod   `json:"extractionMethod"`
		QualityState        EvidenceQualityState       `json:"qualityState"`
		VerificationStatus  EvidenceVerificationStatus `json:"verificationStatus"`
		DocumentRefID       *string                    `json:"documentRefId,omitempty"`
		DataSourceID        *string                    `json:"dataSourceId,omitempty"`
		DataSourceDomain    *DataSourceDomain          `json:"dataSourceDomain,omitempty"`
		SourceRecordID      *string                    `json:"sourceRecordId,omitempty"`
		AuthorityRank       *int                       `json:"authorityRank,omitempty"`
		ModelConfidenceBps  *int                       `json:"modelConfidenceBps,omitempty"`
		PrecedenceTier      int                        `json:"precedenceTier"`
		DocumentDigestDrift bool                       `json:"documentDigestDrift,omitempty"`
		ProjectedFromSource bool                       `json:"projectedFromSource,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	rev, err := decodeOptionalRevision("revision", wire.Revision)
	if err != nil {
		return err
	}
	docRefID, err := decodeOptionalNonblankString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	var domain DataSourceDomain
	if wire.DataSourceDomain != nil {
		if strings.TrimSpace(string(*wire.DataSourceDomain)) == "" {
			return contractjson.At("dataSourceDomain", errors.New("dataSourceDomain must be nonblank when supplied"))
		}
		domain = *wire.DataSourceDomain
	}
	sourceRecordID, err := decodeOptionalNonblankString("sourceRecordId", wire.SourceRecordID)
	if err != nil {
		return err
	}
	*o = EvidenceFieldObservation{
		EvidenceID:          wire.EvidenceID,
		Revision:            rev,
		CanonicalValue:      wire.CanonicalValue,
		Value:               wire.Value,
		EffectiveDate:       wire.EffectiveDate,
		ObservedAt:          wire.ObservedAt,
		ExtractionMethod:    wire.ExtractionMethod,
		QualityState:        wire.QualityState,
		VerificationStatus:  wire.VerificationStatus,
		DocumentRefID:       docRefID,
		DataSourceID:        dataSourceID,
		DataSourceDomain:    domain,
		SourceRecordID:      sourceRecordID,
		AuthorityRank:       wire.AuthorityRank,
		ModelConfidenceBps:  wire.ModelConfidenceBps,
		PrecedenceTier:      wire.PrecedenceTier,
		DocumentDigestDrift: wire.DocumentDigestDrift,
		ProjectedFromSource: wire.ProjectedFromSource,
	}
	return nil
}

// EvidenceFieldAssessment is the deterministic AC-2 evaluation of one
// (targetRef, fieldPath) slice.
type EvidenceFieldAssessment struct {
	TargetRef                   EvidenceTargetRef          `json:"targetRef"`
	FieldPath                   string                     `json:"fieldPath"`
	EffectiveDate               string                     `json:"effectiveDate,omitempty"`
	EffectiveState              EffectiveEvidenceState     `json:"effectiveState"`
	ConflictStatus              EvidenceConflictStatus     `json:"conflictStatus"`
	ConflictCode                EvidenceConflictCode       `json:"conflictCode,omitempty"`
	ConflictCount               int                        `json:"conflictCount"`
	DocumentDigestDrift         bool                       `json:"documentDigestDrift,omitempty"`
	DriftEvidenceIDs            []string                   `json:"driftEvidenceIds,omitempty"`
	CorroboratingEvidenceIDs    []string                   `json:"corroboratingEvidenceIds,omitempty"`
	IncumbentVerifiedEvidenceID string                     `json:"incumbentVerifiedEvidenceId,omitempty"`
	RecommendedWinnerEvidenceID string                     `json:"recommendedWinnerEvidenceId,omitempty"`
	RequiresHumanApproval       bool                       `json:"requiresHumanApproval"`
	HumanApprovalReasons        []string                   `json:"humanApprovalReasons,omitempty"`
	DisagreementDeltaUSD        *USD                       `json:"disagreementDeltaUsd,omitempty"`
	DisagreementDeltaBps        *int                       `json:"disagreementDeltaBps,omitempty"`
	Observations                []EvidenceFieldObservation `json:"observations"`
}

// UnmarshalJSON strictly decodes EvidenceFieldAssessment.
func (a *EvidenceFieldAssessment) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef                   EvidenceTargetRef      `json:"targetRef"`
		FieldPath                   string                 `json:"fieldPath"`
		EffectiveDate               *string                `json:"effectiveDate,omitempty"`
		EffectiveState              EffectiveEvidenceState `json:"effectiveState"`
		ConflictStatus              EvidenceConflictStatus `json:"conflictStatus"`
		ConflictCode                *EvidenceConflictCode  `json:"conflictCode,omitempty"`
		ConflictCount               int                    `json:"conflictCount"`
		DocumentDigestDrift         bool                   `json:"documentDigestDrift,omitempty"`
		DriftEvidenceIDs            json.RawMessage        `json:"driftEvidenceIds,omitempty"`
		CorroboratingEvidenceIDs    json.RawMessage        `json:"corroboratingEvidenceIds,omitempty"`
		IncumbentVerifiedEvidenceID *string                `json:"incumbentVerifiedEvidenceId,omitempty"`
		RecommendedWinnerEvidenceID *string                `json:"recommendedWinnerEvidenceId,omitempty"`
		RequiresHumanApproval       bool                   `json:"requiresHumanApproval"`
		HumanApprovalReasons        json.RawMessage        `json:"humanApprovalReasons,omitempty"`
		DisagreementDeltaUSD        *USD                   `json:"disagreementDeltaUsd,omitempty"`
		DisagreementDeltaBps        *int                   `json:"disagreementDeltaBps,omitempty"`
		Observations                json.RawMessage        `json:"observations"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effectiveDate, err := decodeOptionalNonblankString("effectiveDate", wire.EffectiveDate)
	if err != nil {
		return err
	}
	var conflictCode EvidenceConflictCode
	if wire.ConflictCode != nil {
		if strings.TrimSpace(string(*wire.ConflictCode)) == "" {
			return contractjson.At("conflictCode", errors.New("conflictCode must be nonblank when supplied"))
		}
		conflictCode = *wire.ConflictCode
	}
	driftIDs, err := decodeStrictStringSlice(wire.DriftEvidenceIDs)
	if err != nil {
		return contractjson.At("driftEvidenceIds", err)
	}
	corrobIDs, err := decodeStrictStringSlice(wire.CorroboratingEvidenceIDs)
	if err != nil {
		return contractjson.At("corroboratingEvidenceIds", err)
	}
	incumbentID, err := decodeOptionalNonblankString("incumbentVerifiedEvidenceId", wire.IncumbentVerifiedEvidenceID)
	if err != nil {
		return err
	}
	winnerID, err := decodeOptionalNonblankString("recommendedWinnerEvidenceId", wire.RecommendedWinnerEvidenceID)
	if err != nil {
		return err
	}
	reasons, err := decodeStrictStringSlice(wire.HumanApprovalReasons)
	if err != nil {
		return contractjson.At("humanApprovalReasons", err)
	}
	obs, err := decodeStrictObjectSlice[EvidenceFieldObservation](wire.Observations)
	if err != nil {
		return contractjson.At("observations", err)
	}
	*a = EvidenceFieldAssessment{
		TargetRef:                   wire.TargetRef,
		FieldPath:                   wire.FieldPath,
		EffectiveDate:               effectiveDate,
		EffectiveState:              wire.EffectiveState,
		ConflictStatus:              wire.ConflictStatus,
		ConflictCode:                conflictCode,
		ConflictCount:               wire.ConflictCount,
		DocumentDigestDrift:         wire.DocumentDigestDrift,
		DriftEvidenceIDs:            driftIDs,
		CorroboratingEvidenceIDs:    corrobIDs,
		IncumbentVerifiedEvidenceID: incumbentID,
		RecommendedWinnerEvidenceID: winnerID,
		RequiresHumanApproval:       wire.RequiresHumanApproval,
		HumanApprovalReasons:        reasons,
		DisagreementDeltaUSD:        wire.DisagreementDeltaUSD,
		DisagreementDeltaBps:        wire.DisagreementDeltaBps,
		Observations:                obs,
	}
	return nil
}

// AssessEvidenceConflictsSummary aggregates counts across evaluated fields.
type AssessEvidenceConflictsSummary struct {
	TotalFields                int `json:"totalFields"`
	ConflictingFields          int `json:"conflictingFields"`
	AuthorityResolvableFields  int `json:"authorityResolvableFields"`
	HumanApprovalRequiredCount int `json:"humanApprovalRequiredCount"`
	CorroboratedFields         int `json:"corroboratedFields"`
	DocumentDigestDriftFields  int `json:"documentDigestDriftFields"`
}

// UnmarshalJSON strictly decodes AssessEvidenceConflictsSummary.
func (s *AssessEvidenceConflictsSummary) UnmarshalJSON(raw []byte) error {
	type wire AssessEvidenceConflictsSummary
	return contractjson.Object(raw, (*wire)(s))
}

// AssessEvidenceConflictsResult is returned by AssessEvidenceConflicts.
type AssessEvidenceConflictsResult struct {
	AsOf    string                         `json:"asOf"`
	Summary AssessEvidenceConflictsSummary `json:"summary"`
	Fields  []EvidenceFieldAssessment      `json:"fields"`
}

// UnmarshalJSON strictly decodes AssessEvidenceConflictsResult.
func (r *AssessEvidenceConflictsResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf    string                         `json:"asOf"`
		Summary AssessEvidenceConflictsSummary `json:"summary"`
		Fields  json.RawMessage                `json:"fields"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	fields, err := decodeStrictObjectSlice[EvidenceFieldAssessment](wire.Fields)
	if err != nil {
		return contractjson.At("fields", err)
	}
	*r = AssessEvidenceConflictsResult{
		AsOf:    wire.AsOf,
		Summary: wire.Summary,
		Fields:  fields,
	}
	return nil
}

// 7. resolve-evidence-conflict

// ResolveEvidenceConflictRequest atomically resolves an active evidence
// conflict using A1 authority precedence or explicit C1/C6 human approval.
type ResolveEvidenceConflictRequest struct {
	TargetRef           EvidenceTargetRef           `json:"targetRef"`
	FieldPath           string                      `json:"fieldPath"`
	EffectiveDate       string                      `json:"effectiveDate"`
	WinningEvidenceID   string                      `json:"winningEvidenceId,omitempty"`
	RejectAll           bool                        `json:"rejectAll,omitempty"`
	ResolutionPolicy    EvidenceResolutionPolicy    `json:"resolutionPolicy"`
	ResolvedByEntityID  string                      `json:"resolvedByEntityId,omitempty"`
	ResolvedAt          string                      `json:"resolvedAt"`
	EffectiveAt         string                      `json:"effectiveAt,omitempty"`
	PromoteQualityState EvidenceQualityState        `json:"promoteQualityState,omitempty"`
	LoserAction         EvidenceLoserAction         `json:"loserAction,omitempty"`
	Reason              string                      `json:"reason"`
	ExpectedRevisions   map[string]Revision         `json:"expectedRevisions"`
	StageProposal       *StageChangeProposalRequest `json:"stageProposal,omitempty"`
	ActorEntityID       string                      `json:"actorEntityId,omitempty"`
	SourceDocID         string                      `json:"sourceDocId,omitempty"`
	ProposalID          string                      `json:"proposalId,omitempty"`
}

// EffectiveLoserAction returns the effective loser transition (superseded by
// default, or rejected when RejectAll is true).
func (r ResolveEvidenceConflictRequest) EffectiveLoserAction() EvidenceLoserAction {
	if r.LoserAction != "" {
		return r.LoserAction
	}
	if r.RejectAll {
		return EvidenceLoserActionRejected
	}
	return EvidenceLoserActionSuperseded
}

// UnmarshalJSON strictly decodes ResolveEvidenceConflictRequest.
func (r *ResolveEvidenceConflictRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef           EvidenceTargetRef           `json:"targetRef"`
		FieldPath           string                      `json:"fieldPath"`
		EffectiveDate       string                      `json:"effectiveDate"`
		WinningEvidenceID   *string                     `json:"winningEvidenceId,omitempty"`
		RejectAll           bool                        `json:"rejectAll,omitempty"`
		ResolutionPolicy    EvidenceResolutionPolicy    `json:"resolutionPolicy"`
		ResolvedByEntityID  *string                     `json:"resolvedByEntityId,omitempty"`
		ResolvedAt          string                      `json:"resolvedAt"`
		EffectiveAt         *string                     `json:"effectiveAt,omitempty"`
		PromoteQualityState *EvidenceQualityState       `json:"promoteQualityState,omitempty"`
		LoserAction         *EvidenceLoserAction        `json:"loserAction,omitempty"`
		Reason              string                      `json:"reason"`
		ExpectedRevisions   json.RawMessage             `json:"expectedRevisions"`
		StageProposal       *StageChangeProposalRequest `json:"stageProposal,omitempty"`
		ActorEntityID       *string                     `json:"actorEntityId,omitempty"`
		SourceDocID         *string                     `json:"sourceDocId,omitempty"`
		ProposalID          *string                     `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	winningID, err := decodeOptionalNonblankString("winningEvidenceId", wire.WinningEvidenceID)
	if err != nil {
		return err
	}
	resolvedByID, err := decodeOptionalNonblankString("resolvedByEntityId", wire.ResolvedByEntityID)
	if err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	var promote EvidenceQualityState
	if wire.PromoteQualityState != nil {
		if strings.TrimSpace(string(*wire.PromoteQualityState)) == "" {
			return contractjson.At("promoteQualityState", errors.New("promoteQualityState must be nonblank when supplied"))
		}
		promote = *wire.PromoteQualityState
	}
	var loserAction EvidenceLoserAction
	if wire.LoserAction != nil {
		if strings.TrimSpace(string(*wire.LoserAction)) == "" {
			return contractjson.At("loserAction", errors.New("loserAction must be nonblank when supplied"))
		}
		loserAction = *wire.LoserAction
	}
	expectedRevs, err := decodeStrictMap[Revision](wire.ExpectedRevisions)
	if err != nil {
		return contractjson.At("expectedRevisions", err)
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
	decoded := ResolveEvidenceConflictRequest{
		TargetRef:           wire.TargetRef,
		FieldPath:           wire.FieldPath,
		EffectiveDate:       wire.EffectiveDate,
		WinningEvidenceID:   winningID,
		RejectAll:           wire.RejectAll,
		ResolutionPolicy:    wire.ResolutionPolicy,
		ResolvedByEntityID:  resolvedByID,
		ResolvedAt:          wire.ResolvedAt,
		EffectiveAt:         effectiveAt,
		PromoteQualityState: promote,
		LoserAction:         loserAction,
		Reason:              wire.Reason,
		ExpectedRevisions:   expectedRevs,
		StageProposal:       wire.StageProposal,
		ActorEntityID:       actorID,
		SourceDocID:         sourceDocID,
		ProposalID:          proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks ResolveEvidenceConflictRequest invariants without mutating r.
func (r ResolveEvidenceConflictRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned normalized copy.
func (r ResolveEvidenceConflictRequest) Canonical() (ResolveEvidenceConflictRequest, error) {
	canonTarget, err := ParseEvidenceTargetRef(string(r.TargetRef))
	if err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(r.FieldPath); err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("fieldPath", err)
	}
	if err := validateDocumentCivilDate(r.EffectiveDate); err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("effectiveDate", err)
	}
	if !r.ResolutionPolicy.IsValid() {
		return ResolveEvidenceConflictRequest{}, contractjson.At("resolutionPolicy", errors.New("resolutionPolicy must be authority_precedence or human_approval"))
	}
	if r.RejectAll {
		if r.WinningEvidenceID != "" {
			return ResolveEvidenceConflictRequest{}, contractjson.At("winningEvidenceId", errors.New("winningEvidenceId must be omitted when rejectAll is true"))
		}
		if r.ResolutionPolicy != EvidenceResolutionPolicyHumanApproval {
			return ResolveEvidenceConflictRequest{}, contractjson.At("resolutionPolicy", errors.New("rejectAll requires resolutionPolicy human_approval"))
		}
		if r.PromoteQualityState != "" {
			return ResolveEvidenceConflictRequest{}, contractjson.At("promoteQualityState", errors.New("promoteQualityState must be omitted when rejectAll is true"))
		}
		if r.LoserAction == EvidenceLoserActionSuperseded {
			return ResolveEvidenceConflictRequest{}, contractjson.At("loserAction", errors.New("loserAction cannot be superseded when rejectAll is true"))
		}
	} else {
		if err := ValidateEvidenceID(r.WinningEvidenceID); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("winningEvidenceId", err)
		}
	}
	if r.ResolutionPolicy == EvidenceResolutionPolicyHumanApproval && r.ResolvedByEntityID == "" {
		return ResolveEvidenceConflictRequest{}, contractjson.At("resolvedByEntityId", errors.New("resolvedByEntityId is required when resolutionPolicy is human_approval"))
	}
	if r.ResolvedByEntityID != "" {
		if err := ValidateDocumentID(r.ResolvedByEntityID); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("resolvedByEntityId", err)
		}
		if err := ValidateNoCredentialMaterial("resolvedByEntityId", r.ResolvedByEntityID); err != nil {
			return ResolveEvidenceConflictRequest{}, err
		}
	}
	if _, err := ValidateDocumentUTCInstant(r.ResolvedAt); err != nil {
		return ResolveEvidenceConflictRequest{}, contractjson.At("resolvedAt", err)
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("effectiveAt", err)
		}
	}
	if r.PromoteQualityState != "" {
		if r.ResolutionPolicy != EvidenceResolutionPolicyHumanApproval {
			return ResolveEvidenceConflictRequest{}, contractjson.At("promoteQualityState", errors.New("promoteQualityState requires resolutionPolicy human_approval"))
		}
		if r.PromoteQualityState != EvidenceQualityAuthoritativeObserved && r.PromoteQualityState != EvidenceQualityManualAttested {
			return ResolveEvidenceConflictRequest{}, contractjson.At("promoteQualityState", errors.New("promoteQualityState must be authoritative_observed or manual_attested"))
		}
	}
	if r.LoserAction != "" && !r.LoserAction.IsValid() {
		return ResolveEvidenceConflictRequest{}, contractjson.At("loserAction", errors.New("loserAction must be superseded or rejected"))
	}
	if strings.TrimSpace(r.Reason) == "" {
		return ResolveEvidenceConflictRequest{}, contractjson.At("reason", errors.New("reason must be nonblank"))
	}
	if err := validateBoundedMultilineNote("reason", r.Reason, EvidenceMaxNoteBytes); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	if len(r.ExpectedRevisions) == 0 {
		return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", errors.New("expectedRevisions must cover every participating active evidence record"))
	}
	revKeys := make([]string, 0, len(r.ExpectedRevisions))
	for k := range r.ExpectedRevisions {
		revKeys = append(revKeys, k)
	}
	slices.Sort(revKeys)
	revsOut := make(map[string]Revision, len(r.ExpectedRevisions))
	for _, k := range revKeys {
		if err := ValidateEvidenceID(k); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", contractjson.At(k, err))
		}
		rev := r.ExpectedRevisions[k]
		if _, err := storage.ParseCanonicalRevision(rev.String()); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", contractjson.At(k, contractjson.Invalid(err)))
		}
		revsOut[k] = rev
	}
	if r.WinningEvidenceID != "" {
		if _, ok := revsOut[r.WinningEvidenceID]; !ok {
			return ResolveEvidenceConflictRequest{}, contractjson.At("expectedRevisions", fmt.Errorf("expectedRevisions must include winningEvidenceId %q", r.WinningEvidenceID))
		}
	}
	var stageOut *StageChangeProposalRequest
	if r.StageProposal != nil {
		sp, err := r.StageProposal.Canonical()
		if err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		if err := ValidateNoCredentialMaterial("title", sp.Title); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		if err := ValidateNoCredentialMaterial("summary", sp.Summary); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		if err := ValidateNoCredentialMaterial("proposedBy", sp.ProposedBy); err != nil {
			return ResolveEvidenceConflictRequest{}, contractjson.At("stageProposal", err)
		}
		stageOut = &sp
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return ResolveEvidenceConflictRequest{}, err
	}
	return ResolveEvidenceConflictRequest{
		TargetRef:           canonTarget,
		FieldPath:           r.FieldPath,
		EffectiveDate:       r.EffectiveDate,
		WinningEvidenceID:   r.WinningEvidenceID,
		RejectAll:           r.RejectAll,
		ResolutionPolicy:    r.ResolutionPolicy,
		ResolvedByEntityID:  r.ResolvedByEntityID,
		ResolvedAt:          r.ResolvedAt,
		EffectiveAt:         r.EffectiveAt,
		PromoteQualityState: r.PromoteQualityState,
		LoserAction:         r.LoserAction,
		Reason:              r.Reason,
		ExpectedRevisions:   revsOut,
		StageProposal:       stageOut,
		ActorEntityID:       r.ActorEntityID,
		SourceDocID:         r.SourceDocID,
		ProposalID:          r.ProposalID,
	}, nil
}

// ResolveEvidenceConflictResult is returned by ResolveEvidenceConflict.
type ResolveEvidenceConflictResult struct {
	TargetRef           EvidenceTargetRef                `json:"targetRef"`
	FieldPath           string                           `json:"fieldPath"`
	EffectiveDate       string                           `json:"effectiveDate"`
	ResolutionPolicy    EvidenceResolutionPolicy         `json:"resolutionPolicy"`
	WinningEvidence     *VersionedEnvelope[EvidenceRef]  `json:"winningEvidence,omitempty"`
	UpdatedLosers       []VersionedEnvelope[EvidenceRef] `json:"updatedLosers"`
	StagedProposal      *StageChangeProposalResult       `json:"stagedProposal,omitempty"`
	RemainingAssessment *EvidenceFieldAssessment         `json:"remainingAssessment,omitempty"`
}

// UnmarshalJSON strictly decodes ResolveEvidenceConflictResult.
func (r *ResolveEvidenceConflictResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		TargetRef           EvidenceTargetRef          `json:"targetRef"`
		FieldPath           string                     `json:"fieldPath"`
		EffectiveDate       string                     `json:"effectiveDate"`
		ResolutionPolicy    EvidenceResolutionPolicy   `json:"resolutionPolicy"`
		WinningEvidence     json.RawMessage            `json:"winningEvidence,omitempty"`
		UpdatedLosers       json.RawMessage            `json:"updatedLosers"`
		StagedProposal      *StageChangeProposalResult `json:"stagedProposal,omitempty"`
		RemainingAssessment *EvidenceFieldAssessment   `json:"remainingAssessment,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	var winner *VersionedEnvelope[EvidenceRef]
	if len(wire.WinningEvidence) > 0 {
		env, err := decodeStrictVersionedEnvelope[EvidenceRef](wire.WinningEvidence)
		if err != nil {
			return contractjson.At("winningEvidence", err)
		}
		winner = &env
	}
	losers, err := decodeStrictVersionedEnvelopeSlice[EvidenceRef](wire.UpdatedLosers)
	if err != nil {
		return contractjson.At("updatedLosers", err)
	}
	*r = ResolveEvidenceConflictResult{
		TargetRef:           wire.TargetRef,
		FieldPath:           wire.FieldPath,
		EffectiveDate:       wire.EffectiveDate,
		ResolutionPolicy:    wire.ResolutionPolicy,
		WinningEvidence:     winner,
		UpdatedLosers:       losers,
		StagedProposal:      wire.StagedProposal,
		RemainingAssessment: wire.RemainingAssessment,
	}
	return nil
}

// 8. intake-document-extraction

// IntakeDocumentExtractionRequest submits partial or complete extracted facts
// from a local household DocumentRef under one of the 8 C11 document profiles.
type IntakeDocumentExtractionRequest struct {
	ID                     string                        `json:"id"`
	EffectiveAt            string                        `json:"effectiveAt,omitempty"`
	ExpectedRevision       Revision                      `json:"expectedRevision,omitempty"`
	DocumentRefID          string                        `json:"documentRefId"`
	DocumentProfile        ExtractionDocumentProfile     `json:"documentProfile"`
	DataSourceID           string                        `json:"dataSourceId,omitempty"`
	ExtractionMethod       EvidenceExtractionMethod      `json:"extractionMethod"`
	ExtractionAgent        string                        `json:"extractionAgent"`
	Completeness           IntakeCompleteness            `json:"completeness"`
	ObservedAt             string                        `json:"observedAt"`
	Facts                  []ExtractedFieldFact          `json:"facts"`
	UnextractedFields      []string                      `json:"unextractedFields,omitempty"`
	ProposedChanges        *ExtractionStagedProposal     `json:"proposedChanges,omitempty"`
	PreviewNormalizedBatch *IngestNormalizedBatchRequest `json:"previewNormalizedBatch,omitempty"`
	DryRun                 bool                          `json:"dryRun,omitempty"`
	Notes                  string                        `json:"notes,omitempty"`
	ActorEntityID          string                        `json:"actorEntityId,omitempty"`
	SourceDocID            string                        `json:"sourceDocId,omitempty"`
	ProposalID             string                        `json:"proposalId,omitempty"`
}

// UnmarshalJSON strictly decodes IntakeDocumentExtractionRequest, rejecting
// unknown fields (including raw binary/base64 attachment fields), nulls, and
// credential/secret material.
func (r *IntakeDocumentExtractionRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		ID                     string                        `json:"id"`
		EffectiveAt            *string                       `json:"effectiveAt,omitempty"`
		ExpectedRevision       *Revision                     `json:"expectedRevision,omitempty"`
		DocumentRefID          string                        `json:"documentRefId"`
		DocumentProfile        ExtractionDocumentProfile     `json:"documentProfile"`
		DataSourceID           *string                       `json:"dataSourceId,omitempty"`
		ExtractionMethod       EvidenceExtractionMethod      `json:"extractionMethod"`
		ExtractionAgent        string                        `json:"extractionAgent"`
		Completeness           IntakeCompleteness            `json:"completeness"`
		ObservedAt             string                        `json:"observedAt"`
		Facts                  json.RawMessage               `json:"facts"`
		UnextractedFields      json.RawMessage               `json:"unextractedFields,omitempty"`
		ProposedChanges        *ExtractionStagedProposal     `json:"proposedChanges,omitempty"`
		PreviewNormalizedBatch *IngestNormalizedBatchRequest `json:"previewNormalizedBatch,omitempty"`
		DryRun                 bool                          `json:"dryRun,omitempty"`
		Notes                  *string                       `json:"notes,omitempty"`
		ActorEntityID          *string                       `json:"actorEntityId,omitempty"`
		SourceDocID            *string                       `json:"sourceDocId,omitempty"`
		ProposalID             *string                       `json:"proposalId,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	effectiveAt, err := decodeOptionalNonblankString("effectiveAt", wire.EffectiveAt)
	if err != nil {
		return err
	}
	expectedRev, err := decodeOptionalRevision("expectedRevision", wire.ExpectedRevision)
	if err != nil {
		return err
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	facts, err := decodeStrictObjectSlice[ExtractedFieldFact](wire.Facts)
	if err != nil {
		return contractjson.At("facts", err)
	}
	unextracted, err := decodeStrictStringSlice(wire.UnextractedFields)
	if err != nil {
		return contractjson.At("unextractedFields", err)
	}
	notes, err := decodeOptionalNonblankString("notes", wire.Notes)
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
	decoded := IntakeDocumentExtractionRequest{
		ID:                     wire.ID,
		EffectiveAt:            effectiveAt,
		ExpectedRevision:       expectedRev,
		DocumentRefID:          wire.DocumentRefID,
		DocumentProfile:        wire.DocumentProfile,
		DataSourceID:           dataSourceID,
		ExtractionMethod:       wire.ExtractionMethod,
		ExtractionAgent:        wire.ExtractionAgent,
		Completeness:           wire.Completeness,
		ObservedAt:             wire.ObservedAt,
		Facts:                  facts,
		UnextractedFields:      unextracted,
		ProposedChanges:        wire.ProposedChanges,
		PreviewNormalizedBatch: wire.PreviewNormalizedBatch,
		DryRun:                 wire.DryRun,
		Notes:                  notes,
		ActorEntityID:          actorID,
		SourceDocID:            sourceDocID,
		ProposalID:             proposalID,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks IntakeDocumentExtractionRequest invariants without mutating r.
func (r IntakeDocumentExtractionRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a deep-cloned normalized copy.
func (r IntakeDocumentExtractionRequest) Canonical() (IntakeDocumentExtractionRequest, error) {
	if err := ValidateExtractionIntakeID(r.ID); err != nil {
		return IntakeDocumentExtractionRequest{}, contractjson.At("id", err)
	}
	if r.EffectiveAt != "" {
		if err := validateDocumentCivilDate(r.EffectiveAt); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("effectiveAt", err)
		}
	}
	if !r.ExpectedRevision.IsEmpty() {
		if _, err := storage.ParseCanonicalRevision(r.ExpectedRevision.String()); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("expectedRevision", contractjson.Invalid(err))
		}
	}
	if err := ValidateDocumentID(r.DocumentRefID); err != nil {
		return IntakeDocumentExtractionRequest{}, contractjson.At("documentRefId", err)
	}
	if err := ValidateNoCredentialMaterial("documentRefId", r.DocumentRefID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if !r.DocumentProfile.IsValid() {
		return IntakeDocumentExtractionRequest{}, contractjson.At("documentProfile", errors.New("documentProfile must be one of the 8 supported C11 document profiles"))
	}
	if r.DataSourceID != "" {
		if err := ValidateDataSourceID(r.DataSourceID); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("dataSourceId", err)
		}
	}
	if !r.ExtractionMethod.AllowsIntake() {
		return IntakeDocumentExtractionRequest{}, contractjson.At("extractionMethod", errors.New("extractionMethod must be structured_parser, ocr_extraction, llm_extraction, hybrid_extraction, or manual_entry"))
	}
	agent, err := normalizeBoundedSingleLine("extractionAgent", r.ExtractionAgent, EvidenceMaxExtractionAgentBytes)
	if err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := ValidateNoCredentialMaterial("extractionAgent", agent); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if !r.Completeness.IsValid() {
		return IntakeDocumentExtractionRequest{}, contractjson.At("completeness", errors.New("completeness must be partial or complete"))
	}
	if _, err := ValidateDocumentUTCInstant(r.ObservedAt); err != nil {
		return IntakeDocumentExtractionRequest{}, contractjson.At("observedAt", err)
	}
	if len(r.Facts) < ExtractionIntakeMinFacts {
		return IntakeDocumentExtractionRequest{}, contractjson.At("facts", errors.New("facts must contain between 1 and 500 extracted facts"))
	}
	if len(r.Facts) > ExtractionIntakeMaxFacts {
		return IntakeDocumentExtractionRequest{}, contractjson.At("facts", fmt.Errorf("facts exceeds maximum of %d entries", ExtractionIntakeMaxFacts))
	}
	factsOut := make([]ExtractedFieldFact, 0, len(r.Facts))
	for i, fact := range r.Facts {
		cf, err := fact.Canonical()
		if err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("facts", contractjson.At(strconv.Itoa(i), err))
		}
		factsOut = append(factsOut, cf)
	}
	unextracted, err := canonicalizeEvidenceFieldPaths("unextractedFields", r.UnextractedFields, ExtractionIntakeMaxUnextracted)
	if err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	var proposedOut *ExtractionStagedProposal
	if r.ProposedChanges != nil {
		cp, err := r.ProposedChanges.Canonical()
		if err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("proposedChanges", err)
		}
		proposedOut = &cp
	}
	var previewOut *IngestNormalizedBatchRequest
	if r.PreviewNormalizedBatch != nil {
		if err := r.PreviewNormalizedBatch.Validate(); err != nil {
			return IntakeDocumentExtractionRequest{}, contractjson.At("previewNormalizedBatch", err)
		}
		cb := *r.PreviewNormalizedBatch
		cb.DryRun = true
		previewOut = &cb
	}
	if err := validateBoundedMultilineNote("notes", r.Notes, EvidenceMaxNoteBytes); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("actorEntityId", r.ActorEntityID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("sourceDocId", r.SourceDocID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	if err := validateProvenanceIDWithHygiene("proposalId", r.ProposalID); err != nil {
		return IntakeDocumentExtractionRequest{}, err
	}
	return IntakeDocumentExtractionRequest{
		ID:                     r.ID,
		EffectiveAt:            r.EffectiveAt,
		ExpectedRevision:       r.ExpectedRevision,
		DocumentRefID:          r.DocumentRefID,
		DocumentProfile:        r.DocumentProfile,
		DataSourceID:           r.DataSourceID,
		ExtractionMethod:       r.ExtractionMethod,
		ExtractionAgent:        agent,
		Completeness:           r.Completeness,
		ObservedAt:             r.ObservedAt,
		Facts:                  slices.Clip(factsOut),
		UnextractedFields:      unextracted,
		ProposedChanges:        proposedOut,
		PreviewNormalizedBatch: previewOut,
		DryRun:                 r.DryRun,
		Notes:                  r.Notes,
		ActorEntityID:          r.ActorEntityID,
		SourceDocID:            r.SourceDocID,
		ProposalID:             r.ProposalID,
	}, nil
}

// IntakeDocumentExtractionResult is returned by IntakeDocumentExtraction.
type IntakeDocumentExtractionResult struct {
	Status               ExtractionIntakeStatus              `json:"status"`
	DryRun               bool                                `json:"dryRun"`
	Intake               VersionedEnvelope[ExtractionIntake] `json:"intake"`
	CreatedEvidenceRefs  []VersionedEnvelope[EvidenceRef]    `json:"createdEvidenceRefs"`
	ReusedEvidenceIDs    []string                            `json:"reusedEvidenceIds,omitempty"`
	CreatedEvidenceCount int                                 `json:"createdEvidenceCount"`
	DuplicateFactCount   int                                 `json:"duplicateFactCount"`
	ConflictDetected     bool                                `json:"conflictDetected"`
	ConflictCount        int                                 `json:"conflictCount"`
	Conflicts            []EvidenceFieldAssessment           `json:"conflicts"`
	StagedProposal       *StageChangeProposalResult          `json:"stagedProposal,omitempty"`
	NormalizedPreview    *IngestNormalizedBatchResult        `json:"normalizedPreview,omitempty"`
	Warnings             []string                            `json:"warnings,omitempty"`
}

// UnmarshalJSON strictly decodes IntakeDocumentExtractionResult.
func (r *IntakeDocumentExtractionResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Status               ExtractionIntakeStatus       `json:"status"`
		DryRun               bool                         `json:"dryRun"`
		Intake               json.RawMessage              `json:"intake"`
		CreatedEvidenceRefs  json.RawMessage              `json:"createdEvidenceRefs"`
		ReusedEvidenceIDs    json.RawMessage              `json:"reusedEvidenceIds,omitempty"`
		CreatedEvidenceCount int                          `json:"createdEvidenceCount"`
		DuplicateFactCount   int                          `json:"duplicateFactCount"`
		ConflictDetected     bool                         `json:"conflictDetected"`
		ConflictCount        int                          `json:"conflictCount"`
		Conflicts            json.RawMessage              `json:"conflicts"`
		StagedProposal       *StageChangeProposalResult   `json:"stagedProposal,omitempty"`
		NormalizedPreview    *IngestNormalizedBatchResult `json:"normalizedPreview,omitempty"`
		Warnings             json.RawMessage              `json:"warnings,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	intake, err := decodeStrictVersionedEnvelope[ExtractionIntake](wire.Intake)
	if err != nil {
		return contractjson.At("intake", err)
	}
	createdRefs, err := decodeStrictVersionedEnvelopeSlice[EvidenceRef](wire.CreatedEvidenceRefs)
	if err != nil {
		return contractjson.At("createdEvidenceRefs", err)
	}
	reusedIDs, err := decodeStrictStringSlice(wire.ReusedEvidenceIDs)
	if err != nil {
		return contractjson.At("reusedEvidenceIds", err)
	}
	conflicts, err := decodeStrictObjectSlice[EvidenceFieldAssessment](wire.Conflicts)
	if err != nil {
		return contractjson.At("conflicts", err)
	}
	warnings, err := decodeStrictStringSlice(wire.Warnings)
	if err != nil {
		return contractjson.At("warnings", err)
	}
	*r = IntakeDocumentExtractionResult{
		Status:               wire.Status,
		DryRun:               wire.DryRun,
		Intake:               intake,
		CreatedEvidenceRefs:  createdRefs,
		ReusedEvidenceIDs:    reusedIDs,
		CreatedEvidenceCount: wire.CreatedEvidenceCount,
		DuplicateFactCount:   wire.DuplicateFactCount,
		ConflictDetected:     wire.ConflictDetected,
		ConflictCount:        wire.ConflictCount,
		Conflicts:            conflicts,
		StagedProposal:       wire.StagedProposal,
		NormalizedPreview:    wire.NormalizedPreview,
		Warnings:             warnings,
	}
	return nil
}

// 9. get-extraction-intake

// GetExtractionIntakeRequest fetches an ExtractionIntake envelope by ID,
// optionally evaluated bi-temporally as of civil date AsOf.
type GetExtractionIntakeRequest struct {
	ID   string `json:"id"`
	AsOf string `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes GetExtractionIntakeRequest.
func (r *GetExtractionIntakeRequest) UnmarshalJSON(raw []byte) error {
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
	decoded := GetExtractionIntakeRequest{ID: wire.ID, AsOf: asOf}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks GetExtractionIntakeRequest invariants.
func (r GetExtractionIntakeRequest) Validate() error {
	if err := ValidateExtractionIntakeID(r.ID); err != nil {
		return contractjson.At("id", err)
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// 10. list-extraction-intakes

// ListExtractionIntakesRequest lists ExtractionIntake envelopes filtered
// conjunctively by optional documentRefId, documentProfile, dataSourceId,
// completeness, and bi-temporal asOf date.
type ListExtractionIntakesRequest struct {
	DocumentRefID   string                    `json:"documentRefId,omitempty"`
	DocumentProfile ExtractionDocumentProfile `json:"documentProfile,omitempty"`
	DataSourceID    string                    `json:"dataSourceId,omitempty"`
	Completeness    IntakeCompleteness        `json:"completeness,omitempty"`
	AsOf            string                    `json:"asOf,omitempty"`
}

// UnmarshalJSON strictly decodes ListExtractionIntakesRequest.
func (r *ListExtractionIntakesRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		DocumentRefID   *string                    `json:"documentRefId,omitempty"`
		DocumentProfile *ExtractionDocumentProfile `json:"documentProfile,omitempty"`
		DataSourceID    *string                    `json:"dataSourceId,omitempty"`
		Completeness    *IntakeCompleteness        `json:"completeness,omitempty"`
		AsOf            *string                    `json:"asOf,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	docRefID, err := decodeOptionalNonblankString("documentRefId", wire.DocumentRefID)
	if err != nil {
		return err
	}
	var profile ExtractionDocumentProfile
	if wire.DocumentProfile != nil {
		if strings.TrimSpace(string(*wire.DocumentProfile)) == "" {
			return contractjson.At("documentProfile", errors.New("documentProfile must be nonblank when supplied"))
		}
		profile = *wire.DocumentProfile
	}
	dataSourceID, err := decodeOptionalNonblankString("dataSourceId", wire.DataSourceID)
	if err != nil {
		return err
	}
	var completeness IntakeCompleteness
	if wire.Completeness != nil {
		if strings.TrimSpace(string(*wire.Completeness)) == "" {
			return contractjson.At("completeness", errors.New("completeness must be nonblank when supplied"))
		}
		completeness = *wire.Completeness
	}
	asOf, err := decodeOptionalNonblankString("asOf", wire.AsOf)
	if err != nil {
		return err
	}
	decoded := ListExtractionIntakesRequest{
		DocumentRefID:   docRefID,
		DocumentProfile: profile,
		DataSourceID:    dataSourceID,
		Completeness:    completeness,
		AsOf:            asOf,
	}
	if err := decoded.Validate(); err != nil {
		return err
	}
	*r = decoded
	return nil
}

// Validate checks ListExtractionIntakesRequest invariants.
func (r ListExtractionIntakesRequest) Validate() error {
	if r.DocumentRefID != "" {
		if err := ValidateDocumentID(r.DocumentRefID); err != nil {
			return contractjson.At("documentRefId", err)
		}
		if err := ValidateNoCredentialMaterial("documentRefId", r.DocumentRefID); err != nil {
			return err
		}
	}
	if r.DocumentProfile != "" && !r.DocumentProfile.IsValid() {
		return contractjson.At("documentProfile", errors.New("documentProfile must be one of the 8 supported C11 document profiles"))
	}
	if r.DataSourceID != "" {
		if err := ValidateDataSourceID(r.DataSourceID); err != nil {
			return contractjson.At("dataSourceId", err)
		}
	}
	if r.Completeness != "" && !r.Completeness.IsValid() {
		return contractjson.At("completeness", errors.New("completeness must be partial or complete"))
	}
	if r.AsOf != "" {
		if err := validateDocumentCivilDate(r.AsOf); err != nil {
			return contractjson.At("asOf", err)
		}
	}
	return nil
}

// 11. discover-missing-evidence

// DiscoverMissingEvidenceRequest queries missing, unverified, conflicting, or
// stale financial facts across up to 6 household planning scopes as of AsOf.
type DiscoverMissingEvidenceRequest struct {
	AsOf       string              `json:"asOf"`
	Scopes     []EvidenceScope     `json:"scopes,omitempty"`
	TargetRefs []EvidenceTargetRef `json:"targetRefs,omitempty"`
}

// UnmarshalJSON strictly decodes DiscoverMissingEvidenceRequest.
func (r *DiscoverMissingEvidenceRequest) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf       string          `json:"asOf"`
		Scopes     json.RawMessage `json:"scopes,omitempty"`
		TargetRefs json.RawMessage `json:"targetRefs,omitempty"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	scopeStrings, err := decodeStrictStringSlice(wire.Scopes)
	if err != nil {
		return contractjson.At("scopes", err)
	}
	var scopes []EvidenceScope
	if len(scopeStrings) > 0 {
		scopes = make([]EvidenceScope, len(scopeStrings))
		for i, s := range scopeStrings {
			scopes[i] = EvidenceScope(s)
		}
	}
	targetRefs, err := decodeStrictSlice[EvidenceTargetRef](wire.TargetRefs)
	if err != nil {
		return contractjson.At("targetRefs", err)
	}
	decoded := DiscoverMissingEvidenceRequest{
		AsOf:       wire.AsOf,
		Scopes:     scopes,
		TargetRefs: targetRefs,
	}
	canon, err := decoded.Canonical()
	if err != nil {
		return err
	}
	*r = canon
	return nil
}

// Validate checks DiscoverMissingEvidenceRequest invariants without mutating r.
func (r DiscoverMissingEvidenceRequest) Validate() error {
	_, err := r.Canonical()
	return err
}

// Canonical validates r and returns a copy with Scopes and TargetRefs sorted
// canonically.
func (r DiscoverMissingEvidenceRequest) Canonical() (DiscoverMissingEvidenceRequest, error) {
	if err := validateDocumentCivilDate(r.AsOf); err != nil {
		return DiscoverMissingEvidenceRequest{}, contractjson.At("asOf", err)
	}
	var scopesOut []EvidenceScope
	if len(r.Scopes) > 0 {
		seen := make(map[EvidenceScope]struct{}, len(r.Scopes))
		scopesOut = make([]EvidenceScope, 0, len(r.Scopes))
		for i, sc := range r.Scopes {
			if !sc.IsValid() {
				return DiscoverMissingEvidenceRequest{}, contractjson.At("scopes", contractjson.At(strconv.Itoa(i), errors.New("scope must be estate_ownership, insurance_risk, real_estate_debt, retirement_tax, cash_ingestion, or payroll_income")))
			}
			if _, dup := seen[sc]; dup {
				return DiscoverMissingEvidenceRequest{}, contractjson.At("scopes", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate scope %q", sc)))
			}
			seen[sc] = struct{}{}
			scopesOut = append(scopesOut, sc)
		}
		slices.Sort(scopesOut)
	}
	targetRefs, err := canonicalizeEvidenceTargetRefs("targetRefs", r.TargetRefs, EvidenceDiscoverMaxTargets)
	if err != nil {
		return DiscoverMissingEvidenceRequest{}, err
	}
	return DiscoverMissingEvidenceRequest{
		AsOf:       r.AsOf,
		Scopes:     slices.Clip(scopesOut),
		TargetRefs: targetRefs,
	}, nil
}

// MissingEvidenceSummary aggregates finding counts for DiscoverMissingEvidenceResult.
type MissingEvidenceSummary struct {
	TotalItems                 int `json:"totalItems"`
	MissingCount               int `json:"missingCount"`
	UnverifiedCount            int `json:"unverifiedCount"`
	ConflictingCount           int `json:"conflictingCount"`
	StaleCount                 int `json:"staleCount"`
	HumanApprovalRequiredCount int `json:"humanApprovalRequiredCount"`
}

// UnmarshalJSON strictly decodes MissingEvidenceSummary.
func (s *MissingEvidenceSummary) UnmarshalJSON(raw []byte) error {
	type wire MissingEvidenceSummary
	return contractjson.Object(raw, (*wire)(s))
}

// MissingEvidenceItem describes one structured missing, unverified, conflicting,
// or stale financial fact returned by DiscoverMissingEvidence. Local document
// URIs and advisor contact PII are strictly omitted.
type MissingEvidenceItem struct {
	Code                    MissingEvidenceCode         `json:"code"`
	Priority                MissingEvidencePriority     `json:"priority"`
	Scope                   EvidenceScope               `json:"scope"`
	TargetRef               EvidenceTargetRef           `json:"targetRef"`
	FieldPath               string                      `json:"fieldPath"`
	CurrentState            EffectiveEvidenceState      `json:"currentState"`
	FactDescription         string                      `json:"factDescription"`
	WhyRequired             string                      `json:"whyRequired"`
	AffectedCalculations    []string                    `json:"affectedCalculations"`
	CandidateProfiles       []ExtractionDocumentProfile `json:"candidateProfiles,omitempty"`
	CandidateDocumentRefIDs []string                    `json:"candidateDocumentRefIds,omitempty"`
	CandidateDataSourceIDs  []string                    `json:"candidateDataSourceIds,omitempty"`
	ExistingEvidenceIDs     []string                    `json:"existingEvidenceIds,omitempty"`
	RequiresVerification    bool                        `json:"requiresVerification"`
	RequiresHumanApproval   bool                        `json:"requiresHumanApproval"`
	SuggestedAction         string                      `json:"suggestedAction"`
}

// UnmarshalJSON strictly decodes MissingEvidenceItem.
func (item *MissingEvidenceItem) UnmarshalJSON(raw []byte) error {
	var wire struct {
		Code                    MissingEvidenceCode     `json:"code"`
		Priority                MissingEvidencePriority `json:"priority"`
		Scope                   EvidenceScope           `json:"scope"`
		TargetRef               EvidenceTargetRef       `json:"targetRef"`
		FieldPath               string                  `json:"fieldPath"`
		CurrentState            EffectiveEvidenceState  `json:"currentState"`
		FactDescription         string                  `json:"factDescription"`
		WhyRequired             string                  `json:"whyRequired"`
		AffectedCalculations    json.RawMessage         `json:"affectedCalculations"`
		CandidateProfiles       json.RawMessage         `json:"candidateProfiles,omitempty"`
		CandidateDocumentRefIDs json.RawMessage         `json:"candidateDocumentRefIds,omitempty"`
		CandidateDataSourceIDs  json.RawMessage         `json:"candidateDataSourceIds,omitempty"`
		ExistingEvidenceIDs     json.RawMessage         `json:"existingEvidenceIds,omitempty"`
		RequiresVerification    bool                    `json:"requiresVerification"`
		RequiresHumanApproval   bool                    `json:"requiresHumanApproval"`
		SuggestedAction         string                  `json:"suggestedAction"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	affectedCalcs, err := decodeStrictStringSlice(wire.AffectedCalculations)
	if err != nil {
		return contractjson.At("affectedCalculations", err)
	}
	profileStrings, err := decodeStrictStringSlice(wire.CandidateProfiles)
	if err != nil {
		return contractjson.At("candidateProfiles", err)
	}
	var profiles []ExtractionDocumentProfile
	if len(profileStrings) > 0 {
		profiles = make([]ExtractionDocumentProfile, len(profileStrings))
		for i, p := range profileStrings {
			profiles[i] = ExtractionDocumentProfile(p)
		}
	}
	docIDs, err := decodeStrictStringSlice(wire.CandidateDocumentRefIDs)
	if err != nil {
		return contractjson.At("candidateDocumentRefIds", err)
	}
	sourceIDs, err := decodeStrictStringSlice(wire.CandidateDataSourceIDs)
	if err != nil {
		return contractjson.At("candidateDataSourceIds", err)
	}
	evIDs, err := decodeStrictStringSlice(wire.ExistingEvidenceIDs)
	if err != nil {
		return contractjson.At("existingEvidenceIds", err)
	}
	*item = MissingEvidenceItem{
		Code:                    wire.Code,
		Priority:                wire.Priority,
		Scope:                   wire.Scope,
		TargetRef:               wire.TargetRef,
		FieldPath:               wire.FieldPath,
		CurrentState:            wire.CurrentState,
		FactDescription:         wire.FactDescription,
		WhyRequired:             wire.WhyRequired,
		AffectedCalculations:    affectedCalcs,
		CandidateProfiles:       profiles,
		CandidateDocumentRefIDs: docIDs,
		CandidateDataSourceIDs:  sourceIDs,
		ExistingEvidenceIDs:     evIDs,
		RequiresVerification:    wire.RequiresVerification,
		RequiresHumanApproval:   wire.RequiresHumanApproval,
		SuggestedAction:         wire.SuggestedAction,
	}
	return nil
}

// Validate checks MissingEvidenceItem invariants including strict credential
// hygiene across all free-text description fields.
func (item MissingEvidenceItem) Validate() error {
	if !item.Code.IsValid() {
		return contractjson.At("code", errors.New("code must be a canonical MissingEvidenceCode"))
	}
	if !item.Priority.IsValid() {
		return contractjson.At("priority", errors.New("priority must be critical, high, medium, or low"))
	}
	if !item.Scope.IsValid() {
		return contractjson.At("scope", errors.New("scope must be a canonical EvidenceScope"))
	}
	if _, err := ParseEvidenceTargetRef(string(item.TargetRef)); err != nil {
		return contractjson.At("targetRef", err)
	}
	if err := ValidateEvidenceFieldPath(item.FieldPath); err != nil {
		return contractjson.At("fieldPath", err)
	}
	if !item.CurrentState.IsValid() {
		return contractjson.At("currentState", errors.New("currentState must be a canonical EffectiveEvidenceState"))
	}
	if _, err := normalizeBoundedSingleLine("factDescription", item.FactDescription, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("factDescription", item.FactDescription); err != nil {
		return err
	}
	if _, err := normalizeBoundedSingleLine("whyRequired", item.WhyRequired, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("whyRequired", item.WhyRequired); err != nil {
		return err
	}
	if _, err := normalizeBoundedSingleLine("suggestedAction", item.SuggestedAction, EvidenceMaxNoteBytes); err != nil {
		return err
	}
	if err := ValidateNoCredentialMaterial("suggestedAction", item.SuggestedAction); err != nil {
		return err
	}
	return nil
}

// (priorityRank, scope, targetRef, fieldPath, code).
func SortMissingEvidenceItems(items []MissingEvidenceItem) {
	slices.SortFunc(items, func(a, b MissingEvidenceItem) int {
		if c := cmp.Compare(a.Priority.Rank(), b.Priority.Rank()); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.Scope), string(b.Scope)); c != 0 {
			return c
		}
		if c := CompareEvidenceTargetRef(a.TargetRef, b.TargetRef); c != 0 {
			return c
		}
		if c := strings.Compare(a.FieldPath, b.FieldPath); c != 0 {
			return c
		}
		return strings.Compare(string(a.Code), string(b.Code))
	})
}

// DiscoverMissingEvidenceResult is returned by DiscoverMissingEvidence.
type DiscoverMissingEvidenceResult struct {
	AsOf     string                 `json:"asOf"`
	Complete bool                   `json:"complete"`
	Summary  MissingEvidenceSummary `json:"summary"`
	Items    []MissingEvidenceItem  `json:"items"`
}

// UnmarshalJSON strictly decodes DiscoverMissingEvidenceResult.
func (r *DiscoverMissingEvidenceResult) UnmarshalJSON(raw []byte) error {
	var wire struct {
		AsOf     string                 `json:"asOf"`
		Complete bool                   `json:"complete"`
		Summary  MissingEvidenceSummary `json:"summary"`
		Items    json.RawMessage        `json:"items"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return err
	}
	items, err := decodeStrictObjectSlice[MissingEvidenceItem](wire.Items)
	if err != nil {
		return contractjson.At("items", err)
	}
	*r = DiscoverMissingEvidenceResult{
		AsOf:     wire.AsOf,
		Complete: wire.Complete,
		Summary:  wire.Summary,
		Items:    items,
	}
	return nil
}

// --- Package-internal validation & decoding helpers ---

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func canonicalizeEvidenceTargetRefs(field string, refs []EvidenceTargetRef, maxCount int) ([]EvidenceTargetRef, error) {
	if len(refs) == 0 {
		return nil, nil
	}
	if len(refs) > maxCount {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d entries", field, maxCount))
	}
	seen := make(map[EvidenceTargetRef]struct{}, len(refs))
	out := make([]EvidenceTargetRef, 0, len(refs))
	for i, ref := range refs {
		canon, err := ParseEvidenceTargetRef(string(ref))
		if err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[canon]; dup {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate targetRef %q", canon)))
		}
		seen[canon] = struct{}{}
		out = append(out, canon)
	}
	SortEvidenceTargetRefs(out)
	return slices.Clip(out), nil
}

func canonicalizeEvidenceFieldPaths(field string, paths []string, maxCount int) ([]string, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	if len(paths) > maxCount {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d entries", field, maxCount))
	}
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for i, p := range paths {
		if err := ValidateEvidenceFieldPath(p); err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[p]; dup {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate fieldPath %q", p)))
		}
		seen[p] = struct{}{}
		out = append(out, p)
	}
	slices.Sort(out)
	return slices.Clip(out), nil
}

func canonicalizeEvidenceTextSlice(field string, values []string, maxCount, maxBytes int) ([]string, error) {
	if len(values) == 0 {
		return nil, nil
	}
	if len(values) > maxCount {
		return nil, contractjson.At(field, fmt.Errorf("%s exceeds maximum of %d entries", field, maxCount))
	}
	out := make([]string, 0, len(values))
	for i, v := range values {
		trimmed, err := normalizeBoundedSingleLine(strconv.Itoa(i), v, maxBytes)
		if err != nil {
			return nil, contractjson.At(field, err)
		}
		if err := ValidateNoCredentialMaterial("", trimmed); err != nil {
			return nil, contractjson.At(field, contractjson.At(strconv.Itoa(i), err))
		}
		out = append(out, trimmed)
	}
	return slices.Clip(out), nil
}

func decodeStrictVersionedEnvelope[T any](raw json.RawMessage) (VersionedEnvelope[T], error) {
	var wire struct {
		SchemaVersion int            `json:"schemaVersion"`
		Revision      Revision       `json:"revision"`
		Status        EnvelopeStatus `json:"status"`
		EffectiveAt   string         `json:"effectiveAt"`
		RecordedAt    string         `json:"recordedAt"`
		ActorEntityID *string        `json:"actorEntityId,omitempty"`
		SourceDocID   *string        `json:"sourceDocId,omitempty"`
		ProposalID    *string        `json:"proposalId,omitempty"`
		Payload       T              `json:"payload"`
	}
	if err := contractjson.Object(raw, &wire); err != nil {
		return VersionedEnvelope[T]{}, err
	}
	actorID, err := decodeOptionalNonblankString("actorEntityId", wire.ActorEntityID)
	if err != nil {
		return VersionedEnvelope[T]{}, err
	}
	sourceDocID, err := decodeOptionalNonblankString("sourceDocId", wire.SourceDocID)
	if err != nil {
		return VersionedEnvelope[T]{}, err
	}
	proposalID, err := decodeOptionalNonblankString("proposalId", wire.ProposalID)
	if err != nil {
		return VersionedEnvelope[T]{}, err
	}
	return VersionedEnvelope[T]{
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

func decodeStrictVersionedEnvelopeSlice[T any](raw json.RawMessage) ([]VersionedEnvelope[T], error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, nil
	}
	if trimmed[0] != '[' {
		return nil, contractjson.Invalid(errors.New("expected a JSON array"))
	}
	var items []json.RawMessage
	if err := json.Unmarshal(trimmed, &items); err != nil {
		return nil, contractjson.Invalid(err)
	}
	out := make([]VersionedEnvelope[T], 0, len(items))
	for i, item := range items {
		env, err := decodeStrictVersionedEnvelope[T](item)
		if err != nil {
			return nil, contractjson.At(strconv.Itoa(i), err)
		}
		out = append(out, env)
	}
	return out, nil
}
