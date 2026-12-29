package continuity

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"math/big"
	"slices"
	"strings"
	"sync"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
	"github.com/KameronKales/planfi-cli/internal/storage"
)

const ephemeralMemScheme = "planficontinuityverify"

var (
	ephemeralMemOnce   sync.Once
	ephemeralMemRegErr error
	ephemeralMemMu     sync.Mutex
	ephemeralMemStores = map[string]household.Store{}
)

type nonClosingStore struct {
	household.Store
}

func (nonClosingStore) Close() error { return nil }

func newDisposableMemoryTarget() (string, func(), error) {
	ephemeralMemOnce.Do(func() {
		ephemeralMemRegErr = storage.Register(ephemeralMemScheme, func(_ context.Context, target string) (household.Store, error) {
			token := strings.TrimPrefix(target, ephemeralMemScheme+"://")
			ephemeralMemMu.Lock()
			st, ok := ephemeralMemStores[token]
			ephemeralMemMu.Unlock()
			if !ok {
				return nil, errors.New("disposable verification store not found")
			}
			return nonClosingStore{Store: st}, nil
		})
	})
	if ephemeralMemRegErr != nil {
		return "", func() {}, ephemeralMemRegErr
	}
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", func() {}, err
	}
	token := hex.EncodeToString(raw[:])
	mem := memory.New()
	ephemeralMemMu.Lock()
	ephemeralMemStores[token] = mem
	ephemeralMemMu.Unlock()

	cleanup := func() {
		ephemeralMemMu.Lock()
		delete(ephemeralMemStores, token)
		ephemeralMemMu.Unlock()
		_ = mem.Close()
	}
	return ephemeralMemScheme + "://" + token, cleanup, nil
}

func verifyPortableSnapshotInMemory(ctx context.Context, snapBytes []byte) error {
	_, err := verifyAndExportPortableSnapshotInMemory(ctx, snapBytes)
	return err
}

func verifyAndExportPortableSnapshotInMemory(ctx context.Context, snapBytes []byte) (storage.Snapshot, error) {
	target, cleanup, err := newDisposableMemoryTarget()
	if err != nil {
		return storage.Snapshot{}, newError(ErrorCodeCommandFailed, "failed to create disposable verification store")
	}
	defer cleanup()

	if _, err := storage.ImportSnapshot(ctx, target, bytes.NewReader(snapBytes)); err != nil {
		return storage.Snapshot{}, classifyBundleIntegrityError(err, "portable household snapshot failed validation")
	}
	if _, err := storage.Verify(ctx, target); err != nil {
		return storage.Snapshot{}, classifyBundleIntegrityError(err, "portable household snapshot failed verification")
	}
	var buf bytes.Buffer
	if _, err := storage.ExportSnapshot(ctx, target, &buf); err != nil {
		return storage.Snapshot{}, classifyBundleIntegrityError(err, "failed to export portable verification snapshot")
	}
	defer clear(buf.Bytes())
	return decodeCanonicalSnapshot(buf.Bytes())
}

func decodeCanonicalSnapshot(raw []byte) (storage.Snapshot, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var snap storage.Snapshot
	if err := dec.Decode(&snap); err != nil {
		return storage.Snapshot{}, newError(ErrorCodeInvalidBundle, "portable household snapshot is malformed")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return storage.Snapshot{}, newError(ErrorCodeInvalidBundle, "portable household snapshot contains trailing data")
	}
	return snap, nil
}

type parityChecksumBody struct {
	Format        string                       `json:"format"`
	SchemaVersion int                          `json:"schema_version"`
	Collections   []storage.SnapshotCollection `json:"collections"`
}

type snapshotParityMode struct {
	canonicalizeValues                  bool
	canonicalizeLegacyBackfillEnvelopes bool
}

func isLegacyBackfillRevisionCollection(colName string) bool {
	switch colName {
	case "quote_obs", "scenario_rev", "equitygrant_rev", "realestate_rev", "hsareceipt_rev", "currency_rev":
		return true
	default:
		return false
	}
}

func computeCanonicalSnapshotDigest(format string, schemaVersion int, cols []storage.SnapshotCollection) (string, error) {
	raw, err := marshalCanonicalJSON(parityChecksumBody{
		Format:        format,
		SchemaVersion: schemaVersion,
		Collections:   cols,
	})
	if err != nil {
		return "", newError(ErrorCodeCommandFailed, "failed to compute snapshot parity digest")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

func marshalCanonicalJSON(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}

// canonicalizeDecimalNumber converts any RFC 8259 JSON number into a unique,
// exact arbitrary-precision canonical JSON number spelling without float64
// rounding loss, so equivalent decimal spellings (such as 1.0e-05 and 0.00001)
// match while any genuinely distinct numeric value remains distinct.
func canonicalizeDecimalNumber(num json.Number) (json.Number, error) {
	s := num.String()
	if s == "" {
		return "", newError(ErrorCodeInvalidBundle, "snapshot record contains empty JSON number")
	}
	neg := false
	if s[0] == '-' {
		neg = true
		s = s[1:]
		if s == "" {
			return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON number")
		}
	}

	mantissa := s
	exp := new(big.Int)
	if idx := strings.IndexAny(s, "eE"); idx >= 0 {
		mantissa = s[:idx]
		expStr := s[idx+1:]
		if expStr == "" {
			return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON exponent")
		}
		expDigits := expStr
		if expDigits[0] == '+' || expDigits[0] == '-' {
			expDigits = expDigits[1:]
		}
		if expDigits == "" {
			return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON exponent")
		}
		for i := 0; i < len(expDigits); i++ {
			if expDigits[i] < '0' || expDigits[i] > '9' {
				return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON exponent")
			}
		}
		if _, ok := exp.SetString(expStr, 10); !ok {
			return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON exponent")
		}
	}

	intPart := mantissa
	fracPart := ""
	if dot := strings.IndexByte(mantissa, '.'); dot >= 0 {
		intPart = mantissa[:dot]
		fracPart = mantissa[dot+1:]
		if fracPart == "" || strings.IndexByte(fracPart, '.') >= 0 {
			return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON decimal")
		}
	}
	if intPart == "" {
		return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON number")
	}
	for i := 0; i < len(intPart); i++ {
		if intPart[i] < '0' || intPart[i] > '9' {
			return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON digit")
		}
	}
	for i := 0; i < len(fracPart); i++ {
		if fracPart[i] < '0' || fracPart[i] > '9' {
			return "", newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON digit")
		}
	}

	digits := strings.TrimLeft(intPart+fracPart, "0")
	if digits == "" {
		return json.Number("0"), nil
	}
	if len(fracPart) > 0 {
		exp.Sub(exp, big.NewInt(int64(len(fracPart))))
	}
	trimmed := strings.TrimRight(digits, "0")
	if trailing := len(digits) - len(trimmed); trailing > 0 {
		exp.Add(exp, big.NewInt(int64(trailing)))
		digits = trimmed
	}

	sign := ""
	if neg {
		sign = "-"
	}
	if exp.Sign() == 0 {
		return json.Number(sign + digits), nil
	}
	return json.Number(sign + digits + "e" + exp.String()), nil
}

func canonicalizeJSONNode(v any) (any, error) {
	switch x := v.(type) {
	case json.Number:
		return canonicalizeDecimalNumber(x)
	case map[string]any:
		out := make(map[string]any, len(x))
		for k, val := range x {
			norm, err := canonicalizeJSONNode(val)
			if err != nil {
				return nil, err
			}
			out[k] = norm
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			norm, err := canonicalizeJSONNode(val)
			if err != nil {
				return nil, err
			}
			out[i] = norm
		}
		return out, nil
	default:
		return x, nil
	}
}

func decodeCanonicalJSONNode(raw []byte) (any, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, newError(ErrorCodeInvalidBundle, "snapshot record contains invalid JSON")
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return nil, newError(ErrorCodeInvalidBundle, "snapshot record contains trailing JSON")
	}
	return canonicalizeJSONNode(v)
}

func canonicalizeJSONValue(raw json.RawMessage) ([]byte, error) {
	norm, err := decodeCanonicalJSONNode(raw)
	if err != nil {
		return nil, err
	}
	out, err := marshalCanonicalJSON(norm)
	if err != nil {
		return nil, newError(ErrorCodeInvalidBundle, "failed to canonicalize snapshot record")
	}
	return out, nil
}

func canonicalizeSnapshotRecord(colName string, raw json.RawMessage, mode snapshotParityMode) ([]byte, error) {
	canonicalizeEnv := mode.canonicalizeLegacyBackfillEnvelopes && isLegacyBackfillRevisionCollection(colName)
	if !mode.canonicalizeValues && !canonicalizeEnv {
		var buf bytes.Buffer
		if err := json.Compact(&buf, raw); err != nil {
			return nil, newError(ErrorCodeInvalidBundle, "snapshot record is malformed")
		}
		return buf.Bytes(), nil
	}

	norm, err := decodeCanonicalJSONNode(raw)
	if err != nil {
		return nil, err
	}

	if canonicalizeEnv {
		if fields, ok := norm.(map[string]any); ok {
			if envStr, ok := fields["envelope_json"].(string); ok {
				envNorm, err := decodeCanonicalJSONNode([]byte(envStr))
				if err != nil {
					return nil, err
				}
				envBytes, err := marshalCanonicalJSON(envNorm)
				if err != nil {
					return nil, newError(ErrorCodeInvalidBundle, "failed to canonicalize legacy revision envelope")
				}
				fields["envelope_json"] = string(envBytes)
			}
		}
	}

	out, err := marshalCanonicalJSON(norm)
	if err != nil {
		return nil, newError(ErrorCodeInvalidBundle, "failed to canonicalize snapshot record")
	}
	return out, nil
}

// compareCanonicalSnapshots enforces exact logical parity across two
// HouseholdSnapshot/v1 snapshots at the same schema version: every collection
// name (including history_start), record key, canonical value, revision entry,
// and deterministic SHA-256 digest must agree.
func compareCanonicalSnapshots(a, b storage.Snapshot, canonicalizeValues bool) error {
	return compareCanonicalSnapshotsWithMode(a, b, snapshotParityMode{
		canonicalizeValues: canonicalizeValues,
	})
}

func compareCanonicalSnapshotsWithMode(a, b storage.Snapshot, mode snapshotParityMode) error {
	if a.Format != storage.SnapshotFormat || b.Format != storage.SnapshotFormat {
		return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot formats disagree")
	}
	if a.SchemaVersion != b.SchemaVersion {
		return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot schema versions disagree")
	}
	if !mode.canonicalizeValues && !mode.canonicalizeLegacyBackfillEnvelopes {
		if subtle.ConstantTimeCompare([]byte(a.SHA256), []byte(b.SHA256)) != 1 {
			return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot disagree")
		}
	}
	if len(a.Collections) != len(b.Collections) {
		return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot collections disagree")
	}

	normA := make([]storage.SnapshotCollection, len(a.Collections))
	normB := make([]storage.SnapshotCollection, len(b.Collections))

	for i := range a.Collections {
		colA := a.Collections[i]
		colB := b.Collections[i]
		if colA.Name != colB.Name {
			return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot collection order disagrees")
		}
		if len(colA.Records) != len(colB.Records) {
			return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot record counts disagree")
		}

		recsA := make([]storage.SnapshotRecord, len(colA.Records))
		recsB := make([]storage.SnapshotRecord, len(colB.Records))
		for j := range colA.Records {
			rA := colA.Records[j]
			rB := colB.Records[j]
			if !slices.Equal(rA.Parts, rB.Parts) {
				return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot record keys disagree")
			}

			valA, err := canonicalizeSnapshotRecord(colA.Name, rA.Value, mode)
			if err != nil {
				return err
			}
			valB, err := canonicalizeSnapshotRecord(colB.Name, rB.Value, mode)
			if err != nil {
				return err
			}
			if !bytes.Equal(valA, valB) {
				return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot record values disagree")
			}
			recsA[j] = storage.SnapshotRecord{Parts: rA.Parts, Value: json.RawMessage(valA)}
			recsB[j] = storage.SnapshotRecord{Parts: rB.Parts, Value: json.RawMessage(valB)}
		}
		normA[i] = storage.SnapshotCollection{Name: colA.Name, Records: recsA}
		normB[i] = storage.SnapshotCollection{Name: colB.Name, Records: recsB}
	}

	digestA, err := computeCanonicalSnapshotDigest(a.Format, a.SchemaVersion, normA)
	if err != nil {
		return err
	}
	digestB, err := computeCanonicalSnapshotDigest(b.Format, b.SchemaVersion, normB)
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare([]byte(digestA), []byte(digestB)) != 1 {
		return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot digests disagree")
	}
	return nil
}
