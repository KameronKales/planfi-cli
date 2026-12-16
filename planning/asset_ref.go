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

// AssetRefKind identifies the canonical lowercase prefix of an AssetRef.
type AssetRefKind string

const (
	AssetRefAccount  AssetRefKind = "account"
	AssetRefProperty AssetRefKind = "property"
	AssetRefPolicy   AssetRefKind = "policy"
	AssetRefGrant    AssetRefKind = "grant"
	AssetRefOther    AssetRefKind = "other"
	AssetRefEntity   AssetRefKind = "entity"
	AssetRefDoc      AssetRefKind = "doc"
)

// IsValid reports whether k is one of the seven canonical AssetRef prefixes.
func (k AssetRefKind) IsValid() bool {
	switch k {
	case AssetRefAccount, AssetRefProperty, AssetRefPolicy, AssetRefGrant, AssetRefOther, AssetRefEntity, AssetRefDoc:
		return true
	default:
		return false
	}
}

// IsAsset reports whether k identifies an ownable asset target (account,
// property, policy, grant, or other) rather than an entity or supporting doc.
func (k AssetRefKind) IsAsset() bool {
	switch k {
	case AssetRefAccount, AssetRefProperty, AssetRefPolicy, AssetRefGrant, AssetRefOther:
		return true
	default:
		return false
	}
}

// IsNativeAsset reports whether k resolves against a native household inventory
// collection (account, property, or grant).
func (k AssetRefKind) IsNativeAsset() bool {
	switch k {
	case AssetRefAccount, AssetRefProperty, AssetRefGrant:
		return true
	default:
		return false
	}
}

// IsDeclaredAsset reports whether k identifies a household-declared external
// asset (policy or other).
func (k AssetRefKind) IsDeclaredAsset() bool {
	return k == AssetRefPolicy || k == AssetRefOther
}

// String returns the canonical lowercase prefix string.
func (k AssetRefKind) String() string { return string(k) }

// AssetRef is a canonical lossless typed household reference encoded as
// "<kind>:<encoded-id>". ASCII unreserved bytes ([A-Za-z0-9._~-]) are emitted
// literally and every other UTF-8 byte is percent-encoded as uppercase %HH.
type AssetRef string

const upperHexDigits = "0123456789ABCDEF"

func isAssetRefUnreserved(b byte) bool {
	return ('A' <= b && b <= 'Z') ||
		('a' <= b && b <= 'z') ||
		('0' <= b && b <= '9') ||
		b == '-' || b == '.' || b == '_' || b == '~'
}

func fromUpperHex(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func validateAssetRefID(id string) error {
	if id == "" {
		return errors.New("asset reference ID must be nonempty")
	}
	if !utf8.ValidString(id) {
		return errors.New("asset reference ID must be valid UTF-8")
	}
	if strings.TrimSpace(id) != id {
		return errors.New("asset reference ID must not have surrounding whitespace")
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errors.New("asset reference ID must not contain control characters")
	}
	return nil
}

// FormatAssetRef constructs a canonical AssetRef from a kind prefix and raw ID.
// It emits ASCII [A-Za-z0-9._~-] literally and every other UTF-8 byte as
// uppercase %HH, rejecting unknown kinds, empty IDs, malformed UTF-8, control
// characters, and surrounding whitespace.
func FormatAssetRef(kind AssetRefKind, id string) (AssetRef, error) {
	if !kind.IsValid() {
		return "", contractjson.Invalid(fmt.Errorf("asset reference kind %q must be account, property, policy, grant, other, entity, or doc", kind))
	}
	if err := validateAssetRefID(id); err != nil {
		return "", contractjson.Invalid(err)
	}
	var b strings.Builder
	b.Grow(len(kind) + 1 + len(id))
	b.WriteString(string(kind))
	b.WriteByte(':')
	for i := 0; i < len(id); i++ {
		c := id[i]
		if isAssetRefUnreserved(c) {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(upperHexDigits[c>>4])
			b.WriteByte(upperHexDigits[c&0x0F])
		}
	}
	return AssetRef(b.String()), nil
}

// ParseAssetRef validates and returns a canonical AssetRef string. It decodes
// percent-escapes exactly once and rejects malformed UTF-8, control characters,
// surrounding ID whitespace, empty IDs, unknown or non-lowercase prefixes,
// extra raw colons, escaped unreserved bytes, lowercase hex escapes, and any
// other noncanonical spelling.
func ParseAssetRef(raw string) (AssetRef, error) {
	ref, _, _, err := parseAssetRefParts(raw)
	if err != nil {
		return "", err
	}
	return ref, nil
}

func parseAssetRefParts(raw string) (AssetRef, AssetRefKind, string, error) {
	if !utf8.ValidString(raw) {
		return "", "", "", contractjson.Invalid(errors.New("asset reference must be valid UTF-8"))
	}
	prefix, encoded, ok := strings.Cut(raw, ":")
	if !ok {
		return "", "", "", contractjson.Invalid(errors.New("asset reference must have format <kind>:<encoded-id>"))
	}
	kind := AssetRefKind(prefix)
	if !kind.IsValid() {
		return "", "", "", contractjson.Invalid(fmt.Errorf("asset reference prefix %q must be account, property, policy, grant, other, entity, or doc", prefix))
	}
	if encoded == "" {
		return "", "", "", contractjson.Invalid(errors.New("asset reference ID must be nonempty"))
	}
	decoded := make([]byte, 0, len(encoded))
	for i := 0; i < len(encoded); i++ {
		c := encoded[i]
		switch {
		case c == ':':
			return "", "", "", contractjson.Invalid(errors.New("asset reference must not contain extra raw colons; encode ':' as %3A"))
		case isAssetRefUnreserved(c):
			decoded = append(decoded, c)
		case c == '%':
			if i+2 >= len(encoded) {
				return "", "", "", contractjson.Invalid(errors.New("asset reference has truncated percent-encoding"))
			}
			hi, okHi := fromUpperHex(encoded[i+1])
			lo, okLo := fromUpperHex(encoded[i+2])
			if !okHi || !okLo {
				return "", "", "", contractjson.Invalid(errors.New("asset reference percent-encoding must use uppercase hexadecimal %HH"))
			}
			val := (hi << 4) | lo
			if isAssetRefUnreserved(val) {
				return "", "", "", contractjson.Invalid(fmt.Errorf("asset reference must not percent-encode unreserved byte %%%c%c", encoded[i+1], encoded[i+2]))
			}
			decoded = append(decoded, val)
			i += 2
		default:
			return "", "", "", contractjson.Invalid(fmt.Errorf("asset reference contains unencoded non-unreserved byte 0x%02X", c))
		}
	}
	if !utf8.Valid(decoded) {
		return "", "", "", contractjson.Invalid(errors.New("asset reference decoded ID must be valid UTF-8"))
	}
	id := string(decoded)
	if err := validateAssetRefID(id); err != nil {
		return "", "", "", contractjson.Invalid(err)
	}
	return AssetRef(raw), kind, id, nil
}

// Split validates r and returns its canonical kind prefix and single-decoded ID.
func (r AssetRef) Split() (AssetRefKind, string, error) {
	_, kind, id, err := parseAssetRefParts(string(r))
	return kind, id, err
}

// Kind returns the validated AssetRefKind prefix, or "" if r is invalid.
func (r AssetRef) Kind() AssetRefKind {
	_, kind, _, err := parseAssetRefParts(string(r))
	if err != nil {
		return ""
	}
	return kind
}

// ID validates r and returns its single-decoded raw identifier.
func (r AssetRef) ID() (string, error) {
	_, _, id, err := parseAssetRefParts(string(r))
	return id, err
}

// IsValid reports whether r is a valid canonical AssetRef.
func (r AssetRef) IsValid() bool {
	_, _, _, err := parseAssetRefParts(string(r))
	return err == nil
}

// IsEmpty reports whether r is the empty string.
func (r AssetRef) IsEmpty() bool { return r == "" }

// String returns the raw canonical reference string.
func (r AssetRef) String() string { return string(r) }

// Equal reports whether r and other are both valid canonical AssetRefs referring
// to the exact same canonical reference.
func (r AssetRef) Equal(other AssetRef) bool {
	a, err := ParseAssetRef(string(r))
	if err != nil {
		return false
	}
	b, err := ParseAssetRef(string(other))
	if err != nil {
		return false
	}
	return a == b
}

// CompareAssetRef orders two AssetRefs by canonical lexicographical order.
func CompareAssetRef(a, b AssetRef) int {
	return strings.Compare(string(a), string(b))
}

// SortAssetRefs sorts refs in ascending canonical AssetRef order.
func SortAssetRefs(refs []AssetRef) {
	slices.SortFunc(refs, CompareAssetRef)
}

// MarshalJSON validates r as a canonical AssetRef and encodes it as a JSON string.
func (r AssetRef) MarshalJSON() ([]byte, error) {
	canonical, err := ParseAssetRef(string(r))
	if err != nil {
		return nil, err
	}
	return json.Marshal(string(canonical))
}

// UnmarshalJSON decodes a JSON string and validates that it is a canonical AssetRef.
func (r *AssetRef) UnmarshalJSON(data []byte) error {
	trimmed := bytes.Trim(data, " \t\r\n")
	if len(trimmed) == 0 || trimmed[0] != '"' {
		return contractjson.Invalid(errors.New("asset reference must be a canonical JSON string"))
	}
	var raw string
	if err := json.Unmarshal(trimmed, &raw); err != nil {
		return contractjson.Invalid(fmt.Errorf("invalid asset reference string: %w", err))
	}
	canonical, err := ParseAssetRef(raw)
	if err != nil {
		return err
	}
	*r = canonical
	return nil
}
