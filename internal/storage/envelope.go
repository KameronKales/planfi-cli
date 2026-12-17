package storage

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"strconv"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/KameronKales/planfi-cli/household"
)

// ErrUnsupportedSchemaVersion is returned when decoding a VersionedEnvelope
// whose schemaVersion exceeds the caller's targetVersion or lacks a required
// intermediate upcaster step.
var ErrUnsupportedSchemaVersion = errors.New("unsupported record schema version")

// EnvelopeStatus describes whether a revision is live or represents a logical delete.
type EnvelopeStatus string

const (
	// EnvelopeStatusActive indicates a live record revision.
	EnvelopeStatusActive EnvelopeStatus = "active"
	// EnvelopeStatusTombstoned indicates a logical deletion revision.
	EnvelopeStatusTombstoned EnvelopeStatus = "tombstoned"
)

const (
	revisionKeyWidth           = 20
	maxEnvelopeProvenanceRunes = 128
)

// FormatRevisionKey encodes a revision counter as a zero-padded 20-digit
// lexicographically sortable key matching the 008.sql investment_valuation convention.
func FormatRevisionKey(rev int64) string {
	return fmt.Sprintf("%020d", rev)
}

// ParseRevisionKey parses a canonical zero-padded 20-digit positive revision key.
func ParseRevisionKey(key string) (int64, error) {
	if len(key) != revisionKeyWidth {
		return 0, fmt.Errorf("invalid revision key %q: must be %d digits", key, revisionKeyWidth)
	}
	for i := 0; i < len(key); i++ {
		if key[i] < '0' || key[i] > '9' {
			return 0, fmt.Errorf("invalid revision key %q: must contain only ASCII digits", key)
		}
	}
	rev, err := strconv.ParseInt(key, 10, 64)
	if err != nil || rev <= 0 || FormatRevisionKey(rev) != key {
		return 0, fmt.Errorf("invalid revision key %q: must represent a positive int64", key)
	}
	return rev, nil
}

// ParseCanonicalRevision validates and parses a canonical positive base-10
// revision string ("1", "2", ..., up to math.MaxInt64).
func ParseCanonicalRevision(rev string) (int64, error) {
	if rev == "" || rev[0] < '1' || rev[0] > '9' {
		return 0, fmt.Errorf("invalid revision %q: must be a canonical positive base-10 integer", rev)
	}
	for i := 1; i < len(rev); i++ {
		if rev[i] < '0' || rev[i] > '9' {
			return 0, fmt.Errorf("invalid revision %q: must be a canonical positive base-10 integer", rev)
		}
	}
	n, err := strconv.ParseInt(rev, 10, 64)
	if err != nil || n <= 0 || strconv.FormatInt(n, 10) != rev {
		return 0, fmt.Errorf("invalid revision %q: must be between 1 and %d", rev, math.MaxInt64)
	}
	return n, nil
}

// ValidateEffectiveAt checks that date is a strict civil calendar date YYYY-MM-DD
// with year in [1, 9999].
func ValidateEffectiveAt(date string) error {
	if len(date) != 10 || date[4] != '-' || date[7] != '-' {
		return fmt.Errorf("invalid effectiveAt %q: must be YYYY-MM-DD", date)
	}
	for i := 0; i < len(date); i++ {
		if i == 4 || i == 7 {
			continue
		}
		if date[i] < '0' || date[i] > '9' {
			return fmt.Errorf("invalid effectiveAt %q: must be YYYY-MM-DD", date)
		}
	}
	t, err := time.Parse("2006-01-02", date)
	if err != nil || t.Format("2006-01-02") != date || t.Year() < 1 || t.Year() > 9999 {
		return fmt.Errorf("invalid effectiveAt %q: must be a valid calendar date YYYY-MM-DD", date)
	}
	return nil
}

func parseTwoASCII(s string) (int, bool) {
	if len(s) != 2 || s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
		return 0, false
	}
	return int(s[0]-'0')*10 + int(s[1]-'0'), true
}

// ValidateRecordedAt parses a strict RFC3339 or RFC3339Nano timestamp with
// valid date, time, fractional seconds (up to 9 digits), and UTC offset bounds
// (hours 00..23, minutes 00..59), with year in [1, 9999], and returns its
// normalized UTC instant.
func ValidateRecordedAt(ts string) (time.Time, error) {
	if ts == "" {
		return time.Time{}, errors.New("invalid recordedAt: must not be empty")
	}
	if err := validateRFC3339Syntax(ts); err != nil {
		return time.Time{}, err
	}
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid recordedAt %q: %w", ts, err)
	}
	utc := t.UTC()
	if utc.Year() < 1 || utc.Year() > 9999 {
		return time.Time{}, fmt.Errorf("invalid recordedAt %q: year must be in [1, 9999]", ts)
	}
	return utc, nil
}

func validateRFC3339Syntax(ts string) error {
	// Minimum valid RFC3339 timestamp: "YYYY-MM-DDTHH:MM:SSZ" (20 bytes).
	if len(ts) < 20 {
		return fmt.Errorf("invalid recordedAt %q: must be RFC3339/RFC3339Nano", ts)
	}
	if err := ValidateEffectiveAt(ts[:10]); err != nil {
		return fmt.Errorf("invalid recordedAt %q: invalid calendar date", ts)
	}
	if ts[10] != 'T' || ts[13] != ':' || ts[16] != ':' {
		return fmt.Errorf("invalid recordedAt %q: must be RFC3339/RFC3339Nano", ts)
	}
	hour, ok := parseTwoASCII(ts[11:13])
	if !ok || hour > 23 {
		return fmt.Errorf("invalid recordedAt %q: invalid hour", ts)
	}
	minute, ok := parseTwoASCII(ts[14:16])
	if !ok || minute > 59 {
		return fmt.Errorf("invalid recordedAt %q: invalid minute", ts)
	}
	second, ok := parseTwoASCII(ts[17:19])
	if !ok || second > 59 {
		return fmt.Errorf("invalid recordedAt %q: invalid second", ts)
	}

	idx := 19
	if idx < len(ts) && ts[idx] == '.' {
		idx++
		fracStart := idx
		for idx < len(ts) && ts[idx] >= '0' && ts[idx] <= '9' {
			idx++
		}
		fracLen := idx - fracStart
		if fracLen < 1 || fracLen > 9 {
			return fmt.Errorf("invalid recordedAt %q: invalid fractional seconds", ts)
		}
	}

	offset := ts[idx:]
	if offset == "Z" {
		return nil
	}
	if len(offset) != 6 || (offset[0] != '+' && offset[0] != '-') || offset[3] != ':' {
		return fmt.Errorf("invalid recordedAt %q: invalid timezone offset", ts)
	}
	offHour, ok := parseTwoASCII(offset[1:3])
	if !ok || offHour > 23 {
		return fmt.Errorf("invalid recordedAt %q: timezone offset hour out of range", ts)
	}
	offMin, ok := parseTwoASCII(offset[4:6])
	if !ok || offMin > 59 {
		return fmt.Errorf("invalid recordedAt %q: timezone offset minute out of range", ts)
	}
	return nil
}

// RevisionRecord is the storage wire record persisted in *_revision collections
// matching the (revision, envelope_json) SQLite column layout.
type RevisionRecord struct {
	Revision int64  `json:"revision"`
	Envelope string `json:"envelope_json"`
}

// VersionedEnvelope wraps a domain payload with immutable revision metadata,
// bi-temporal timestamps, and optional provenance references.
// Its JSON wire format is byte-identical to planning.VersionedEnvelope[T].
type VersionedEnvelope[T any] struct {
	SchemaVersion int            `json:"schemaVersion"`
	Revision      string         `json:"revision"`
	Status        EnvelopeStatus `json:"status"`
	EffectiveAt   string         `json:"effectiveAt"`             // strict civil date YYYY-MM-DD
	RecordedAt    string         `json:"recordedAt"`              // UTC RFC3339 or RFC3339Nano
	ActorEntityID string         `json:"actorEntityId,omitempty"` // optional C1/C2 actor provenance
	SourceDocID   string         `json:"sourceDocId,omitempty"`   // optional C2 document provenance
	ProposalID    string         `json:"proposalId,omitempty"`    // optional proposal provenance
	Payload       T              `json:"payload"`
}

// UpcasterFunc deterministically transforms a record payload from schema version v
// to schema version v+1. Upcasters must be strictly pure (no clock reads,
// randomness, I/O, or storage writes).
type UpcasterFunc func(payload json.RawMessage) (json.RawMessage, error)

// EncodeEnvelope validates env's metadata and payload and serializes it to
// canonical UTF-8 JSON that DecodeVersioned accepts.
func EncodeEnvelope[T any](env VersionedEnvelope[T]) ([]byte, error) {
	if env.SchemaVersion < 1 {
		return nil, fmt.Errorf("invalid record schema version %d", env.SchemaVersion)
	}
	if err := validateEnvelopeFields(
		env.Revision,
		env.Status,
		env.EffectiveAt,
		env.RecordedAt,
		env.ActorEntityID,
		env.SourceDocID,
		env.ProposalID,
	); err != nil {
		return nil, err
	}
	payloadRaw, err := json.Marshal(env.Payload)
	if err != nil {
		return nil, fmt.Errorf("encode envelope payload: %w", err)
	}
	if !utf8.Valid(payloadRaw) {
		return nil, errors.New("envelope payload must be valid UTF-8")
	}
	trimmedPayload := bytes.TrimSpace(payloadRaw)
	if len(trimmedPayload) == 0 || !json.Valid(trimmedPayload) {
		return nil, errors.New("envelope payload must be valid UTF-8 JSON")
	}
	if env.Status == EnvelopeStatusActive && bytes.Equal(trimmedPayload, []byte("null")) {
		return nil, errors.New("active envelope requires non-null payload")
	}
	encoded, err := json.Marshal(VersionedEnvelope[json.RawMessage]{
		SchemaVersion: env.SchemaVersion,
		Revision:      env.Revision,
		Status:        env.Status,
		EffectiveAt:   env.EffectiveAt,
		RecordedAt:    env.RecordedAt,
		ActorEntityID: env.ActorEntityID,
		SourceDocID:   env.SourceDocID,
		ProposalID:    env.ProposalID,
		Payload:       json.RawMessage(trimmedPayload),
	})
	if err != nil {
		return nil, err
	}
	if !utf8.Valid(encoded) {
		return nil, errors.New("versioned envelope must be valid UTF-8")
	}
	return encoded, nil
}

// DecodeVersioned strictly validates a UTF-8 JSON VersionedEnvelope, runs pure
// sequential upcasters on cloned payload buffers when schemaVersion < targetVersion,
// fails closed with ErrUnsupportedSchemaVersion on schemaVersion > targetVersion or
// missing intermediate upcaster steps, and returns the decoded envelope with
// SchemaVersion set to targetVersion.
func DecodeVersioned[T any](raw []byte, targetVersion int, upcasters map[int]UpcasterFunc) (VersionedEnvelope[T], error) {
	var zero VersionedEnvelope[T]
	if targetVersion < 1 {
		return zero, fmt.Errorf("invalid target schema version %d", targetVersion)
	}
	if !utf8.Valid(raw) {
		return zero, errors.New("versioned envelope must be valid UTF-8")
	}

	rawEnv, rawPayload, hasPayload, hasSchemaVersion, err := decodeRawEnvelope(raw)
	if err != nil {
		return zero, err
	}

	if !hasSchemaVersion || rawEnv.SchemaVersion < 1 {
		return zero, fmt.Errorf("invalid record schema version %d", rawEnv.SchemaVersion)
	}
	if rawEnv.SchemaVersion > targetVersion {
		return zero, fmt.Errorf("%w: record schemaVersion %d exceeds supported version %d", ErrUnsupportedSchemaVersion, rawEnv.SchemaVersion, targetVersion)
	}

	if err := validateEnvelopeFields(
		rawEnv.Revision,
		rawEnv.Status,
		rawEnv.EffectiveAt,
		rawEnv.RecordedAt,
		rawEnv.ActorEntityID,
		rawEnv.SourceDocID,
		rawEnv.ProposalID,
	); err != nil {
		return zero, err
	}

	if rawEnv.Status == EnvelopeStatusActive {
		trimmed := bytes.TrimSpace(rawPayload)
		if !hasPayload || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return zero, errors.New("active envelope requires non-null payload")
		}
	}

	payload := cloneBytes(bytes.TrimSpace(rawPayload))
	emptyTombstone := rawEnv.Status == EnvelopeStatusTombstoned && isEmptyTombstonePayload(hasPayload, payload)

	for v := rawEnv.SchemaVersion; v < targetVersion; v++ {
		fn := upcasters[v]
		if fn == nil {
			return zero, fmt.Errorf("%w: missing upcaster from v%d to v%d", ErrUnsupportedSchemaVersion, v, v+1)
		}
		if emptyTombstone {
			continue
		}
		nextPayload, err := fn(cloneBytes(payload))
		if err != nil {
			return zero, fmt.Errorf("upcast envelope payload from v%d to v%d: %w", v, v+1, err)
		}
		if !utf8.Valid(nextPayload) {
			return zero, fmt.Errorf("upcaster from v%d to v%d returned non-UTF-8 payload", v, v+1)
		}
		trimmedNext := bytes.TrimSpace(nextPayload)
		if len(trimmedNext) == 0 || !json.Valid(trimmedNext) {
			return zero, fmt.Errorf("upcaster from v%d to v%d returned invalid JSON payload", v, v+1)
		}
		if rawEnv.Status == EnvelopeStatusActive && bytes.Equal(trimmedNext, []byte("null")) {
			return zero, fmt.Errorf("upcaster from v%d to v%d returned null payload for active envelope", v, v+1)
		}
		payload = cloneBytes(trimmedNext)
		emptyTombstone = rawEnv.Status == EnvelopeStatusTombstoned && isEmptyTombstonePayload(true, payload)
	}

	var decoded T
	if !emptyTombstone {
		if err := json.Unmarshal(payload, &decoded); err != nil {
			return zero, fmt.Errorf("decode envelope payload: %w", err)
		}
	}

	return VersionedEnvelope[T]{
		SchemaVersion: targetVersion,
		Revision:      rawEnv.Revision,
		Status:        rawEnv.Status,
		EffectiveAt:   rawEnv.EffectiveAt,
		RecordedAt:    rawEnv.RecordedAt,
		ActorEntityID: rawEnv.ActorEntityID,
		SourceDocID:   rawEnv.SourceDocID,
		ProposalID:    rawEnv.ProposalID,
		Payload:       decoded,
	}, nil
}

type envelopeHeader struct {
	SchemaVersion int
	Revision      string
	Status        EnvelopeStatus
	EffectiveAt   string
	RecordedAt    string
	ActorEntityID string
	SourceDocID   string
	ProposalID    string
}

func decodeRawEnvelope(raw []byte) (envelopeHeader, json.RawMessage, bool, bool, error) {
	var hdr envelopeHeader
	dec := json.NewDecoder(bytes.NewReader(raw))
	tok, err := dec.Token()
	if err != nil {
		return hdr, nil, false, false, fmt.Errorf("invalid versioned envelope JSON: %w", err)
	}
	if delim, ok := tok.(json.Delim); !ok || delim != '{' {
		return hdr, nil, false, false, errors.New("versioned envelope must be a JSON object")
	}

	seen := make(map[string]bool, 9)
	var rawPayload json.RawMessage
	var hasPayload bool

	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return hdr, nil, false, false, fmt.Errorf("invalid versioned envelope JSON: %w", err)
		}
		key, ok := keyTok.(string)
		if !ok {
			return hdr, nil, false, false, errors.New("invalid versioned envelope key")
		}
		if seen[key] {
			return hdr, nil, false, false, fmt.Errorf("duplicate envelope field %q", key)
		}
		seen[key] = true

		var val json.RawMessage
		if err := dec.Decode(&val); err != nil {
			return hdr, nil, false, false, fmt.Errorf("invalid envelope field %q: %w", key, err)
		}
		trimmed := bytes.TrimSpace(val)

		switch key {
		case "schemaVersion":
			if bytes.Equal(trimmed, []byte("null")) {
				return hdr, nil, false, false, errors.New("envelope field \"schemaVersion\" must not be null")
			}
			if err := json.Unmarshal(trimmed, &hdr.SchemaVersion); err != nil {
				return hdr, nil, false, false, fmt.Errorf("invalid envelope field \"schemaVersion\": %w", err)
			}
		case "revision":
			if err := decodeNonNullString(key, trimmed, &hdr.Revision); err != nil {
				return hdr, nil, false, false, err
			}
		case "status":
			var status string
			if err := decodeNonNullString(key, trimmed, &status); err != nil {
				return hdr, nil, false, false, err
			}
			hdr.Status = EnvelopeStatus(status)
		case "effectiveAt":
			if err := decodeNonNullString(key, trimmed, &hdr.EffectiveAt); err != nil {
				return hdr, nil, false, false, err
			}
		case "recordedAt":
			if err := decodeNonNullString(key, trimmed, &hdr.RecordedAt); err != nil {
				return hdr, nil, false, false, err
			}
		case "actorEntityId":
			if err := decodeNonNullString(key, trimmed, &hdr.ActorEntityID); err != nil {
				return hdr, nil, false, false, err
			}
		case "sourceDocId":
			if err := decodeNonNullString(key, trimmed, &hdr.SourceDocID); err != nil {
				return hdr, nil, false, false, err
			}
		case "proposalId":
			if err := decodeNonNullString(key, trimmed, &hdr.ProposalID); err != nil {
				return hdr, nil, false, false, err
			}
		case "payload":
			rawPayload = val
			hasPayload = true
		default:
			return hdr, nil, false, false, fmt.Errorf("unknown envelope field %q", key)
		}
	}

	endTok, err := dec.Token()
	if err != nil {
		return hdr, nil, false, false, fmt.Errorf("invalid versioned envelope JSON: %w", err)
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return hdr, nil, false, false, errors.New("expected closing brace for versioned envelope")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return hdr, nil, false, false, errors.New("trailing data after versioned envelope")
	}

	return hdr, rawPayload, hasPayload, seen["schemaVersion"], nil
}

func decodeNonNullString(field string, trimmed []byte, dst *string) error {
	if bytes.Equal(trimmed, []byte("null")) {
		return fmt.Errorf("envelope field %q must not be null", field)
	}
	if err := json.Unmarshal(trimmed, dst); err != nil {
		return fmt.Errorf("invalid envelope field %q: %w", field, err)
	}
	return nil
}

func validateEnvelopeFields(
	revision string,
	status EnvelopeStatus,
	effectiveAt string,
	recordedAt string,
	actorEntityID string,
	sourceDocID string,
	proposalID string,
) error {
	if _, err := ParseCanonicalRevision(revision); err != nil {
		return err
	}
	if status != EnvelopeStatusActive && status != EnvelopeStatusTombstoned {
		return fmt.Errorf("invalid envelope status %q: must be %q or %q", status, EnvelopeStatusActive, EnvelopeStatusTombstoned)
	}
	if err := ValidateEffectiveAt(effectiveAt); err != nil {
		return err
	}
	if _, err := ValidateRecordedAt(recordedAt); err != nil {
		return err
	}
	if err := validateProvenanceField("actorEntityId", actorEntityID); err != nil {
		return err
	}
	if err := validateProvenanceField("sourceDocId", sourceDocID); err != nil {
		return err
	}
	if err := validateProvenanceField("proposalId", proposalID); err != nil {
		return err
	}
	return nil
}

func validateProvenanceField(name, value string) error {
	if value == "" {
		return nil
	}
	if !utf8.ValidString(value) {
		return fmt.Errorf("invalid %s: must be valid UTF-8", name)
	}
	if utf8.RuneCountInString(value) > maxEnvelopeProvenanceRunes {
		return fmt.Errorf("invalid %s: exceeds %d runes", name, maxEnvelopeProvenanceRunes)
	}
	for _, r := range value {
		if r == 0 || unicode.IsControl(r) {
			return fmt.Errorf("invalid %s: must not contain control characters", name)
		}
	}
	return nil
}

func isEmptyTombstonePayload(hasPayload bool, trimmed []byte) bool {
	if !hasPayload || len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return true
	}
	if trimmed[0] == '{' && trimmed[len(trimmed)-1] == '}' {
		return len(bytes.TrimSpace(trimmed[1:len(trimmed)-1])) == 0
	}
	return false
}

func cloneBytes(b []byte) []byte {
	if b == nil {
		return nil
	}
	cp := make([]byte, len(b))
	copy(cp, b)
	return cp
}

func cloneStrings(s []string) []string {
	cp := make([]string, len(s))
	copy(cp, s)
	return cp
}

// DualWriteRequest describes an atomic write or tombstone spanning a *_current
// projection collection and its companion append-only *_revision collection.
type DualWriteRequest struct {
	CurrentCollection  string          // e.g. "v1/equitygrant"
	RevisionCollection string          // e.g. "v1/equitygrant_rev"
	EntityParts        []string        // 1+ key parts, e.g. [id] or [kind, id]
	CurrentValue       []byte          // serialized row for *_current (omitted on TombstoneDual)
	SchemaVersion      int             // >= 1
	Revision           int64           // monotonic positive counter >= 1
	EffectiveAt        string          // strict YYYY-MM-DD
	RecordedAt         time.Time       // UTC timestamp (normalized RFC3339Nano)
	ActorEntityID      string          // optional
	SourceDocID        string          // optional
	ProposalID         string          // optional
	Payload            json.RawMessage // active payload or optional tombstone payload
	// SeedPrior is an optional lazy-seed callback invoked inside the same
	// transaction before appending Revision (for example to seed a pre-v13
	// legacy row in memory/PostgreSQL stores).
	SeedPrior func(tx household.Writer) error
}

// WriteDual atomically appends an active VersionedEnvelope to RevisionCollection
// at (EntityParts..., FormatRevisionKey(Revision)) and writes CurrentValue to
// CurrentCollection at EntityParts inside the caller's transaction.
// Any incoming revision at or below the entity's latest persisted revision
// (before or after SeedPrior) fails with ErrRevisionConflict.
func WriteDual(tx household.Writer, req DualWriteRequest) error {
	if len(req.CurrentValue) == 0 {
		return errors.New("current value is required for dual write")
	}
	currentKey, revKey, revBytes, err := prepareDualWrite(tx, req, EnvelopeStatusActive)
	if err != nil {
		return err
	}
	if err := appendRevisionRecord(tx, revKey, currentKey.Parts, req.Revision, revBytes, req.SeedPrior); err != nil {
		return err
	}
	return tx.Put(currentKey, cloneBytes(req.CurrentValue))
}

// TombstoneDual atomically appends a tombstoned VersionedEnvelope to
// RevisionCollection at (EntityParts..., FormatRevisionKey(Revision)) and deletes
// EntityParts from CurrentCollection inside the caller's transaction without
// hard-deleting any revision history.
// Any incoming revision at or below the entity's latest persisted revision
// (before or after SeedPrior) fails with ErrRevisionConflict.
func TombstoneDual(tx household.Writer, req DualWriteRequest) error {
	currentKey, revKey, revBytes, err := prepareDualWrite(tx, req, EnvelopeStatusTombstoned)
	if err != nil {
		return err
	}
	if err := appendRevisionRecord(tx, revKey, currentKey.Parts, req.Revision, revBytes, req.SeedPrior); err != nil {
		return err
	}
	return tx.Delete(currentKey)
}

// LatestRevision returns the highest persisted revision number for entityParts
// in revisionCollection, or 0 when no revisions exist yet.
func LatestRevision(r household.Reader, revisionCollection string, entityParts []string) (int64, error) {
	if r == nil {
		return 0, errors.New("household reader is required")
	}
	if revisionCollection == "" {
		return 0, errors.New("revision collection is required")
	}
	if len(entityParts) == 0 {
		return 0, errors.New("entity key parts are required")
	}
	opts := household.ScanOptions{
		Prefix:  cloneStrings(entityParts),
		Reverse: true,
		Limit:   1,
	}
	if err := household.ValidateScan(revisionCollection, opts); err != nil {
		return 0, err
	}
	rows, err := r.Scan(revisionCollection, opts)
	if err != nil {
		return 0, err
	}
	if len(rows) == 0 {
		return 0, nil
	}
	row := rows[0]
	if len(row.Parts) != len(entityParts)+1 {
		return 0, fmt.Errorf("unexpected revision key shape in %q: got %d parts, want %d", revisionCollection, len(row.Parts), len(entityParts)+1)
	}
	return ParseRevisionKey(row.Parts[len(entityParts)])
}

func prepareDualWrite(tx household.Writer, req DualWriteRequest, status EnvelopeStatus) (household.Key, household.Key, []byte, error) {
	if tx == nil {
		return household.Key{}, household.Key{}, nil, errors.New("household writer is required")
	}
	if req.CurrentCollection == "" {
		return household.Key{}, household.Key{}, nil, errors.New("current collection is required")
	}
	if req.RevisionCollection == "" {
		return household.Key{}, household.Key{}, nil, errors.New("revision collection is required")
	}
	if req.CurrentCollection == req.RevisionCollection {
		return household.Key{}, household.Key{}, nil, errors.New("current and revision collections must be distinct")
	}
	if len(req.EntityParts) == 0 {
		return household.Key{}, household.Key{}, nil, errors.New("entity key parts are required")
	}
	if req.Revision < 1 {
		return household.Key{}, household.Key{}, nil, fmt.Errorf("invalid revision %d: must be >= 1", req.Revision)
	}
	if req.RecordedAt.IsZero() {
		return household.Key{}, household.Key{}, nil, errors.New("recordedAt timestamp is required")
	}
	recordedUTC := req.RecordedAt.UTC()
	if recordedUTC.Year() < 1 || recordedUTC.Year() > 9999 {
		return household.Key{}, household.Key{}, nil, fmt.Errorf("invalid recordedAt year %d: must be in [1, 9999]", recordedUTC.Year())
	}

	currentKey := household.Key{
		Collection: req.CurrentCollection,
		Parts:      cloneStrings(req.EntityParts),
	}
	if err := household.ValidateKey(currentKey); err != nil {
		return household.Key{}, household.Key{}, nil, err
	}
	revParts := make([]string, len(req.EntityParts)+1)
	copy(revParts, req.EntityParts)
	revParts[len(req.EntityParts)] = FormatRevisionKey(req.Revision)
	revKey := household.Key{
		Collection: req.RevisionCollection,
		Parts:      revParts,
	}
	if err := household.ValidateKey(revKey); err != nil {
		return household.Key{}, household.Key{}, nil, err
	}

	trimmedPayload := bytes.TrimSpace(req.Payload)
	if status == EnvelopeStatusActive {
		if len(trimmedPayload) == 0 || bytes.Equal(trimmedPayload, []byte("null")) {
			return household.Key{}, household.Key{}, nil, errors.New("active envelope requires non-null payload")
		}
		if !utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload) {
			return household.Key{}, household.Key{}, nil, errors.New("envelope payload must be valid UTF-8 JSON")
		}
	} else {
		if len(trimmedPayload) == 0 {
			trimmedPayload = []byte("null")
		} else if !utf8.Valid(trimmedPayload) || !json.Valid(trimmedPayload) {
			return household.Key{}, household.Key{}, nil, errors.New("envelope payload must be valid UTF-8 JSON")
		}
	}

	env := VersionedEnvelope[json.RawMessage]{
		SchemaVersion: req.SchemaVersion,
		Revision:      strconv.FormatInt(req.Revision, 10),
		Status:        status,
		EffectiveAt:   req.EffectiveAt,
		RecordedAt:    recordedUTC.Format(time.RFC3339Nano),
		ActorEntityID: req.ActorEntityID,
		SourceDocID:   req.SourceDocID,
		ProposalID:    req.ProposalID,
		Payload:       json.RawMessage(cloneBytes(trimmedPayload)),
	}
	envJSON, err := EncodeEnvelope(env)
	if err != nil {
		return household.Key{}, household.Key{}, nil, err
	}
	revBytes, err := json.Marshal(RevisionRecord{
		Revision: req.Revision,
		Envelope: string(envJSON),
	})
	if err != nil {
		return household.Key{}, household.Key{}, nil, err
	}
	return currentKey, revKey, revBytes, nil
}

func appendRevisionRecord(
	tx household.Writer,
	revKey household.Key,
	entityParts []string,
	rev int64,
	revBytes []byte,
	seedPrior func(tx household.Writer) error,
) error {
	latest, err := LatestRevision(tx, revKey.Collection, entityParts)
	if err != nil {
		return err
	}
	if rev <= latest {
		return fmt.Errorf("%w: revision %d is not greater than latest revision %d in %q", ErrRevisionConflict, rev, latest, revKey.Collection)
	}
	if seedPrior != nil {
		if err := seedPrior(tx); err != nil {
			return err
		}
		latest, err = LatestRevision(tx, revKey.Collection, entityParts)
		if err != nil {
			return err
		}
		if rev <= latest {
			return fmt.Errorf("%w: revision %d is not greater than latest revision %d in %q", ErrRevisionConflict, rev, latest, revKey.Collection)
		}
	}
	return tx.Put(revKey, revBytes)
}
