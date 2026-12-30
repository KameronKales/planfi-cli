package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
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
