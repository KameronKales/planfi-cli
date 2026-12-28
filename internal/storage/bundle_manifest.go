package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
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

type boundedManifestWriter struct {
	limit     int64
	countOnly bool
	n         int64
	buf       bytes.Buffer
}

func (w *boundedManifestWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > w.limit-w.n {
		return 0, fmt.Errorf("%w: bundle manifest exceeds maximum size of %d bytes", ErrBundleLimitExceeded, w.limit)
	}
	w.n += int64(len(p))
	if !w.countOnly {
		w.buf.Write(p)
	}
	return len(p), nil
}

// writeCanonicalManifestJSON streams m in exact canonical FamilyContinuityBundle/v1
// JSON form into w one element at a time so callers using boundedManifestWriter
// enforce MaxBundleManifestBytes without buffering an oversized manifest in memory.
func writeCanonicalManifestJSON(w io.Writer, m BundleManifest) error {
	var scratch bytes.Buffer
	enc := json.NewEncoder(&scratch)
	enc.SetEscapeHTML(false)
	writeEncoded := func(v any) error {
		scratch.Reset()
		if err := enc.Encode(v); err != nil {
			return fmt.Errorf("%w: encode bundle manifest", ErrBundleInvalid)
		}
		b := bytes.TrimSuffix(scratch.Bytes(), []byte("\n"))
		_, err := w.Write(b)
		return err
	}
	writeLit := func(s string) error {
		_, err := io.WriteString(w, s)
		return err
	}

	if err := writeLit(`{"format":`); err != nil {
		return err
	}
	if err := writeEncoded(m.Format); err != nil {
		return err
	}
	if err := writeLit(`,"asOf":`); err != nil {
		return err
	}
	if err := writeEncoded(m.AsOf); err != nil {
		return err
	}
	if err := writeLit(`,"engineVersion":`); err != nil {
		return err
	}
	if err := writeEncoded(m.EngineVersion); err != nil {
		return err
	}
	if m.SQLiteIncluded {
		if err := writeLit(`,"sqliteIncluded":true,"artifacts":[`); err != nil {
			return err
		}
	} else {
		if err := writeLit(`,"sqliteIncluded":false,"artifacts":[`); err != nil {
			return err
		}
	}
	for i, a := range m.Artifacts {
		if i > 0 {
			if err := writeLit(`,`); err != nil {
				return err
			}
		}
		if err := writeEncoded(a); err != nil {
			return err
		}
	}
	if err := writeLit(`],"documents":[`); err != nil {
		return err
	}
	for i, d := range m.Documents {
		if i > 0 {
			if err := writeLit(`,`); err != nil {
				return err
			}
		}
		if err := writeEncoded(d); err != nil {
			return err
		}
	}
	return writeLit("]}\n")
}

// ValidateBundleManifest validates a FamilyContinuityBundle/v1 manifest against
// ADR-0006 structural, ordering, grammar, enum, and size/member limits,
// including the manifest's own bounded canonical encoded size and USTAR span.
func ValidateBundleManifest(m BundleManifest, opts BundleManifestOptions) error {
	return validateBundleManifestWithLimits(m, opts, 0, defaultBundleLimits())
}

// EncodeBundleManifest validates and deterministically encodes a
// FamilyContinuityBundle/v1 manifest as strict UTF-8 JSON within
// MaxBundleManifestBytes and MaxBundlePlaintextBytes. Empty arrays encode as []
// rather than null.
func EncodeBundleManifest(m BundleManifest, opts BundleManifestOptions) ([]byte, error) {
	return encodeBundleManifestWithLimits(m, opts, defaultBundleLimits())
}

func encodeBundleManifestWithLimits(m BundleManifest, opts BundleManifestOptions, limits bundleLimits) ([]byte, error) {
	if m.Documents == nil {
		m.Documents = []BundleDocument{}
	}
	if err := validateBundleManifestStructure(m, opts, limits); err != nil {
		return nil, err
	}
	bw := &boundedManifestWriter{limit: limits.maxManifestBytes}
	if err := writeCanonicalManifestJSON(bw, m); err != nil {
		return nil, err
	}
	raw := bw.buf.Bytes()
	if err := validateBundleManifestPlaintextBudget(m, int64(len(raw)), limits); err != nil {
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

	m, err := decodeStrictManifestJSON(raw)
	if err != nil {
		return BundleManifest{}, err
	}
	if err := validateBundleManifestWithLimits(m, opts, int64(len(raw)), limits); err != nil {
		return BundleManifest{}, err
	}
	return m, nil
}

func decodeStrictManifestJSON(raw []byte) (BundleManifest, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	if err := expectJSONDelim(dec, '{', "bundle manifest root must be a JSON object"); err != nil {
		return BundleManifest{}, err
	}

	var (
		m                 BundleManifest
		hasFormat         bool
		hasAsOf           bool
		hasEngineVersion  bool
		hasSQLiteIncluded bool
		hasArtifacts      bool
		hasDocuments      bool
	)
	for dec.More() {
		key, err := readStrictJSONKey(dec)
		if err != nil {
			return BundleManifest{}, err
		}
		switch key {
		case "format":
			if hasFormat {
				return BundleManifest{}, fmt.Errorf("%w: duplicate JSON key in bundle manifest", ErrBundleInvalid)
			}
			hasFormat = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleManifest{}, err
			}
			m.Format = v
		case "asOf":
			if hasAsOf {
				return BundleManifest{}, fmt.Errorf("%w: duplicate JSON key in bundle manifest", ErrBundleInvalid)
			}
			hasAsOf = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleManifest{}, err
			}
			m.AsOf = v
		case "engineVersion":
			if hasEngineVersion {
				return BundleManifest{}, fmt.Errorf("%w: duplicate JSON key in bundle manifest", ErrBundleInvalid)
			}
			hasEngineVersion = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleManifest{}, err
			}
			m.EngineVersion = v
		case "sqliteIncluded":
			if hasSQLiteIncluded {
				return BundleManifest{}, fmt.Errorf("%w: duplicate JSON key in bundle manifest", ErrBundleInvalid)
			}
			hasSQLiteIncluded = true
			v, err := readStrictJSONBool(dec)
			if err != nil {
				return BundleManifest{}, err
			}
			m.SQLiteIncluded = v
		case "artifacts":
			if hasArtifacts {
				return BundleManifest{}, fmt.Errorf("%w: duplicate JSON key in bundle manifest", ErrBundleInvalid)
			}
			hasArtifacts = true
			arts, err := readStrictJSONArtifacts(dec)
			if err != nil {
				return BundleManifest{}, err
			}
			m.Artifacts = arts
		case "documents":
			if hasDocuments {
				return BundleManifest{}, fmt.Errorf("%w: duplicate JSON key in bundle manifest", ErrBundleInvalid)
			}
			hasDocuments = true
			docs, err := readStrictJSONDocuments(dec)
			if err != nil {
				return BundleManifest{}, err
			}
			m.Documents = docs
		default:
			return BundleManifest{}, fmt.Errorf("%w: unknown field in bundle manifest", ErrBundleInvalid)
		}
	}
	if err := expectJSONDelim(dec, '}', "unclosed JSON object in bundle manifest"); err != nil {
		return BundleManifest{}, err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest contains trailing JSON data", ErrBundleInvalid)
	}
	if !hasFormat || !hasAsOf || !hasEngineVersion || !hasSQLiteIncluded || !hasArtifacts || !hasDocuments {
		return BundleManifest{}, fmt.Errorf("%w: bundle manifest missing required field", ErrBundleInvalid)
	}
	return m, nil
}

func readStrictJSONArtifacts(dec *json.Decoder) ([]BundleArtifact, error) {
	if err := expectJSONDelim(dec, '[', "bundle manifest artifacts must be a JSON array"); err != nil {
		return nil, err
	}
	out := []BundleArtifact{}
	for dec.More() {
		art, err := readStrictJSONArtifact(dec)
		if err != nil {
			return nil, err
		}
		out = append(out, art)
	}
	if err := expectJSONDelim(dec, ']', "unclosed artifacts array in bundle manifest"); err != nil {
		return nil, err
	}
	return out, nil
}

func readStrictJSONArtifact(dec *json.Decoder) (BundleArtifact, error) {
	if err := expectJSONDelim(dec, '{', "bundle artifact entry must be a JSON object"); err != nil {
		return BundleArtifact{}, err
	}
	var (
		a             BundleArtifact
		hasKind       bool
		hasPath       bool
		hasByteLength bool
		hasSHA256     bool
		hasPacketKind bool
		hasViewScope  bool
	)
	for dec.More() {
		key, err := readStrictJSONKey(dec)
		if err != nil {
			return BundleArtifact{}, err
		}
		switch key {
		case "kind":
			if hasKind {
				return BundleArtifact{}, fmt.Errorf("%w: duplicate JSON key in bundle artifact", ErrBundleInvalid)
			}
			hasKind = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleArtifact{}, err
			}
			a.Kind = BundleArtifactKind(v)
		case "path":
			if hasPath {
				return BundleArtifact{}, fmt.Errorf("%w: duplicate JSON key in bundle artifact", ErrBundleInvalid)
			}
			hasPath = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleArtifact{}, err
			}
			a.Path = v
		case "byteLength":
			if hasByteLength {
				return BundleArtifact{}, fmt.Errorf("%w: duplicate JSON key in bundle artifact", ErrBundleInvalid)
			}
			hasByteLength = true
			v, err := readStrictJSONInt64(dec)
			if err != nil {
				return BundleArtifact{}, err
			}
			a.ByteLength = v
		case "sha256":
			if hasSHA256 {
				return BundleArtifact{}, fmt.Errorf("%w: duplicate JSON key in bundle artifact", ErrBundleInvalid)
			}
			hasSHA256 = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleArtifact{}, err
			}
			a.SHA256 = v
		case "packetKind":
			if hasPacketKind {
				return BundleArtifact{}, fmt.Errorf("%w: duplicate JSON key in bundle artifact", ErrBundleInvalid)
			}
			hasPacketKind = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleArtifact{}, err
			}
			a.PacketKind = v
		case "viewScope":
			if hasViewScope {
				return BundleArtifact{}, fmt.Errorf("%w: duplicate JSON key in bundle artifact", ErrBundleInvalid)
			}
			hasViewScope = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleArtifact{}, err
			}
			a.ViewScope = v
		default:
			return BundleArtifact{}, fmt.Errorf("%w: unknown field in bundle artifact", ErrBundleInvalid)
		}
	}
	if err := expectJSONDelim(dec, '}', "unclosed bundle artifact JSON object"); err != nil {
		return BundleArtifact{}, err
	}
	if !hasKind || !hasPath || !hasByteLength || !hasSHA256 {
		return BundleArtifact{}, fmt.Errorf("%w: bundle artifact missing required field", ErrBundleInvalid)
	}
	if a.Kind == BundleArtifactKindPacket {
		if !hasPacketKind || !hasViewScope {
			return BundleArtifact{}, fmt.Errorf("%w: packet artifact requires packetKind and viewScope fields", ErrBundleInvalid)
		}
	} else {
		if hasPacketKind || hasViewScope {
			return BundleArtifact{}, fmt.Errorf("%w: non-packet artifact must not include packetKind or viewScope fields", ErrBundleInvalid)
		}
	}
	return a, nil
}

func readStrictJSONDocuments(dec *json.Decoder) ([]BundleDocument, error) {
	if err := expectJSONDelim(dec, '[', "bundle manifest documents must be a JSON array"); err != nil {
		return nil, err
	}
	out := []BundleDocument{}
	for dec.More() {
		doc, err := readStrictJSONDocument(dec)
		if err != nil {
			return nil, err
		}
		out = append(out, doc)
	}
	if err := expectJSONDelim(dec, ']', "unclosed documents array in bundle manifest"); err != nil {
		return nil, err
	}
	return out, nil
}

func readStrictJSONDocument(dec *json.Decoder) (BundleDocument, error) {
	if err := expectJSONDelim(dec, '{', "bundle document entry must be a JSON object"); err != nil {
		return BundleDocument{}, err
	}
	var (
		d         BundleDocument
		hasID     bool
		hasURI    bool
		hasSHA256 bool
		hasStatus bool
		hasPath   bool
	)
	for dec.More() {
		key, err := readStrictJSONKey(dec)
		if err != nil {
			return BundleDocument{}, err
		}
		switch key {
		case "id":
			if hasID {
				return BundleDocument{}, fmt.Errorf("%w: duplicate JSON key in bundle document", ErrBundleInvalid)
			}
			hasID = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleDocument{}, err
			}
			d.ID = v
		case "uri":
			if hasURI {
				return BundleDocument{}, fmt.Errorf("%w: duplicate JSON key in bundle document", ErrBundleInvalid)
			}
			hasURI = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleDocument{}, err
			}
			d.URI = v
		case "sha256":
			if hasSHA256 {
				return BundleDocument{}, fmt.Errorf("%w: duplicate JSON key in bundle document", ErrBundleInvalid)
			}
			hasSHA256 = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleDocument{}, err
			}
			d.SHA256 = v
		case "status":
			if hasStatus {
				return BundleDocument{}, fmt.Errorf("%w: duplicate JSON key in bundle document", ErrBundleInvalid)
			}
			hasStatus = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleDocument{}, err
			}
			d.Status = BundleDocumentStatus(v)
		case "path":
			if hasPath {
				return BundleDocument{}, fmt.Errorf("%w: duplicate JSON key in bundle document", ErrBundleInvalid)
			}
			hasPath = true
			v, err := readStrictJSONString(dec)
			if err != nil {
				return BundleDocument{}, err
			}
			d.Path = v
		default:
			return BundleDocument{}, fmt.Errorf("%w: unknown field in bundle document", ErrBundleInvalid)
		}
	}
	if err := expectJSONDelim(dec, '}', "unclosed bundle document JSON object"); err != nil {
		return BundleDocument{}, err
	}
	if !hasID || !hasURI || !hasSHA256 || !hasStatus {
		return BundleDocument{}, fmt.Errorf("%w: bundle document missing required field", ErrBundleInvalid)
	}
	switch d.Status {
	case BundleDocumentStatusEmbedded:
		if !hasPath {
			return BundleDocument{}, fmt.Errorf("%w: embedded bundle document requires path field", ErrBundleInvalid)
		}
	case BundleDocumentStatusReferenceOnly:
		if hasPath {
			return BundleDocument{}, fmt.Errorf("%w: reference_only bundle document must not include path field", ErrBundleInvalid)
		}
	default:
		return BundleDocument{}, fmt.Errorf("%w: unsupported bundle document status", ErrBundleInvalid)
	}
	return d, nil
}

func expectJSONDelim(dec *json.Decoder, want json.Delim, msg string) error {
	tok, err := dec.Token()
	if err != nil {
		return fmt.Errorf("%w: %s", ErrBundleInvalid, msg)
	}
	d, ok := tok.(json.Delim)
	if !ok || d != want {
		return fmt.Errorf("%w: %s", ErrBundleInvalid, msg)
	}
	return nil
}

func readStrictJSONKey(dec *json.Decoder) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", fmt.Errorf("%w: invalid JSON object key in bundle manifest", ErrBundleInvalid)
	}
	k, ok := tok.(string)
	if !ok {
		return "", fmt.Errorf("%w: non-string JSON object key in bundle manifest", ErrBundleInvalid)
	}
	return k, nil
}

func readStrictJSONString(dec *json.Decoder) (string, error) {
	tok, err := dec.Token()
	if err != nil {
		return "", fmt.Errorf("%w: invalid JSON string in bundle manifest", ErrBundleInvalid)
	}
	s, ok := tok.(string)
	if !ok {
		return "", fmt.Errorf("%w: expected JSON string in bundle manifest", ErrBundleInvalid)
	}
	return s, nil
}

func readStrictJSONBool(dec *json.Decoder) (bool, error) {
	tok, err := dec.Token()
	if err != nil {
		return false, fmt.Errorf("%w: invalid JSON boolean in bundle manifest", ErrBundleInvalid)
	}
	b, ok := tok.(bool)
	if !ok {
		return false, fmt.Errorf("%w: expected JSON boolean in bundle manifest", ErrBundleInvalid)
	}
	return b, nil
}

func readStrictJSONInt64(dec *json.Decoder) (int64, error) {
	tok, err := dec.Token()
	if err != nil {
		return 0, fmt.Errorf("%w: invalid JSON integer in bundle manifest", ErrBundleInvalid)
	}
	num, ok := tok.(json.Number)
	if !ok {
		return 0, fmt.Errorf("%w: expected JSON integer in bundle manifest", ErrBundleInvalid)
	}
	raw := string(num)
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || strconv.FormatInt(v, 10) != raw {
		return 0, fmt.Errorf("%w: expected exact base-10 integer in bundle manifest", ErrBundleInvalid)
	}
	return v, nil
}

func validateBundleManifestWithLimits(m BundleManifest, opts BundleManifestOptions, manifestBytes int64, limits bundleLimits) error {
	if err := validateBundleManifestStructure(m, opts, limits); err != nil {
		return err
	}
	if manifestBytes == 0 {
		bw := &boundedManifestWriter{limit: limits.maxManifestBytes, countOnly: true}
		if err := writeCanonicalManifestJSON(bw, m); err != nil {
			return err
		}
		manifestBytes = bw.n
	}
	return validateBundleManifestPlaintextBudget(m, manifestBytes, limits)
}

func validateBundleManifestStructure(m BundleManifest, opts BundleManifestOptions, limits bundleLimits) error {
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
		pdfByPath       = make(map[string]string)
		seenPacketPairs = make(map[[2]string]struct{})
	)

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
		if err := ValidateDocumentID(doc.ID); err != nil {
			return fmt.Errorf("%w: bundle document id is invalid", ErrBundleInvalid)
		}
		if i > 0 && !(m.Documents[i-1].ID < doc.ID) {
			return fmt.Errorf("%w: bundle manifest documents must be in strictly ascending id order", ErrBundleInvalid)
		}
		if err := ValidateLocalPDFDocumentURI(doc.URI); err != nil {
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

func validateBundleManifestPlaintextBudget(m BundleManifest, manifestBytes int64, limits bundleLimits) error {
	if manifestBytes <= 0 {
		return fmt.Errorf("%w: bundle manifest is empty", ErrBundleInvalid)
	}
	if manifestBytes > limits.maxManifestBytes {
		return fmt.Errorf("%w: bundle manifest exceeds maximum size of %d bytes", ErrBundleLimitExceeded, limits.maxManifestBytes)
	}
	declaredPlain := int64(len(bundleMagicV1)) + 2*tarBlockSize
	manifestSpan, ok := tarMemberBlockSpan(manifestBytes)
	if !ok || manifestSpan > limits.maxPlaintextBytes-declaredPlain {
		return fmt.Errorf("%w: declared bundle plaintext exceeds maximum of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
	}
	declaredPlain += manifestSpan

	for _, a := range m.Artifacts {
		span, ok := tarMemberBlockSpan(a.ByteLength)
		if !ok || span > limits.maxPlaintextBytes-declaredPlain {
			return fmt.Errorf("%w: declared bundle plaintext exceeds maximum of %d bytes", ErrBundleLimitExceeded, limits.maxPlaintextBytes)
		}
		declaredPlain += span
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

func isReservedWindowsDeviceName(seg string) bool {
	base := seg
	if dot := strings.IndexByte(base, '.'); dot >= 0 {
		base = base[:dot]
	}
	switch strings.ToUpper(base) {
	case "CON", "PRN", "AUX", "NUL",
		"COM0", "COM1", "COM2", "COM3", "COM4", "COM5", "COM6", "COM7", "COM8", "COM9",
		"LPT0", "LPT1", "LPT2", "LPT3", "LPT4", "LPT5", "LPT6", "LPT7", "LPT8", "LPT9":
		return true
	default:
		return false
	}
}

func isValidPacketArtifactPath(p string) bool {
	if !strings.HasSuffix(p, ".html") || strings.Contains(p, "/") || strings.Contains(p, "..") {
		return false
	}
	if isReservedWindowsDeviceName(p) {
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
		if c < 0x21 || c > 0x7e {
			return fmt.Errorf("%w: archive member path contains disallowed characters", ErrBundleInvalid)
		}
		switch c {
		case '\\', '<', '>', ':', '"', '|', '?', '*':
			return fmt.Errorf("%w: archive member path contains disallowed characters", ErrBundleInvalid)
		}
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || seg[len(seg)-1] == '.' {
			return fmt.Errorf("%w: archive member path contains disallowed segment", ErrBundleInvalid)
		}
		if isReservedWindowsDeviceName(seg) {
			return fmt.Errorf("%w: archive member path uses reserved Windows device name", ErrBundleInvalid)
		}
	}
	return nil
}
