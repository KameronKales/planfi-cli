package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// BundleFormatV1 identifies the FamilyContinuityBundle/v1 manifest contract.
	BundleFormatV1 = "FamilyContinuityBundle/v1"

	// Canonical bundle archive member paths.
	BundleManifestPath         = "bundle-manifest.json"
	BundleSnapshotPath         = "household-snapshot.json"
	BundleSQLitePath           = "household.sqlite"
	BundleContinuityPacketPath = "continuity.html"
	BundleSpousePacketPath     = "spouse.html"

	// Streaming and declared bundle limits governed by ADR-0006.
	MaxBundlePlaintextBytes int64 = 512 << 20        // 512 MiB including magic and tar headers
	MaxBundleMembers              = 1024             // including bundle-manifest.json
	MaxBundleManifestBytes  int64 = 1 << 20          // 1 MiB
	MaxBundleSnapshotBytes  int64 = MaxSnapshotBytes // 64 MiB
	MaxBundleSQLiteBytes    int64 = 256 << 20        // 256 MiB
	MaxBundlePacketBytes    int64 = 16 << 20         // 16 MiB per HTML packet
	MaxBundlePDFBytes       int64 = 16 << 20         // 16 MiB per embedded PDF

	maxEngineVersionBytes = 128
	maxArchivePathBytes   = 100
)

// BundleArtifactKind identifies the declared role of a member in FamilyContinuityBundle/v1.
type BundleArtifactKind string

const (
	BundleArtifactKindSnapshot BundleArtifactKind = "snapshot"
	BundleArtifactKindSQLite   BundleArtifactKind = "sqlite"
	BundleArtifactKindPacket   BundleArtifactKind = "packet"
	BundleArtifactKindPDF      BundleArtifactKind = "pdf"
)

// BundleDocumentStatus indicates whether a referenced DocumentRef PDF is metadata-only or embedded.
type BundleDocumentStatus string

const (
	BundleDocumentStatusReferenceOnly BundleDocumentStatus = "reference_only"
	BundleDocumentStatusEmbedded      BundleDocumentStatus = "embedded"
)

// BundleArtifact describes one archive member (other than bundle-manifest.json).
type BundleArtifact struct {
	Kind       BundleArtifactKind `json:"kind"`
	Path       string             `json:"path"`
	ByteLength int64              `json:"byteLength"`
	SHA256     string             `json:"sha256"`
	PacketKind string             `json:"packetKind,omitempty"`
	ViewScope  string             `json:"viewScope,omitempty"`
}

// BundleDocument indexes one active local PDF DocumentRef as of the bundle's asOf date.
type BundleDocument struct {
	ID     string               `json:"id"`
	URI    string               `json:"uri"`
	SHA256 string               `json:"sha256"`
	Status BundleDocumentStatus `json:"status"`
	Path   string               `json:"path,omitempty"`
}

// BundleManifest is the deterministic JSON manifest stored as the first member
// (bundle-manifest.json) of a FamilyContinuityBundle/v1 archive.
type BundleManifest struct {
	Format         string           `json:"format"`
	AsOf           string           `json:"asOf"`
	EngineVersion  string           `json:"engineVersion"`
	SQLiteIncluded bool             `json:"sqliteIncluded"`
	Artifacts      []BundleArtifact `json:"artifacts"`
	Documents      []BundleDocument `json:"documents"`
}

// BundleManifestOptions configures closed-enum domain validators injected by
// callers (such as planning/continuity) without coupling internal/storage to planning.
type BundleManifestOptions struct {
	ValidPacketKind       func(string) bool
	ValidViewScope        func(string) bool
	RequireFamilyBaseline bool
}

type bundleLimits struct {
	maxPlaintextBytes int64
	maxMembers        int
	maxManifestBytes  int64
	maxSnapshotBytes  int64
	maxSQLiteBytes    int64
	maxPacketBytes    int64
	maxPDFBytes       int64
}

func defaultBundleLimits() bundleLimits {
	return bundleLimits{
		maxPlaintextBytes: MaxBundlePlaintextBytes,
		maxMembers:        MaxBundleMembers,
		maxManifestBytes:  MaxBundleManifestBytes,
		maxSnapshotBytes:  MaxBundleSnapshotBytes,
		maxSQLiteBytes:    MaxBundleSQLiteBytes,
		maxPacketBytes:    MaxBundlePacketBytes,
		maxPDFBytes:       MaxBundlePDFBytes,
	}
}

func (l bundleLimits) maxBytesForKind(kind BundleArtifactKind) (int64, bool) {
	switch kind {
	case BundleArtifactKindSnapshot:
		return l.maxSnapshotBytes, true
	case BundleArtifactKindSQLite:
		return l.maxSQLiteBytes, true
	case BundleArtifactKindPacket:
		return l.maxPacketBytes, true
	case BundleArtifactKindPDF:
		return l.maxPDFBytes, true
	default:
		return 0, false
	}
}

// BundleMaxBytesForKind returns the v1 byte cap for a declared artifact kind.
func BundleMaxBytesForKind(kind BundleArtifactKind) (int64, bool) {
	return defaultBundleLimits().maxBytesForKind(kind)
}

// ValidateBundleManifest validates a FamilyContinuityBundle/v1 manifest against
// ADR-0006 structural, ordering, grammar, enum, and size/member limits.
func ValidateBundleManifest(m BundleManifest, opts BundleManifestOptions) error {
	return validateBundleManifestWithLimits(m, opts, 0, defaultBundleLimits())
}

// EncodeBundleManifest validates and deterministically encodes a
// FamilyContinuityBundle/v1 manifest as strict UTF-8 JSON. Empty arrays encode
// as [] rather than null.
func EncodeBundleManifest(m BundleManifest, opts BundleManifestOptions) ([]byte, error) {
	return encodeBundleManifestWithLimits(m, opts, defaultBundleLimits())
}

func encodeBundleManifestWithLimits(m BundleManifest, opts BundleManifestOptions, limits bundleLimits) ([]byte, error) {
	if m.Documents == nil {
		m.Documents = []BundleDocument{}
	}
	if err := validateBundleManifestWithLimits(m, opts, 0, limits); err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(m); err != nil {
		return nil, fmt.Errorf("%w: encode bundle manifest: %v", ErrBundleInvalid, err)
	}
	raw := buf.Bytes()
	if int64(len(raw)) > limits.maxManifestBytes {
		return nil, fmt.Errorf("%w: bundle manifest exceeds maximum size of %d bytes", ErrBundleLimitExceeded, limits.maxManifestBytes)
	}
	if err := validateBundleManifestWithLimits(m, opts, int64(len(raw)), limits); err != nil {
		return nil, err
	}
	return raw, nil
}

// DecodeBundleManifest strictly decodes and validates a UTF-8 JSON
// FamilyContinuityBundle/v1 manifest within MaxBundleManifestBytes.
func DecodeBundleManifest(raw []byte, opts BundleManifestOptions) (BundleManifest, error) {
	return decodeBundleManifestWithLimits(raw, opts, defaultBundleLimits())
}

func decodeBundleManifestWithLimits(raw []byte, opts BundleManifestOptions, limits bundleLimits) (BundleManifest, error) {
	if int64(len(raw)) > limits.maxManifestBytes {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest exceeds maximum size of %d bytes", ErrBundleLimitExceeded, limits.maxManifestBytes)
	}
	if len(raw) == 0 || len(bytes.TrimSpace(raw)) == 0 {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest is empty", ErrBundleInvalid)
	}
	if bytes.HasPrefix(raw, []byte{0xEF, 0xBB, 0xBF}) {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest must not contain a UTF-8 BOM", ErrBundleInvalid)
	}
	if !utf8.Valid(raw) {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest is not valid UTF-8", ErrBundleInvalid)
	}

	topKeys, err := validateStrictManifestJSON(raw)
	if err != nil {
		return BundleManifest{}, err
	}
	for _, reqKey := range []string{"format", "asOf", "engineVersion", "sqliteIncluded", "artifacts", "documents"} {
		if !topKeys[reqKey] {
			return BundleManifest{}, fmt.Errorf("%w: bundle manifest missing required field %q", ErrBundleInvalid, reqKey)
		}
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var m BundleManifest
	if err := dec.Decode(&m); err != nil {
		return BundleManifest{}, fmt.Errorf("%w: decode bundle manifest", ErrBundleInvalid)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest contains trailing JSON data", ErrBundleInvalid)
	}
	if m.Artifacts == nil || m.Documents == nil {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest arrays must not be null", ErrBundleInvalid)
	}
	if err := validateBundleManifestWithLimits(m, opts, int64(len(raw)), limits); err != nil {
		return BundleManifest{}, err
	}
	return m, nil
}

func validateStrictManifestJSON(raw []byte) (map[string]bool, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	tok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: bundle manifest is not valid JSON", ErrBundleInvalid)
	}
	delim, ok := tok.(json.Delim)
	if !ok || delim != '{' {
		return nil, fmt.Errorf("%w: bundle manifest root must be a JSON object", ErrBundleInvalid)
	}
	topKeys, err := walkStrictJSONObject(dec, true)
	if err != nil {
		return nil, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("%w: bundle manifest contains trailing JSON tokens", ErrBundleInvalid)
	}
	return topKeys, nil
}

func walkStrictJSONObject(dec *json.Decoder, recordKeys bool) (map[string]bool, error) {
	seen := make(map[string]bool)
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return nil, fmt.Errorf("%w: invalid JSON object key in bundle manifest", ErrBundleInvalid)
		}
		key, ok := keyTok.(string)
		if !ok {
			return nil, fmt.Errorf("%w: non-string JSON object key in bundle manifest", ErrBundleInvalid)
		}
		if seen[key] {
			return nil, fmt.Errorf("%w: duplicate JSON key %q in bundle manifest", ErrBundleInvalid, key)
		}
		seen[key] = true
		if err := walkStrictJSONValue(dec); err != nil {
			return nil, err
		}
	}
	endTok, err := dec.Token()
	if err != nil {
		return nil, fmt.Errorf("%w: unclosed JSON object in bundle manifest", ErrBundleInvalid)
	}
	if d, ok := endTok.(json.Delim); !ok || d != '}' {
		return nil, fmt.Errorf("%w: malformed JSON object in bundle manifest", ErrBundleInvalid)
	}
	if !recordKeys {
		return nil, nil
	}
	return seen, nil
}

func walkStrictJSONValue(dec *json.Decoder) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: invalid JSON value in bundle manifest", ErrBundleInvalid)
	}
	d, ok := tok.(json.Delim)
	if !ok {
		return nil
	}
	switch d {
	case '{':
		_, err := walkStrictJSONObject(dec, false)
		return err
	case '[':
		for dec.More() {
			if err := walkStrictJSONValue(dec); err != nil {
				return err
			}
		}
		endTok, err := dec.Token()
		if err != nil {
			return fmt.Errorf("%w: unclosed JSON array in bundle manifest", ErrBundleInvalid)
		}
		if ed, ok := endTok.(json.Delim); !ok || ed != ']' {
			return fmt.Errorf("%w: malformed JSON array in bundle manifest", ErrBundleInvalid)
		}
		return nil
	default:
		return fmt.Errorf("%w: unexpected JSON delimiter in bundle manifest", ErrBundleInvalid)
	}
}

func validateBundleManifestWithLimits(m BundleManifest, opts BundleManifestOptions, manifestBytes int64, limits bundleLimits) error {
	if m.Format == "" {
		return fmt.Errorf("%w: bundle manifest format is required", ErrBundleInvalid)
	}
	if m.Format != BundleFormatV1 {
		if strings.HasPrefix(m.Format, "FamilyContinuityBundle/") {
			return fmt.Errorf("%w: unsupported bundle manifest format", ErrBundleIncompatibleVersion)
		}
		return fmt.Errorf("%w: unrecognized bundle manifest format", ErrBundleInvalid)
	}
	if !isCanonicalISODate(m.AsOf) {
		return fmt.Errorf("%w: bundle manifest asOf must be YYYY-MM-DD", ErrBundleInvalid)
	}
	if !isValidManifestToken(m.EngineVersion, maxEngineVersionBytes) {
		return fmt.Errorf("%w: bundle manifest engineVersion is invalid", ErrBundleInvalid)
	}
	if m.Artifacts == nil || m.Documents == nil {
		return fmt.Errorf("%w: bundle manifest arrays must be non-nil", ErrBundleInvalid)
	}
	if opts.ValidPacketKind == nil || opts.ValidViewScope == nil {
		return fmt.Errorf("%w: packetKind and viewScope validators are required", ErrBundleInvalid)
	}
	if 1+len(m.Artifacts) > limits.maxMembers {
		return fmt.Errorf("%w: bundle member count %d exceeds maximum of %d", ErrBundleLimitExceeded, 1+len(m.Artifacts), limits.maxMembers)
	}

	var (
		snapshotCount   int
		sqliteCount     int
		hasContinuity   bool
		hasSpouse       bool
		declaredPlain   int64 = int64(len(bundleMagicV1)) + 2*tarBlockSize
		pdfByPath             = make(map[string]string)
		seenPacketPairs       = make(map[[2]string]struct{})
	)
	if manifestBytes > 0 {
		if manifestBytes > limits.maxManifestBytes {
			return fmt.Errorf("%w: bundle manifest exceeds maximum size of %d bytes", ErrBundleLimitExceeded, limits.maxManifestBytes)
		}
		padded, ok := tarMemberBlockSpan(manifestBytes)
		if !ok || padded > limits.maxPlaintextBytes-declaredPlain {
			return fmt.Errorf("%w: declared bundle plaintext exceeds maximum of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
		}
		declaredPlain += padded
	}

	for i, a := range m.Artifacts {
		if err := validatePortableArchivePath(a.Path); err != nil {
			return err
		}
		if a.Path == BundleManifestPath {
			return fmt.Errorf("%w: bundle manifest must not declare itself in artifacts", ErrBundleInvalid)
		}
		if i > 0 && !(m.Artifacts[i-1].Path < a.Path) {
			return fmt.Errorf("%w: bundle manifest artifacts must be in strictly ascending ASCII path order", ErrBundleInvalid)
		}
		if !isLowerHexSHA256(a.SHA256) {
			return fmt.Errorf("%w: bundle artifact sha256 must be 64 lowercase hex characters", ErrBundleInvalid)
		}
		maxKindBytes, ok := limits.maxBytesForKind(a.Kind)
		if !ok {
			return fmt.Errorf("%w: unsupported bundle artifact kind", ErrBundleInvalid)
		}
		if a.ByteLength <= 0 {
			return fmt.Errorf("%w: bundle artifact byteLength must be positive", ErrBundleInvalid)
		}
		if a.ByteLength > maxKindBytes {
			return fmt.Errorf("%w: bundle artifact exceeds maximum size for kind %s", ErrBundleLimitExceeded, a.Kind)
		}
		span, ok := tarMemberBlockSpan(a.ByteLength)
		if !ok || span > limits.maxPlaintextBytes-declaredPlain {
			return fmt.Errorf("%w: declared bundle plaintext exceeds maximum of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
		}
		declaredPlain += span

		switch a.Kind {
		case BundleArtifactKindSnapshot:
			if a.Path != BundleSnapshotPath {
				return fmt.Errorf("%w: snapshot artifact must use canonical path %s", ErrBundleInvalid, BundleSnapshotPath)
			}
			if a.PacketKind != "" || a.ViewScope != "" {
				return fmt.Errorf("%w: non-packet artifact must not specify packetKind or viewScope", ErrBundleInvalid)
			}
			snapshotCount++
		case BundleArtifactKindSQLite:
			if a.Path != BundleSQLitePath {
				return fmt.Errorf("%w: sqlite artifact must use canonical path %s", ErrBundleInvalid, BundleSQLitePath)
			}
			if a.PacketKind != "" || a.ViewScope != "" {
				return fmt.Errorf("%w: non-packet artifact must not specify packetKind or viewScope", ErrBundleInvalid)
			}
			sqliteCount++
		case BundleArtifactKindPacket:
			if !isValidPacketArtifactPath(a.Path) {
				return fmt.Errorf("%w: packet artifact path violates grammar", ErrBundleInvalid)
			}
			if a.PacketKind == "" || !opts.ValidPacketKind(a.PacketKind) {
				return fmt.Errorf("%w: unsupported bundle packetKind", ErrBundleInvalid)
			}
			if a.ViewScope == "" || !opts.ValidViewScope(a.ViewScope) {
				return fmt.Errorf("%w: unsupported bundle viewScope", ErrBundleInvalid)
			}
			pair := [2]string{a.PacketKind, a.ViewScope}
			if _, dup := seenPacketPairs[pair]; dup {
				return fmt.Errorf("%w: duplicate packet identity in bundle manifest", ErrBundleInvalid)
			}
			seenPacketPairs[pair] = struct{}{}

			isContinuityPair := a.PacketKind == "continuity" && a.ViewScope == "executor"
			isSpousePair := a.PacketKind == "spouse" && a.ViewScope == "spouse"
			if a.Path == BundleContinuityPacketPath && !isContinuityPair {
				return fmt.Errorf("%w: continuity.html must have packetKind=continuity and viewScope=executor", ErrBundleInvalid)
			}
			if isContinuityPair && a.Path != BundleContinuityPacketPath {
				return fmt.Errorf("%w: continuity/executor packet must use path continuity.html", ErrBundleInvalid)
			}
			if a.Path == BundleSpousePacketPath && !isSpousePair {
				return fmt.Errorf("%w: spouse.html must have packetKind=spouse and viewScope=spouse", ErrBundleInvalid)
			}
			if isSpousePair && a.Path != BundleSpousePacketPath {
				return fmt.Errorf("%w: spouse/spouse packet must use path spouse.html", ErrBundleInvalid)
			}
			if isContinuityPair {
				hasContinuity = true
			}
			if isSpousePair {
				hasSpouse = true
			}
		case BundleArtifactKindPDF:
			wantPath := "documents/" + a.SHA256 + ".pdf"
			if a.Path != wantPath {
				return fmt.Errorf("%w: pdf artifact path must be documents/<sha256>.pdf", ErrBundleInvalid)
			}
			if a.PacketKind != "" || a.ViewScope != "" {
				return fmt.Errorf("%w: non-packet artifact must not specify packetKind or viewScope", ErrBundleInvalid)
			}
			pdfByPath[a.Path] = a.SHA256
		}
	}

	if snapshotCount != 1 {
		return fmt.Errorf("%w: bundle manifest must declare exactly one snapshot artifact", ErrBundleInvalid)
	}
	if m.SQLiteIncluded && sqliteCount != 1 {
		return fmt.Errorf("%w: bundle manifest declares sqliteIncluded=true without a sqlite artifact", ErrBundleInvalid)
	}
	if !m.SQLiteIncluded && sqliteCount != 0 {
		return fmt.Errorf("%w: bundle manifest declares sqliteIncluded=false with a sqlite artifact present", ErrBundleInvalid)
	}
	if opts.RequireFamilyBaseline && (!hasContinuity || !hasSpouse) {
		return fmt.Errorf("%w: bundle manifest missing required family continuity/spouse packets", ErrBundleInvalid)
	}

	referencedPDFs := make(map[string]struct{}, len(pdfByPath))
	for i, doc := range m.Documents {
		if !isValidManifestToken(doc.ID, 256) {
			return fmt.Errorf("%w: bundle document id is invalid", ErrBundleInvalid)
		}
		if i > 0 && !(m.Documents[i-1].ID < doc.ID) {
			return fmt.Errorf("%w: bundle manifest documents must be in strictly ascending ASCII id order", ErrBundleInvalid)
		}
		if !isValidManifestToken(doc.URI, 4096) {
			return fmt.Errorf("%w: bundle document uri is invalid", ErrBundleInvalid)
		}
		if !isLowerHexSHA256(doc.SHA256) {
			return fmt.Errorf("%w: bundle document sha256 must be 64 lowercase hex characters", ErrBundleInvalid)
		}
		switch doc.Status {
		case BundleDocumentStatusReferenceOnly:
			if doc.Path != "" {
				return fmt.Errorf("%w: reference_only bundle document must not declare a path", ErrBundleInvalid)
			}
		case BundleDocumentStatusEmbedded:
			wantPath := "documents/" + doc.SHA256 + ".pdf"
			if doc.Path != wantPath {
				return fmt.Errorf("%w: embedded bundle document path must be documents/<sha256>.pdf", ErrBundleInvalid)
			}
			artSHA, ok := pdfByPath[doc.Path]
			if !ok || artSHA != doc.SHA256 {
				return fmt.Errorf("%w: embedded bundle document does not match a declared pdf artifact", ErrBundleInvalid)
			}
			referencedPDFs[doc.Path] = struct{}{}
		default:
			return fmt.Errorf("%w: unsupported bundle document status", ErrBundleInvalid)
		}
	}
	if len(referencedPDFs) != len(pdfByPath) {
		return fmt.Errorf("%w: bundle manifest contains unreferenced pdf artifact", ErrBundleInvalid)
	}
	return nil
}

func isCanonicalISODate(s string) bool {
	if len(s) != 10 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if i == 4 || i == 7 {
			if c != '-' {
				return false
			}
			continue
		}
		if c < '0' || c > '9' {
			return false
		}
	}
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return false
	}
	return t.Format("2006-01-02") == s
}

func isValidManifestToken(s string, maxBytes int) bool {
	if len(s) == 0 || len(s) > maxBytes || !utf8.ValidString(s) {
		return false
	}
	if strings.TrimSpace(s) != s {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

func isLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isValidPacketArtifactPath(p string) bool {
	if !strings.HasSuffix(p, ".html") || strings.Contains(p, "/") || strings.Contains(p, "..") {
		return false
	}
	stem := strings.TrimSuffix(p, ".html")
	if len(stem) == 0 || len(stem) > 64 {
		return false
	}
	first := stem[0]
	if !((first >= 'a' && first <= 'z') || (first >= '0' && first <= '9')) {
		return false
	}
	for i := 0; i < len(stem); i++ {
		c := stem[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func validatePortableArchivePath(p string) error {
	if len(p) == 0 || len(p) > maxArchivePathBytes {
		return fmt.Errorf("%w: archive member path length out of bounds", ErrBundleInvalid)
	}
	if p[0] == '/' || p[len(p)-1] == '/' {
		return fmt.Errorf("%w: archive member path must be relative", ErrBundleInvalid)
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if c < 0x21 || c > 0x7e || c == '\\' {
			return fmt.Errorf("%w: archive member path contains disallowed characters", ErrBundleInvalid)
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." {
			return fmt.Errorf("%w: archive member path contains disallowed segment", ErrBundleInvalid)
		}
	}
	return nil
}
