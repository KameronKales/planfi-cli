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
	target, cleanup, err := newDisposableMemoryTarget()
	if err != nil {
		return newError(ErrorCodeCommandFailed, "failed to create disposable verification store")
	}
	defer cleanup()

	if _, err := storage.ImportSnapshot(ctx, target, bytes.NewReader(snapBytes)); err != nil {
		return classifyBundleIntegrityError(err, "portable household snapshot failed validation")
	}
	if _, err := storage.Verify(ctx, target); err != nil {
		return classifyBundleIntegrityError(err, "portable household snapshot failed verification")
	}
	return nil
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

func snapshotHasRecords(snap storage.Snapshot, collectionName string) bool {
	for _, col := range snap.Collections {
		if col.Name == collectionName {
			return len(col.Records) > 0
		}
	}
	return false
}

type parityChecksumBody struct {
	Format        string                       `json:"format"`
	SchemaVersion int                          `json:"schema_version"`
	Collections   []storage.SnapshotCollection `json:"collections"`
}

func computeCanonicalSnapshotDigest(format string, schemaVersion int, cols []storage.SnapshotCollection) (string, error) {
	raw, err := json.Marshal(parityChecksumBody{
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

func canonicalizeJSONValue(raw json.RawMessage) ([]byte, error) {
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
	out, err := json.Marshal(v)
	if err != nil {
		return nil, newError(ErrorCodeInvalidBundle, "failed to canonicalize snapshot record")
	}
	return out, nil
}

func isValidAutoSeededStartRecords(recs []storage.SnapshotRecord) bool {
	if len(recs) == 0 {
		return true
	}
	if len(recs) != 1 {
		return false
	}
	if !slices.Equal(recs[0].Parts, []string{"1"}) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(recs[0].Value))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || len(obj) != 1 {
		return false
	}
	num, ok := obj["since_ms"].(json.Number)
	if !ok {
		return false
	}
	val, err := num.Int64()
	return err == nil && val >= 0
}

// compareCanonicalSnapshots enforces exact logical parity across two
// HouseholdSnapshot/v1 snapshots at the same schema version: every collection
// name, record key, canonical value, revision entry, and deterministic SHA-256
// digest must agree. When allowAutoSeededStart is true (meaning the original
// portable snapshot exported from a non-SQLite source contained zero start
// rows), the singleton history_start timestamp seeded by SQLite 001.sql is
// validated structurally and normalized out of the parity digest so export-time
// and verify-time timestamps do not cause false mismatches.
func compareCanonicalSnapshots(a, b storage.Snapshot, allowAutoSeededStart bool, canonicalizeValues bool) error {
	if a.Format != storage.SnapshotFormat || b.Format != storage.SnapshotFormat {
		return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot formats disagree")
	}
	if a.SchemaVersion != b.SchemaVersion {
		return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot schema versions disagree")
	}
	if !allowAutoSeededStart && !canonicalizeValues {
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
		if allowAutoSeededStart && colA.Name == "start" {
			if !isValidAutoSeededStartRecords(colA.Records) || !isValidAutoSeededStartRecords(colB.Records) {
				return newError(ErrorCodeInvalidBundle, "SQLite database and portable snapshot start records disagree")
			}
			normA[i] = storage.SnapshotCollection{Name: colA.Name, Records: []storage.SnapshotRecord{}}
			normB[i] = storage.SnapshotCollection{Name: colB.Name, Records: []storage.SnapshotRecord{}}
			continue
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

			var valA, valB []byte
			if canonicalizeValues {
				var err error
				valA, err = canonicalizeJSONValue(rA.Value)
				if err != nil {
					return err
				}
				valB, err = canonicalizeJSONValue(rB.Value)
				if err != nil {
					return err
				}
			} else {
				var bufA, bufB bytes.Buffer
				if err := json.Compact(&bufA, rA.Value); err != nil {
					return newError(ErrorCodeInvalidBundle, "portable snapshot record is malformed")
				}
				if err := json.Compact(&bufB, rB.Value); err != nil {
					return newError(ErrorCodeInvalidBundle, "SQLite snapshot record is malformed")
				}
				valA = bufA.Bytes()
				valB = bufB.Bytes()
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
