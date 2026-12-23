package planning

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/internal/contractjson"
)

// SourceTargetKind identifies the canonical lowercase prefix of a SourceTargetRef.
// It covers all 8 canonical household data-source binding targets without
// mutating AssetRefKind's 7 invariants.
type SourceTargetKind string

const (
	SourceTargetBank     SourceTargetKind = "bank"
	SourceTargetCard     SourceTargetKind = "card"
	SourceTargetAccount  SourceTargetKind = "account"
	SourceTargetLoan     SourceTargetKind = "loan"
	SourceTargetProperty SourceTargetKind = "property"
	SourceTargetOther    SourceTargetKind = "other"
	SourceTargetGrant    SourceTargetKind = "grant"
	SourceTargetEntity   SourceTargetKind = "entity"
)

// IsValid reports whether k is one of the 8 canonical SourceTargetKind values.
func (k SourceTargetKind) IsValid() bool {
	switch k {
	case SourceTargetBank,
		SourceTargetCard,
		SourceTargetAccount,
		SourceTargetLoan,
		SourceTargetProperty,
		SourceTargetOther,
		SourceTargetGrant,
		SourceTargetEntity:
		return true
	default:
		return false
	}
}

// String returns the canonical lowercase prefix string.
func (k SourceTargetKind) String() string { return string(k) }

// ToAssetRefKind returns the byte-identical AssetRefKind for the 5 kinds shared
// with C1 AssetRef (account, property, other, grant, entity), or ("", false)
// for bank, card, and loan.
func (k SourceTargetKind) ToAssetRefKind() (AssetRefKind, bool) {
	switch k {
	case SourceTargetAccount:
		return AssetRefAccount, true
	case SourceTargetProperty:
		return AssetRefProperty, true
	case SourceTargetOther:
		return AssetRefOther, true
	case SourceTargetGrant:
		return AssetRefGrant, true
	case SourceTargetEntity:
		return AssetRefEntity, true
	default:
		return "", false
	}
}

// SourceTargetRef is a canonical lossless typed household binding reference
// encoded as "<kind>:<encoded-id>". ASCII unreserved bytes ([A-Za-z0-9._~-])
// are emitted literally and every other UTF-8 byte is percent-encoded as
// uppercase %HH, matching AssetRef percent-encoding conventions.
type SourceTargetRef string

func validateSourceTargetRefID(id string) error {
	if id == "" {
		return errors.New("source target reference ID must be nonempty")
	}
	if !utf8.ValidString(id) {
		return errors.New("source target reference ID must be valid UTF-8")
	}
	if strings.TrimSpace(id) != id {
		return errors.New("source target reference ID must not have surrounding whitespace")
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errors.New("source target reference ID must not contain control characters")
	}
	return nil
}

func encodePercentUnreserved(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if isAssetRefUnreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(upperHexDigits[c>>4])
			b.WriteByte(upperHexDigits[c&0x0F])
		}
	}
	return b.String()
}

// FormatSourceTargetRef constructs a canonical SourceTargetRef from a kind
// prefix and raw ID. It emits ASCII [A-Za-z0-9._~-] literally and every other
// UTF-8 byte as uppercase %HH, rejecting unknown kinds, empty IDs, malformed
// UTF-8, control characters, and surrounding whitespace.
func FormatSourceTargetRef(kind SourceTargetKind, id string) (SourceTargetRef, error) {
	if !kind.IsValid() {
		return "", contractjson.Invalid(fmt.Errorf("source target kind %q must be bank, card, account, loan, property, other, grant, or entity", kind))
	}
	if err := validateSourceTargetRefID(id); err != nil {
		return "", contractjson.Invalid(err)
	}
	return SourceTargetRef(string(kind) + ":" + encodePercentUnreserved(id)), nil
}

// ParseSourceTargetRef validates and returns a canonical SourceTargetRef
// string. It decodes percent-escapes exactly once and rejects malformed UTF-8,
// control characters, surrounding ID whitespace, empty IDs, unknown or
// non-lowercase prefixes, extra raw colons, escaped unreserved bytes, lowercase
// hex escapes, and any other noncanonical spelling.
func ParseSourceTargetRef(raw string) (SourceTargetRef, error) {
	ref, _, _, err := parseSourceTargetRefParts(raw)
	if err != nil {
		return "", err
	}
	return ref, nil
}

func parseSourceTargetRefParts(raw string) (SourceTargetRef, SourceTargetKind, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", "", contractjson.Invalid(errors.New("source target reference must be valid UTF-8"))
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", "", contractjson.Invalid(errors.New("source target reference must have format <kind>:<encoded-id>"))
	}
	kind := SourceTargetKind(prefix)
	if !kind.IsValid() {
		return "", "", "", contractjson.Invalid(fmt.Errorf("source target reference prefix %q must be bank, card, account, loan, property, other, grant, or entity", prefix))
	}
	if encoded == "" {
		return "", "", "", contractjson.Invalid(errors.New("source target reference ID must be nonempty"))
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case c == ':':
			return "", "", "", contractjson.Invalid(errors.New("source target reference must not contain extra raw colons; encode ':' as %3A"))
		case isAssetRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return "", "", "", contractjson.Invalid(errors.New("source target reference has truncated percent-encoding"))
			}
			hi, okHi := fromUpperHex(encoded[i+1])
			lo, okLo := fromUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return "", "", "", contractjson.Invalid(errors.New("source target reference percent-encoding must use uppercase hexadecimal %HH"))
			}
			val := (hi << 4) | lo
			if isAssetRefUnreserved(val) {
				return "", "", "", contractjson.Invalid(fmt.Errorf("source target reference must not percent-encode unreserved byte %%%c%c", encoded[i+1], encoded[i+2]))
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return "", "", "", contractjson.Invalid(fmt.Errorf("source target reference contains unencoded non-unreserved byte 0x%02X", c))
		}
	}
	if !utf8.Valid(decoded) {
		return "", "", "", contractjson.Invalid(errors.New("source target reference decoded ID must be valid UTF-8"))
	}
	id := string(decoded)
	if err := validateSourceTargetRefID(id); err != nil {
		return "", "", "", contractjson.Invalid(err)
	}
	return SourceTargetRef(raw), kind, id, nil
}

// Split validates r and returns its canonical kind prefix and single-decoded ID.
func (r SourceTargetRef) Split() (SourceTargetKind, string, error) {
	_, kind, id, err := parseSourceTargetRefParts(string(r))
	return kind, id, err
}

// Kind returns the validated SourceTargetKind prefix, or "" if r is invalid.
func (r SourceTargetRef) Kind() SourceTargetKind {
	_, kind, _, err := parseSourceTargetRefParts(string(r))
	if err != nil {
		return ""
	}
	return kind
}

// ID validates r and returns its single-decoded raw identifier.
func (r SourceTargetRef) ID() (string, error) {
	_, _, id, err := parseSourceTargetRefParts(string(r))
	return id, err
}

// IsValid reports whether r is a valid canonical SourceTargetRef.
func (r SourceTargetRef) IsValid() bool {
	_, _, _, err := parseSourceTargetRefParts(string(r))
	return err == nil
}

// IsEmpty reports whether r is the empty string.
func (r SourceTargetRef) IsEmpty() bool { return r == "" }

// String returns the raw canonical reference string.
func (r SourceTargetRef) String() string { return string(r) }

// Equal reports whether r and other are both valid canonical SourceTargetRefs
// referring to the exact same canonical reference.
func (r SourceTargetRef) Equal(other SourceTargetRef) bool {
	a, err := ParseSourceTargetRef(string(r))
	if err != nil {
		return false
	}
	b, err := ParseSourceTargetRef(string(other))
	if err != nil {
		return false
	}
	return a == b
}

// AssetRef converts r into a byte-identical C1 AssetRef when r is valid and
// uses one of the 5 shared kinds (account, property, other, grant, entity).
func (r SourceTargetRef) AssetRef() (AssetRef, bool) {
	canon, kind, _, err := parseSourceTargetRefParts(string(r))
	if err != nil {
		return "", false
	}
	if _, ok := kind.ToAssetRefKind(); !ok {
		return "", false
	}
	return AssetRef(canon), true
}

// CompareSourceTargetRef orders two SourceTargetRefs by canonical
// lexicographical byte order.
func CompareSourceTargetRef(a, b SourceTargetRef) int {
	return strings.Compare(string(a), string(b))
}

// SortSourceTargetRefs sorts refs in ascending canonical SourceTargetRef order.
func SortSourceTargetRefs(refs []SourceTargetRef) {
	slices.SortFunc(refs, CompareSourceTargetRef)
}

// MarshalJSON validates r as a canonical SourceTargetRef and encodes it as a JSON string.
func (r SourceTargetRef) MarshalJSON() ([]byte, error) {
	canonical, err := ParseSourceTargetRef(string(r))
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(canonical))
}

// UnmarshalJSON decodes a JSON string and validates that it is a canonical SourceTargetRef.
func (r *SourceTargetRef) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("source target reference must be a canonical JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(fmt.Errorf("invalid source target reference string: %w", err))
	}
	canonical, err := ParseSourceTargetRef(raw)
	if err != nil {
		return err
	}
	*r = canonical
	return nil
}
