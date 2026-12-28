package storage

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	// MaxDocumentIDChars caps DocumentRef, AdvisorContact, and provenance IDs
	// to match C0's 128-character provenance bound.
	MaxDocumentIDChars = 128
	// MaxDocumentURIBytes caps local file:/// URIs in UTF-8 bytes.
	MaxDocumentURIBytes = 2048
)

// ParseLocalDocumentURISegments validates raw purely as a UTF-8 string with
// zero filesystem or network access and returns the percent-decoded path
// segments. It accepts portable absolute file:///... URIs with an empty
// authority (including Windows drive paths such as file:///C:/...) up to
// MaxDocumentURIBytes UTF-8 bytes, and rejects remote authorities, UNC paths
// (including percent-decoded double-leading slashes), non-file schemes,
// queries, fragments, raw or encoded traversal segments ('.' and '..'),
// control characters, decoded backslashes, and invalid UTF-8.
func ParseLocalDocumentURISegments(raw string) ([]string, error) {
	if raw == "" {
		return nil, errors.New("uri must be nonempty")
	}
	if !utf8.ValidString(raw) {
		return nil, errors.New("uri must be valid UTF-8")
	}
	if len(raw) > MaxDocumentURIBytes {
		return nil, fmt.Errorf("uri exceeds %d UTF-8 bytes", MaxDocumentURIBytes)
	}
	if strings.TrimSpace(raw) != raw {
		return nil, errors.New("uri must not have surrounding whitespace")
	}
	for _, r := range raw {
		if r == 0 || unicode.IsControl(r) {
			return nil, errors.New("uri must not contain control characters")
		}
		if unicode.IsSpace(r) {
			return nil, errors.New("uri must not contain unencoded whitespace")
		}
		if r == '?' || r == '#' {
			return nil, errors.New("uri must not contain query or fragment")
		}
		if r == '\\' {
			return nil, errors.New("uri must not contain backslashes")
		}
	}

	schemeEnd := strings.IndexByte(raw, ':')
	if schemeEnd <= 0 {
		return nil, errors.New("uri must use portable absolute file:/// scheme with empty authority")
	}
	scheme := raw[:schemeEnd]
	if scheme != "file" {
		return nil, fmt.Errorf("uri scheme %q is unsupported; must use portable file:///", scheme)
	}
	if !strings.HasPrefix(raw, "file://") {
		return nil, errors.New("uri must use portable absolute file:/// scheme with empty authority")
	}
	if !strings.HasPrefix(raw, "file:///") {
		return nil, errors.New("uri must have an empty authority (remote authorities are forbidden)")
	}

	rawPath := raw[len("file:///"):]
	if rawPath == "" {
		return nil, errors.New("uri path must be nonempty")
	}
	if strings.HasPrefix(rawPath, "/") {
		return nil, errors.New("uri must not use UNC or double-leading slashes")
	}

	segments := strings.Split(rawPath, "/")
	decodedSegments := make([]string, 0, len(segments))
	for i, seg := range segments {
		if seg == "" {
			return nil, errors.New("uri must not contain empty path segments or trailing slashes")
		}
		decoded, err := percentDecodeDocumentURISegment(seg)
		if err != nil {
			return nil, err
		}
		if decoded == "." || decoded == ".." {
			return nil, errors.New("uri must not contain traversal segments '.' or '..'")
		}
		if i == 0 && len(segments) == 1 && isWindowsDriveDocumentSegment(decoded) {
			return nil, errors.New("Windows file:/// uri must include a path after the drive letter")
		}
		decodedSegments = append(decodedSegments, decoded)
	}
	return decodedSegments, nil
}

// ValidateLocalDocumentURI validates raw purely as a UTF-8 local file:/// URI
// with zero filesystem or network access.
func ValidateLocalDocumentURI(raw string) error {
	_, err := ParseLocalDocumentURISegments(raw)
	return err
}

// ValidateLocalPDFDocumentURI validates raw as a canonical local file:/// URI
// with zero I/O and requires the decoded final path component to have a
// case-insensitive ".pdf" extension.
func ValidateLocalPDFDocumentURI(raw string) error {
	segments, err := ParseLocalDocumentURISegments(raw)
	if err != nil {
		return err
	}
	last := segments[len(segments)-1]
	if len(last) <= len(".pdf") || !strings.EqualFold(last[len(last)-len(".pdf"):], ".pdf") {
		return errors.New("uri final path component must have a .pdf extension")
	}
	return nil
}

// ValidateDocumentID checks that id is nonempty, valid UTF-8, has no
// surrounding whitespace or control characters, and is at most
// MaxDocumentIDChars Unicode characters.
func ValidateDocumentID(id string) error {
	if id == "" {
		return errors.New("id must be nonempty")
	}
	if !utf8.ValidString(id) {
		return errors.New("id must be valid UTF-8")
	}
	if strings.TrimSpace(id) != id {
		return errors.New("id must not have surrounding whitespace")
	}
	if strings.IndexFunc(id, unicode.IsControl) >= 0 {
		return errors.New("id must not contain control characters")
	}
	if utf8.RuneCountInString(id) > MaxDocumentIDChars {
		return fmt.Errorf("id must be at most %d characters", MaxDocumentIDChars)
	}
	return nil
}

func fromDocumentURIHex(b byte) (byte, bool) {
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

func percentDecodeDocumentURISegment(seg string) (string, error) {
	buf := make([]byte, 0, len(seg))
	for i := 0; i < len(seg); i++ {
		if seg[i] != '%' {
			buf = append(buf, seg[i])
			continue
		}
		if i+2 >= len(seg) {
			return "", errors.New("uri has truncated percent-encoding")
		}
		hi, okHi := fromDocumentURIHex(seg[i+1])
		lo, okLo := fromDocumentURIHex(seg[i+2])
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

func isWindowsDriveDocumentSegment(seg string) bool {
	return len(seg) == 2 && (('A' <= seg[0] && seg[0] <= 'Z') || ('a' <= seg[0] && seg[0] <= 'z')) && seg[1] == ':'
}
