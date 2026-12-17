package planning

import (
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
	// MaxDocumentIDChars caps DocumentRef, AdvisorContact, and provenance IDs
	// to match C0's 128-character provenance bound.
	MaxDocumentIDChars = 128
	// MaxDocumentURIBytes caps local file:/// URIs in UTF-8 bytes.
	MaxDocumentURIBytes = 2048
	// MaxAdvisorNotesBytes caps AdvisorContact.Notes in UTF-8 bytes.
	MaxAdvisorNotesBytes = 4096
	// MaxDocumentTextBytes caps free-text metadata fields (title, name, firm,
	// email, phone) in UTF-8 bytes.
	MaxDocumentTextBytes = 256
	// MaxDocumentLinkedRefs caps canonical C1 AssetRef links per record.
	MaxDocumentLinkedRefs = 100
	// DocumentSHA256HexLen is the exact lowercase hexadecimal length of a SHA-256 digest.
	DocumentSHA256HexLen = 64
	// MinDocumentTaxYear is the smallest valid 4-digit positive tax year.
	MinDocumentTaxYear = 1000
	// MaxDocumentTaxYear is the largest valid 4-digit positive tax year.
	MaxDocumentTaxYear = 9999
)

// ValidateLocalDocumentURI validates raw purely as a UTF-8 string with zero
// filesystem or network access. It accepts portable absolute file:///... URIs
// with an empty authority (including Windows drive paths such as
// file:///C:/...) up to MaxDocumentURIBytes UTF-8 bytes, and rejects remote
// authorities, UNC paths (including percent-decoded double-leading slashes),
// non-file schemes, queries, fragments, raw or encoded traversal segments
// ('.' and '..'), control characters, decoded backslashes, and invalid UTF-8.
func ValidateLocalDocumentURI(raw string) error {
	if raw == "" {
		return contractjson.Invalid(errors.New("uri must be nonempty"))
	}
	if !utf8.ValidString(raw) {
		return contractjson.Invalid(errors.New("uri must be valid UTF-8"))
	}
	if len(raw) > MaxDocumentURIBytes {
		return contractjson.Invalid(fmt.Errorf("uri exceeds %d UTF-8 bytes", MaxDocumentURIBytes))
	}
	if strings.TrimSpace(raw) != raw {
		return contractjson.Invalid(errors.New("uri must not have surrounding whitespace"))
	}
	for _, r := range raw {
		if r == 0 || unicode.IsControl(r) {
			return contractjson.Invalid(errors.New("uri must not contain control characters"))
		}
		if unicode.IsSpace(r) {
			return contractjson.Invalid(errors.New("uri must not contain unencoded whitespace"))
		}
		if r == '?' || r == '#' {
			return contractjson.Invalid(errors.New("uri must not contain query or fragment"))
		}
		if r == '\\' {
			return contractjson.Invalid(errors.New("uri must not contain backslashes"))
		}
	}

	schemeEnd := strings.IndexByte(raw, ':')
	if schemeEnd <= 0 {
		return contractjson.Invalid(errors.New("uri must use portable absolute file:/// scheme with empty authority"))
	}
	scheme := raw[:schemeEnd]
	if scheme != "file" {
		return contractjson.Invalid(fmt.Errorf("uri scheme %q is unsupported; must use portable file:///", scheme))
	}
	if !strings.HasPrefix(raw, "file://") {
		return contractjson.Invalid(errors.New("uri must use portable absolute file:/// scheme with empty authority"))
	}
	if !strings.HasPrefix(raw, "file:///") {
		return contractjson.Invalid(errors.New("uri must have an empty authority (remote authorities are forbidden)"))
	}

	rawPath := raw[len("file:///"):]
	if rawPath == "" {
		return contractjson.Invalid(errors.New("uri path must be nonempty"))
	}
	if strings.HasPrefix(rawPath, "/") {
		return contractjson.Invalid(errors.New("uri must not use UNC or double-leading slashes"))
	}

	segments := strings.Split(rawPath, "/")
	for i, seg := range segments {
		if seg == "" {
			return contractjson.Invalid(errors.New("uri must not contain empty path segments or trailing slashes"))
		}
		decoded, err := percentDecodeURISegment(seg)
		if err != nil {
			return contractjson.Invalid(err)
		}
		if decoded == "." || decoded == ".." {
			return contractjson.Invalid(errors.New("uri must not contain traversal segments '.' or '..'"))
		}
		if i == 0 && len(segments) == 1 && isWindowsDriveSegment(decoded) {
			return contractjson.Invalid(errors.New("Windows file:/// uri must include a path after the drive letter"))
		}
	}
	return nil
}

func fromAnyHex(b byte) (byte, bool) {
	switch {
	case '0' <= b && b <= '9':
		return b - '0', true
	case 'a' <= b && b <= 'f':
		return b - 'a' + 10, true
	case 'A' <= b && b <= 'F':
		return b - 'A' + 10, true
	default:
		return 0, false
	}
}

func percentDecodeURISegment(seg string) (string, error) {
	buf := make([]byte, 0, len(seg))
	for i := 0; i < len(seg); i++ {
		if seg[i] != '%' {
			buf = append(buf, seg[i])
			continue
		}
		if i+2 >= len(seg) {
			return "", errors.New("uri has truncated percent-encoding")
		}
		hi, okHi := fromAnyHex(seg[i+1])
		lo, okLo := fromAnyHex(seg[i+2])
		if !okHi || !okLo {
			return "", errors.New("uri has invalid percent-encoding")
		}
		buf = append(buf, (hi<<4)|lo)
		i += 2
	}
	if !utf8.Valid(buf) {
		return "", errors.New("decoded uri must be valid UTF-8")
	}
	decoded := string(buf)
	for _, r := range decoded {
		if r == 0 || unicode.IsControl(r) {
			return "", errors.New("decoded uri must not contain control characters")
		}
		if r == '\\' {
			return "", errors.New("decoded uri must not contain backslashes")
		}
		if r == '/' {
			return "", errors.New("decoded uri must not contain encoded path separators")
		}
	}
	return decoded, nil
}

func isWindowsDriveSegment(seg string) bool {
	return len(seg) == 2 && (('A' <= seg[0] && seg[0] <= 'Z') || ('a' <= seg[0] && seg[0] <= 'z')) && seg[1] == ':'
}

// ValidateDocumentSHA256 verifies that digest is exactly 64 lowercase ASCII
// hexadecimal characters.
func ValidateDocumentSHA256(digest string) error {
	if len(digest) != DocumentSHA256HexLen {
		return contractjson.Invalid(fmt.Errorf("sha256 must be exactly %d lowercase hexadecimal characters", DocumentSHA256HexLen))
	}
	for i := 0; i < len(digest); i++ {
		b := digest[i]
		if !((b >= '0' && b <= '9') || (b >= 'a' && b <= 'f')) {
			return contractjson.Invalid(fmt.Errorf("sha256 must contain only lowercase hexadecimal characters [0-9a-f]"))
		}
	}
	return nil
}

// ValidateDocumentID checks that id is nonempty, valid UTF-8, has no
// surrounding whitespace or control characters, and is at most
// MaxDocumentIDChars Unicode characters.
func ValidateDocumentID(id string) error {
	if id == "" {
		return contractjson.Invalid(errors.New("id must be nonempty"))
	}
	if !utf8.ValidString(id) {
		return contractjson.Invalid(errors.New("id must be valid UTF-8"))
	}
	if strings.TrimSpace(id) != id {
		return contractjson.Invalid(errors.New("id must not have surrounding whitespace"))
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return contractjson.Invalid(errors.New("id must not contain control characters"))
	}
	if utf8.RuneCountInString(id) > MaxDocumentIDChars {
		return contractjson.Invalid(fmt.Errorf("id must be at most %d characters", MaxDocumentIDChars))
	}
	return nil
}

// ValidateDocumentUTCInstant parses ts as a strict UTC RFC3339 or RFC3339Nano
// instant (uppercase 'T' and trailing 'Z').
func ValidateDocumentUTCInstant(ts string) (time.Time, error) {
	if ts == "" {
		return time.Time{}, contractjson.Invalid(errors.New("timestamp must be nonempty"))
	}
	if !strings.HasSuffix(ts, "Z") {
		return time.Time{}, contractjson.Invalid(fmt.Errorf("timestamp %q must be a UTC RFC3339 instant ending in 'Z'", ts))
	}
	parsed, err := storage.ValidateRecordedAt(ts)
	if err != nil {
		return time.Time{}, contractjson.Invalid(err)
	}
	return parsed, nil
}

func validateDocumentCivilDate(date string) error {
	if err := storage.ValidateEffectiveAt(date); err != nil {
		return contractjson.Invalid(err)
	}
	return nil
}

func validateDocumentText(field, value string, required bool, maxBytes int, allowMultiline bool) error {
	if value == "" {
		if required {
			return contractjson.At(field, fmt.Errorf("%s must be nonempty", field))
		}
		return nil
	}
	if !utf8.ValidString(value) {
		return contractjson.At(field, fmt.Errorf("%s must be valid UTF-8", field))
	}
	if strings.TrimSpace(value) != value {
		return contractjson.At(field, fmt.Errorf("%s must not have surrounding whitespace", field))
	}
	for _, r := range value {
		if r == 0 {
			return contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
		}
		if allowMultiline && (r == '\n' || r == '\t') {
			continue
		}
		if unicode.IsControl(r) {
			return contractjson.At(field, fmt.Errorf("%s must not contain control characters", field))
		}
	}
	if len(value) > maxBytes {
		return contractjson.At(field, fmt.Errorf("%s exceeds %d UTF-8 bytes", field, maxBytes))
	}
	return nil
}

func validateOptionalProvenanceID(field, value string) error {
	if value == "" {
		return nil
	}
	if err := ValidateDocumentID(value); err != nil {
		return contractjson.At(field, err)
	}
	return nil
}

func validateTaxYearValue(year int) error {
	if year < MinDocumentTaxYear || year > MaxDocumentTaxYear {
		return contractjson.Invalid(fmt.Errorf("taxYear must be a 4-digit positive integer between %d and %d", MinDocumentTaxYear, MaxDocumentTaxYear))
	}
	return nil
}

// canonicalizeDocumentLinkedRefs validates every link using C1's ParseAssetRef,
// enforces uniqueness and the 100-link cap, and returns a non-nil copy sorted
// in canonical AssetRef byte order.
func canonicalizeDocumentLinkedRefs(refs []AssetRef) ([]AssetRef, error) {
	if len(refs) > MaxDocumentLinkedRefs {
		return nil, contractjson.At("linkedRefs", fmt.Errorf("linkedRefs exceeds maximum of %d links", MaxDocumentLinkedRefs))
	}
	if len(refs) == 0 {
		return []AssetRef{}, nil
	}
	seen := make(map[AssetRef]struct{}, len(refs))
	out := make([]AssetRef, 0, len(refs))
	for i, ref := range refs {
		canonical, err := ParseAssetRef(string(ref))
		if err != nil {
			return nil, contractjson.At("linkedRefs", contractjson.At(strconv.Itoa(i), err))
		}
		if _, dup := seen[canonical]; dup {
			return nil, contractjson.At("linkedRefs", contractjson.At(strconv.Itoa(i), fmt.Errorf("duplicate linkedRef %q", canonical)))
		}
		seen[canonical] = struct{}{}
		out = append(out, canonical)
	}
	SortAssetRefs(out)
	return slices.Clip(out), nil
}
