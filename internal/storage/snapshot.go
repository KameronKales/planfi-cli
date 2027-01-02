package storage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	// SnapshotFormat identifies the portable checksummed JSON household snapshot contract.
	SnapshotFormat = "HouseholdSnapshot/v1"
	// MaxSnapshotBytes bounds the maximum serialized JSON snapshot accepted by ImportSnapshot.
	MaxSnapshotBytes int64 = 64 << 20
)

// SnapshotRecord holds one logical key/value entry inside a portable household snapshot.
type SnapshotRecord struct {
	Parts []string        `json:"parts"`
	Value json.RawMessage `json:"value"`
}

// SnapshotCollection groups all logical records for one storage collection in key order.
type SnapshotCollection struct {
	Name    string           `json:"name"`
	Records []SnapshotRecord `json:"records"`
}

// Snapshot is the wire document for HouseholdSnapshot/v1.
type Snapshot struct {
	Format        string               `json:"format"`
	SchemaVersion int                  `json:"schema_version"`
	ExportedAt    string               `json:"exported_at"`
	SHA256        string               `json:"sha256"`
	Collections   []SnapshotCollection `json:"collections"`
}

// SnapshotReceipt summarizes a completed snapshot export or import without exposing store credentials.
type SnapshotReceipt struct {
	Format        string           `json:"format"`
	Path          string           `json:"path,omitempty"`
	SchemaVersion int              `json:"schema_version"`
	SHA256        string           `json:"sha256"`
	Records       map[string]int64 `json:"records"`
}

type snapshotChecksumBody struct {
	Format        string               `json:"format"`
	SchemaVersion int                  `json:"schema_version"`
	Collections   []SnapshotCollection `json:"collections"`
}

type snapshotEmbeddedJSON struct {
	field    string
	nullable bool
}

var snapshotEmbeddedJSONFields = map[string][]snapshotEmbeddedJSON{
	"assumption":               {{field: "value"}},
	"account":                  {{field: "assumptions"}},
	"budget":                   {{field: "payload"}},
	"history":                  {{field: "old_payload", nullable: true}, {field: "new_payload", nullable: true}},
	"statement":                {{field: "statement_json"}},
	"inventory":                {{field: "account_json"}},
	"valuation":                {{field: "account_json"}},
	"investflow":               {{field: "flow_json"}},
	"currency":                 {{field: "document"}},
	"equitygrant":              {{field: "grant_json"}},
	"realestate":               {{field: "property_json"}},
	"hsareceipt":               {{field: "receipt_json"}},
	"quote_obs":                {{field: "envelope_json"}},
	"scenario_rev":             {{field: "envelope_json"}},
	"equitygrant_rev":          {{field: "envelope_json"}},
	"realestate_rev":           {{field: "envelope_json"}},
	"hsareceipt_rev":           {{field: "envelope_json"}},
	"currency_rev":             {{field: "envelope_json"}},
	"householdentity":          {{field: "envelope_json"}},
	"householdentityrev":       {{field: "envelope_json"}},
	"estateinstrument":         {{field: "envelope_json"}},
	"estateinstrumentrev":      {{field: "envelope_json"}},
	"ownershipedge":            {{field: "envelope_json"}},
	"ownershipedgerev":         {{field: "envelope_json"}},
	"documentref":              {{field: "envelope_json"}},
	"documentrefrev":           {{field: "envelope_json"}},
	"advisorcontact":           {{field: "envelope_json"}},
	"advisorcontactrev":        {{field: "envelope_json"}},
	"otherasset":               {{field: "envelope_json"}},
	"otherassetrev":            {{field: "envelope_json"}},
	"insurancepolicy":          {{field: "envelope_json"}},
	"insurancepolicyrev":       {{field: "envelope_json"}},
	"householdmandate":         {{field: "envelope_json"}},
	"householdmandaterev":      {{field: "envelope_json"}},
	"changeproposal":           {{field: "envelope_json"}},
	"changeproposalrev":        {{field: "envelope_json"}},
	"decisionrecord":           {{field: "envelope_json"}},
	"decisionrecordrev":        {{field: "envelope_json"}},
	"exceptionstate":           {{field: "envelope_json"}},
	"exceptionstaterev":        {{field: "envelope_json"}},
	"monthlyclose":             {{field: "envelope_json"}},
	"monthlycloserev":          {{field: "envelope_json"}},
	"datasource":               {{field: "envelope_json"}},
	"datasourcerev":            {{field: "envelope_json"}},
	"synccoverage":             {{field: "envelope_json"}},
	"synccoveragerev":          {{field: "envelope_json"}},
	"sourcerecord":             {{field: "envelope_json"}},
	"sourcerecordrev":          {{field: "envelope_json"}},
	"householdgoal":            {{field: "envelope_json"}},
	"householdgoalrev":         {{field: "envelope_json"}},
	"householdlifeevent":       {{field: "envelope_json"}},
	"householdlifeeventrev":    {{field: "envelope_json"}},
	"baselineplan":             {{field: "envelope_json"}},
	"baselineplanrev":          {{field: "envelope_json"}},
	"taxyearposition":          {{field: "envelope_json"}},
	"taxyearpositionrev":       {{field: "envelope_json"}},
	"privatebusinessk1":        {{field: "envelope_json"}},
	"privatebusinessk1rev":     {{field: "envelope_json"}},
	"evidenceref":              {{field: "envelope_json"}},
	"evidencerefrev":           {{field: "envelope_json"}},
	"extractionintake":         {{field: "envelope_json"}},
	"extractionintakerev":      {{field: "envelope_json"}},
	"standingauthorization":    {{field: "envelope_json"}},
	"standingauthorizationrev": {{field: "envelope_json"}},
	"standingauthusage":        {{field: "envelope_json"}},
	"standingauthusagerev":     {{field: "envelope_json"}},
	"closepolicy":              {{field: "envelope_json"}},
	"closepolicyrev":           {{field: "envelope_json"}},
}

func snapshotChecksum(format string, schemaVersion int, cols []SnapshotCollection) (string, error) {
	raw, err := json.Marshal(snapshotChecksumBody{
		Format:        format,
		SchemaVersion: schemaVersion,
		Collections:   cols,
	})
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:]), nil
}

var snapshotNow = time.Now

// ExportSnapshotFromReader writes one consistent, SHA-256-verified
// HouseholdSnapshot/v1 JSON document from an active household.Reader at
// schemaVersion to w without opening a new transaction.
func ExportSnapshotFromReader(ctx context.Context, reader Reader, schemaVersion int, w io.Writer) (SnapshotReceipt, error) {
	if err := ctx.Err(); err != nil {
		return SnapshotReceipt{}, err
	}
	if reader == nil {
		return SnapshotReceipt{}, errors.New("household reader is required")
	}
	if w == nil {
		return SnapshotReceipt{}, errors.New("snapshot output writer is required")
	}
	if schemaVersion < 0 || schemaVersion > Version {
		return SnapshotReceipt{}, fmt.Errorf("unsupported snapshot schema version %d", schemaVersion)
	}
	receipt := SnapshotReceipt{
		Format:        SnapshotFormat,
		SchemaVersion: schemaVersion,
		Records:       map[string]int64{},
	}
	cols := make([]SnapshotCollection, 0, len(collections))
	for _, c := range collections {
		if schemaVersion < c.since {
			continue
		}
		recs := []SnapshotRecord{}
		err := walk(reader, c.name, func(row Record) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, row.Value); err != nil {
				return fmt.Errorf("invalid %s record: %w", c.name, err)
			}
			parts := slices.Clone(row.Parts)
			if parts == nil {
				parts = []string{}
			}
			recs = append(recs, SnapshotRecord{
				Parts: parts,
				Value: json.RawMessage(compact.Bytes()),
			})
			return nil
		})
		if err != nil {
			return SnapshotReceipt{}, err
		}
		cols = append(cols, SnapshotCollection{
			Name:    c.name,
			Records: recs,
		})
		receipt.Records[c.receipt] = int64(len(recs))
	}
	digest, err := snapshotChecksum(SnapshotFormat, schemaVersion, cols)
	if err != nil {
		return SnapshotReceipt{}, err
	}
	snap := Snapshot{
		Format:        SnapshotFormat,
		SchemaVersion: schemaVersion,
		ExportedAt:    snapshotNow().UTC().Format(time.RFC3339),
		SHA256:        digest,
		Collections:   cols,
	}
	receipt.SHA256 = digest
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(snap); err != nil {
		return SnapshotReceipt{}, fmt.Errorf("write snapshot: %w", err)
	}
	return receipt, nil
}

// ExportSnapshot writes one consistent, SHA-256-verified HouseholdSnapshot/v1 JSON
// document from source (SQLite, PostgreSQL, or any registered household.Store) to w.
func ExportSnapshot(ctx context.Context, source string, w io.Writer) (SnapshotReceipt, error) {
	if w == nil {
		return SnapshotReceipt{}, errors.New("snapshot output writer is required")
	}
	var receipt SnapshotReceipt
	err := InspectRecords(ctx, source, func(r Reader, version int) error {
		var err error
		receipt, err = ExportSnapshotFromReader(ctx, r, version, w)
		return err
	})
	if err != nil {
		return SnapshotReceipt{}, err
	}
	return receipt, nil
}

// ExportSnapshotFile writes a private (0600 on Unix, protected ACL on Windows),
// SHA-256-verified HouseholdSnapshot/v1 JSON snapshot to a previously unused file.
func ExportSnapshotFile(ctx context.Context, source, destination string) (SnapshotReceipt, error) {
	if destination == "" {
		return SnapshotReceipt{}, errors.New("supply a destination snapshot file")
	}
	if Scheme(destination) != "" {
		return SnapshotReceipt{}, errors.New("snapshot export requires a new local file; use data copy to move between stores")
	}
	dest, err := filepath.Abs(destination)
	if err != nil {
		return SnapshotReceipt{}, err
	}
	if _, err = os.Lstat(dest); err == nil {
		return SnapshotReceipt{}, fmt.Errorf("snapshot destination exists: %s", dest)
	} else if !errors.Is(err, os.ErrNotExist) {
		return SnapshotReceipt{}, err
	}

	var buf bytes.Buffer
	receipt, err := ExportSnapshot(ctx, source, &buf)
	if err != nil {
		return SnapshotReceipt{}, err
	}

	stage, err := os.MkdirTemp(filepath.Dir(dest), ".planfi-snapshot-*")
	if err != nil {
		return SnapshotReceipt{}, err
	}
	defer os.RemoveAll(stage)

	tmp := filepath.Join(stage, "snapshot.json")
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return SnapshotReceipt{}, err
	}
	closed := false
	defer func() {
		if !closed {
			file.Close()
		}
	}()
	if err = protectBackup(file); err != nil {
		return SnapshotReceipt{}, fmt.Errorf("protect snapshot: %w", err)
	}
	if _, err = file.Write(buf.Bytes()); err != nil {
		return SnapshotReceipt{}, fmt.Errorf("write snapshot: %w", err)
	}
	if err = file.Sync(); err != nil {
		return SnapshotReceipt{}, err
	}
	if err = file.Close(); err != nil {
		return SnapshotReceipt{}, err
	}
	closed = true
	if err = os.Link(tmp, dest); err != nil {
		return SnapshotReceipt{}, fmt.Errorf("publish snapshot: %w", err)
	}
	receipt.Path = dest
	return receipt, nil
}

// ImportSnapshot validates a HouseholdSnapshot/v1 stream (size cap, strict JSON,
// SHA-256 checksum, record structure, and cross-collection references) and loads
// all collections atomically in foreign-key order into an empty destination store.
func ImportSnapshot(ctx context.Context, dest string, r io.Reader) (SnapshotReceipt, error) {
	return importSnapshot(ctx, dest, r, MaxSnapshotBytes)
}

// ImportSnapshotFile reads a local HouseholdSnapshot/v1 JSON file and imports it
// atomically into an empty destination store.
func ImportSnapshotFile(ctx context.Context, dest, sourcePath string) (SnapshotReceipt, error) {
	if sourcePath == "" {
		return SnapshotReceipt{}, errors.New("supply a snapshot file")
	}
	f, err := os.Open(sourcePath)
	if err != nil {
		return SnapshotReceipt{}, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return SnapshotReceipt{}, err
	}
	if info.IsDir() {
		return SnapshotReceipt{}, fmt.Errorf("snapshot path %s is a directory", sourcePath)
	}
	if info.Size() > MaxSnapshotBytes {
		return SnapshotReceipt{}, fmt.Errorf("snapshot exceeds maximum size of %d bytes", MaxSnapshotBytes)
	}
	return importSnapshot(ctx, dest, f, MaxSnapshotBytes)
}

func importSnapshot(ctx context.Context, dest string, r io.Reader, maxBytes int64) (SnapshotReceipt, error) {
	if err := ctx.Err(); err != nil {
		return SnapshotReceipt{}, err
	}
	if r == nil {
		return SnapshotReceipt{}, errors.New("snapshot input is required")
	}
	if maxBytes <= 0 {
		maxBytes = MaxSnapshotBytes
	}

	raw, err := io.ReadAll(io.LimitReader(r, maxBytes+1))
	if err != nil {
		return SnapshotReceipt{}, fmt.Errorf("read snapshot: %w", err)
	}
	if int64(len(raw)) > maxBytes {
		return SnapshotReceipt{}, fmt.Errorf("snapshot exceeds maximum size of %d bytes", maxBytes)
	}
	if len(bytes.TrimSpace(raw)) == 0 {
		return SnapshotReceipt{}, errors.New("snapshot input is empty")
	}

	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	var snap Snapshot
	if err := dec.Decode(&snap); err != nil {
		return SnapshotReceipt{}, fmt.Errorf("decode snapshot: %w", err)
	}
	var trailing any
	if err := dec.Decode(&trailing); !errors.Is(err, io.EOF) {
		return SnapshotReceipt{}, errors.New("snapshot contains trailing data")
	}

	if snap.Format != SnapshotFormat {
		return SnapshotReceipt{}, fmt.Errorf("unsupported snapshot format %q; expected %q", snap.Format, SnapshotFormat)
	}
	if snap.SchemaVersion < 0 || snap.SchemaVersion > Version {
		return SnapshotReceipt{}, fmt.Errorf("unsupported snapshot schema version %d", snap.SchemaVersion)
	}
	if snap.Collections == nil {
		return SnapshotReceipt{}, errors.New("snapshot missing collections")
	}
	if len(snap.SHA256) != 64 || snap.SHA256 != strings.ToLower(snap.SHA256) {
		return SnapshotReceipt{}, errors.New("snapshot sha256 checksum is invalid")
	}
	if _, err := hex.DecodeString(snap.SHA256); err != nil {
		return SnapshotReceipt{}, errors.New("snapshot sha256 checksum is invalid")
	}

	// Normalize record JSON values with json.Compact so checksum covers exact
	// logical data independent of outer JSON indentation.
	normalized := make([]SnapshotCollection, len(snap.Collections))
	for i, sc := range snap.Collections {
		if sc.Records == nil {
			return SnapshotReceipt{}, fmt.Errorf("snapshot collection %q has null records", sc.Name)
		}
		recs := make([]SnapshotRecord, len(sc.Records))
		for j, rec := range sc.Records {
			if rec.Parts == nil {
				return SnapshotReceipt{}, fmt.Errorf("snapshot collection %q record %d has null key parts", sc.Name, j)
			}
			var compact bytes.Buffer
			if err := json.Compact(&compact, rec.Value); err != nil {
				return SnapshotReceipt{}, fmt.Errorf("snapshot collection %q record %d has invalid JSON value: %w", sc.Name, j, err)
			}
			recs[j] = SnapshotRecord{
				Parts: rec.Parts,
				Value: json.RawMessage(compact.Bytes()),
			}
		}
		normalized[i] = SnapshotCollection{
			Name:    sc.Name,
			Records: recs,
		}
	}

	wantDigest, err := snapshotChecksum(snap.Format, snap.SchemaVersion, normalized)
	if err != nil {
		return SnapshotReceipt{}, fmt.Errorf("compute snapshot checksum: %w", err)
	}
	if subtle.ConstantTimeCompare([]byte(wantDigest), []byte(snap.SHA256)) != 1 {
		return SnapshotReceipt{}, errors.New("snapshot sha256 checksum mismatch")
	}

	byName, err := validateSnapshotCollections(normalized)
	if err != nil {
		return SnapshotReceipt{}, err
	}

	var sqliteDestPath string
	sqliteExisted := true
	if Scheme(dest) == "" {
		if p, err := Path(dest); err == nil {
			sqliteDestPath = p
			if _, statErr := os.Stat(p); errors.Is(statErr, os.ErrNotExist) {
				sqliteExisted = false
			}
		}
	}

	dst, err := OpenStore(ctx, dest)
	if err != nil {
		return SnapshotReceipt{}, err
	}
	closed := false
	closeDst := func() {
		if !closed {
			closed = true
			dst.Close()
		}
	}
	defer closeDst()

	records := make(map[string]int64, len(collections))
	err = dst.Update(ctx, func(w Writer) error {
		for _, c := range collections {
			if c.name == "start" {
				continue
			}
			rows, err := w.Scan("v1/"+c.name, ScanOptions{Limit: 1})
			if err != nil {
				return err
			}
			if len(rows) > 0 {
				return errors.New("destination already contains household records")
			}
		}
		for _, c := range collections {
			recs, present := byName[c.name]
			if !present {
				if c.name == "start" {
					// Keep missing history_start canonically absent across SQLite and
					// non-SQLite stores rather than retaining SQLite 001.sql's
					// import-time auto-seeded row.
					if err := w.Delete(K("start", "1")); err != nil {
						return fmt.Errorf("clear auto-seeded start: %w", err)
					}
				}
				continue
			}
			if c.name == "start" && len(recs) == 0 {
				if err := w.Delete(K("start", "1")); err != nil {
					return fmt.Errorf("clear auto-seeded start: %w", err)
				}
			}
			for _, rec := range recs {
				if err := ctx.Err(); err != nil {
					return err
				}
				if err := w.Put(K(c.name, rec.Parts...), rec.Value); err != nil {
					return fmt.Errorf("import %s: %w", c.name, err)
				}
			}
			records[c.receipt] = int64(len(recs))
		}
		// Apply legacy SQLite schema migration backfills atomically so portable
		// snapshot recovery matches migrating a legacy SQLite database to Version.
		if snap.SchemaVersion < 8 {
			if err := backfillValuationsTx(w); err != nil {
				return fmt.Errorf("backfill legacy valuations: %w", err)
			}
		}
		if snap.SchemaVersion < 13 {
			if err := BackfillRevisionsTx(w); err != nil {
				return fmt.Errorf("backfill legacy revisions: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		closeDst()
		if !sqliteExisted && sqliteDestPath != "" {
			os.Remove(sqliteDestPath)
			os.Remove(sqliteDestPath + "-wal")
			os.Remove(sqliteDestPath + "-shm")
		}
		return SnapshotReceipt{}, err
	}

	return SnapshotReceipt{
		Format:        SnapshotFormat,
		Path:          Display(dest),
		SchemaVersion: snap.SchemaVersion,
		SHA256:        snap.SHA256,
		Records:       records,
	}, nil
}

func validateSnapshotCollections(cols []SnapshotCollection) (map[string][]SnapshotRecord, error) {
	known := make(map[string]collection, len(collections))
	for _, c := range collections {
		known[c.name] = c
	}
	byName := make(map[string][]SnapshotRecord, len(cols))
	for _, sc := range cols {
		if _, ok := known[sc.Name]; !ok {
			return nil, fmt.Errorf("unknown snapshot collection %q", sc.Name)
		}
		if _, dup := byName[sc.Name]; dup {
			return nil, fmt.Errorf("duplicate snapshot collection %q", sc.Name)
		}
		byName[sc.Name] = sc.Records
	}

	scenarios := map[string]struct{}{}
	datasets := map[string]struct{}{}
	inventories := map[string]struct{}{}
	currentEntities := map[string]map[string]struct{}{
		"quote":                 {},
		"scenario":              {},
		"equitygrant":           {},
		"realestate":            {},
		"hsareceipt":            {},
		"currency":              {},
		"householdentity":       {},
		"estateinstrument":      {},
		"ownershipedge":         {},
		"documentref":           {},
		"advisorcontact":        {},
		"otherasset":            {},
		"insurancepolicy":       {},
		"householdmandate":      {},
		"changeproposal":        {},
		"decisionrecord":        {},
		"exceptionstate":        {},
		"monthlyclose":          {},
		"datasource":            {},
		"synccoverage":          {},
		"sourcerecord":          {},
		"householdgoal":         {},
		"householdlifeevent":    {},
		"baselineplan":          {},
		"taxyearposition":       {},
		"privatebusinessk1":     {},
		"evidenceref":           {},
		"extractionintake":      {},
		"standingauthorization": {},
		"standingauthusage":     {},
		"closepolicy":           {},
	}
	c1Current := map[string]map[string]c1CurrentState{
		"householdentity":       {},
		"estateinstrument":      {},
		"ownershipedge":         {},
		"documentref":           {},
		"advisorcontact":        {},
		"otherasset":            {},
		"insurancepolicy":       {},
		"householdmandate":      {},
		"changeproposal":        {},
		"decisionrecord":        {},
		"exceptionstate":        {},
		"monthlyclose":          {},
		"datasource":            {},
		"synccoverage":          {},
		"sourcerecord":          {},
		"householdgoal":         {},
		"householdlifeevent":    {},
		"baselineplan":          {},
		"taxyearposition":       {},
		"privatebusinessk1":     {},
		"evidenceref":           {},
		"extractionintake":      {},
		"standingauthorization": {},
		"standingauthusage":     {},
		"closepolicy":           {},
	}
	activeHouseholdEntities := map[string]struct{}{}
	grantPeriods := make(standingAuthGrantPeriods)

	// Validate collections in canonical FK order so parent key sets are populated
	// before every referencing child collection.
	for _, c := range collections {
		revSpec, isRevCollection := revisionCollections[c.name]
		recs, present := byName[c.name]
		if !present {
			// If a snapshot populated a C1 current collection without its companion
			// revision collection, checkStrictCurrentHistory still detects missing history.
			if isRevCollection && revSpec.strictCurrentHistory {
				if len(c1Current[revSpec.parentName]) > 0 {
					if revIssues := checkStrictCurrentHistory(c.receipt, revSpec, c1Current[revSpec.parentName], nil, nil); len(revIssues) > 0 {
						return nil, fmt.Errorf("malformed %s: %s", c.name, revIssues[0].Message)
					}
				} else if _, parentPresent := byName[revSpec.parentName]; parentPresent &&
					(c.name == "changeproposalrev" || c.name == "decisionrecordrev" || c.name == "exceptionstaterev" || c.name == "monthlycloserev" || c.name == "datasourcerev" || c.name == "synccoveragerev" || c.name == "sourcerecordrev" || c.name == "householdgoalrev" || c.name == "householdlifeeventrev" || c.name == "baselineplanrev" || c.name == "taxyearpositionrev" || c.name == "privatebusinessk1rev" || c.name == "evidencerefrev" || c.name == "extractionintakerev" || c.name == "standingauthorizationrev" || c.name == "standingauthusagerev" || c.name == "closepolicyrev") {
					return nil, fmt.Errorf("malformed %s: snapshot contains %s without companion %s", c.name, revSpec.parentName, c.name)
				}
			}
			continue
		}
		rel := relations["v1/"+c.name]
		var latestByEntity map[string]latestRevisionState
		var revisionsByEntity map[string]map[int64]c1RevisionEntry
		if isRevCollection {
			latestByEntity = map[string]latestRevisionState{}
			if revSpec.strictCurrentHistory {
				revisionsByEntity = map[string]map[int64]c1RevisionEntry{}
			}
		}
		seenKeys := make(map[string]struct{}, len(recs))
		for idx, rec := range recs {
			if !validStandingAuthKey(c.name, rec.Parts, len(rel.keys)) {
				return nil, fmt.Errorf("malformed %s record %d: invalid standing authorization record key", c.name, idx)
			}
			if !validClosePolicyKey(c.name, rec.Parts, len(rel.keys)) {
				return nil, fmt.Errorf("malformed %s record %d: invalid close policy record key", c.name, idx)
			}
			if len(rec.Parts) != len(rel.keys) {
				return nil, fmt.Errorf("malformed %s record %d: got %d key parts, want %d", c.name, idx, len(rec.Parts), len(rel.keys))
			}
			for _, p := range rec.Parts {
				if !utf8.ValidString(p) || strings.ContainsRune(p, 0) {
					return nil, fmt.Errorf("malformed %s record %d: invalid key component", c.name, idx)
				}
			}
			if c.name == "scenario" && rec.Parts[0] == "" {
				return nil, fmt.Errorf("malformed scenario record %d: empty scenario id", idx)
			}
			if c.name == "history" {
				if _, err := ParseRevisionKey(rec.Parts[0]); err != nil {
					return nil, fmt.Errorf("malformed history record %d: non-canonical sequence key %q", idx, rec.Parts[0])
				}
			}
			if c.name == "start" && rec.Parts[0] != "1" {
				return nil, fmt.Errorf("malformed start record %d: non-canonical singleton key %q", idx, rec.Parts[0])
			}
			keyID := strings.Join(rec.Parts, "\x00")
			if _, dup := seenKeys[keyID]; dup {
				return nil, fmt.Errorf("malformed %s record %d: duplicate key %v", c.name, idx, rec.Parts)
			}
			seenKeys[keyID] = struct{}{}

			var fields map[string]json.RawMessage
			if err := json.Unmarshal(rec.Value, &fields); err != nil || fields == nil {
				return nil, fmt.Errorf("malformed %s record %d: value must be a JSON object", c.name, idx)
			}

			if rel.blobs != "" {
				rawBlob, ok := fields[rel.blobs]
				if !ok || len(rawBlob) == 0 || bytes.Equal(rawBlob, []byte("null")) {
					return nil, fmt.Errorf("malformed %s record %d: missing blob field %q", c.name, idx, rel.blobs)
				}
				var decoded []byte
				if err := json.Unmarshal(rawBlob, &decoded); err != nil || decoded == nil {
					return nil, fmt.Errorf("malformed %s record %d: invalid base64 blob field %q", c.name, idx, rel.blobs)
				}
			}

			for _, spec := range snapshotEmbeddedJSONFields[c.name] {
				rawField, ok := fields[spec.field]
				if !ok || len(rawField) == 0 || bytes.Equal(rawField, []byte("null")) {
					if !spec.nullable {
						return nil, fmt.Errorf("malformed %s record %d: missing JSON field %q", c.name, idx, spec.field)
					}
					continue
				}
				var s string
				if err := json.Unmarshal(rawField, &s); err != nil || !json.Valid([]byte(s)) {
					return nil, fmt.Errorf("malformed %s record %d: invalid embedded JSON field %q", c.name, idx, spec.field)
				}
			}

			if isRevCollection {
				if revSpec.strictCurrentHistory {
					if keyIssues := validateC1RevisionKey(c.name, c.receipt, rec.Parts, len(rel.keys)); len(keyIssues) > 0 {
						return nil, fmt.Errorf("malformed %s record %d: %s", c.name, idx, keyIssues[0].Message)
					}
				}
				revInfo, revIssues := validateRevisionRow(c.receipt, rec.Parts, fields, len(rel.keys), false)
				if len(revIssues) > 0 {
					return nil, fmt.Errorf("malformed %s record %d: %s", c.name, idx, revIssues[0].Message)
				}
				if revInfo.valid {
					eParts := rec.Parts[:revSpec.entityPartCount]
					eKey := entityKeyID(eParts)
					prev, seen := latestByEntity[eKey]
					if !seen || revInfo.rev > prev.rev {
						latestByEntity[eKey] = latestRevisionState{
							rev:         revInfo.rev,
							parts:       rec.Parts,
							entityParts: eParts,
							status:      revInfo.status,
						}
					}
					if revSpec.strictCurrentHistory {
						if revisionsByEntity[eKey] == nil {
							revisionsByEntity[eKey] = map[int64]c1RevisionEntry{}
						}
						revisionsByEntity[eKey][revInfo.rev] = c1RevisionEntry{
							status:    revInfo.status,
							envDigest: revInfo.envDigest,
							parts:     rec.Parts,
						}
						if (c.name == "insurancepolicyrev" || c.name == "householdmandaterev" ||
							c.name == "changeproposalrev" || c.name == "decisionrecordrev" || c.name == "exceptionstaterev" || c.name == "monthlycloserev" ||
							c.name == "datasourcerev" || c.name == "synccoveragerev" || c.name == "sourcerecordrev" ||
							c.name == "householdgoalrev" || c.name == "householdlifeeventrev" || c.name == "baselineplanrev" || c.name == "taxyearpositionrev" || c.name == "privatebusinessk1rev" || c.name == "evidencerefrev" || c.name == "extractionintakerev" || c.name == "closepolicyrev") && revInfo.schemaVersion > 1 {
							return nil, fmt.Errorf("malformed %s record %d: %w: schemaVersion %d (max supported 1)", c.name, idx, ErrUnsupportedSchemaVersion, revInfo.schemaVersion)
						}
						if c.name == "standingauthorizationrev" || c.name == "standingauthusagerev" {
							if issues := grantPeriods.validateRevision(c.name, c.receipt, rec.Parts, revInfo); len(issues) > 0 {
								return nil, fmt.Errorf("malformed %s record %d: %w", c.name, idx, formatIntegrityError(issues))
							}
						} else if c.name == "closepolicyrev" {
							if issues := validateClosePolicyRevisionPayload(c.receipt, rec.Parts, revInfo); len(issues) > 0 {
								return nil, fmt.Errorf("malformed %s record %d: %s", c.name, idx, issues[0].Message)
							}
						} else if revInfo.status == EnvelopeStatusActive && revInfo.schemaVersion == 1 {
							var revPayloadIssues []IntegrityIssue
							switch c.name {
							case "ownershipedgerev":
								revPayloadIssues = validateOwnershipEdgePayload(c.receipt, rec.Parts, eParts[0], revInfo.rawPayload, nil)
							case "documentrefrev":
								revPayloadIssues = validateDocumentRefPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "advisorcontactrev":
								revPayloadIssues = validateAdvisorContactPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "otherassetrev":
								revPayloadIssues = validateOtherAssetPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "insurancepolicyrev":
								revPayloadIssues = validateInsurancePolicyPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "householdmandaterev":
								revPayloadIssues = validateHouseholdMandatePayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "changeproposalrev":
								revPayloadIssues = validateChangeProposalPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "decisionrecordrev":
								revPayloadIssues = validateDecisionRecordPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "exceptionstaterev":
								revPayloadIssues = validateExceptionStatePayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "monthlycloserev":
								revPayloadIssues = validateMonthlyClosePayload(c.receipt, rec.Parts, revInfo.rev, revInfo.rawPayload)
							case "datasourcerev":
								revPayloadIssues = validateDataSourcePayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "synccoveragerev":
								revPayloadIssues = validateSyncCoveragePayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "sourcerecordrev":
								revPayloadIssues = validateSourceRecordPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "householdgoalrev":
								revPayloadIssues = validateHouseholdGoalPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "householdlifeeventrev":
								revPayloadIssues = validateHouseholdLifeEventPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "baselineplanrev":
								revPayloadIssues = validateBaselinePlanPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "taxyearpositionrev":
								revPayloadIssues = validateTaxYearPositionPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "privatebusinessk1rev":
								revPayloadIssues = validatePrivateBusinessK1Payload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "evidencerefrev":
								revPayloadIssues = validateEvidenceRefPayload(c.receipt, rec.Parts, revInfo.rawPayload)
							case "extractionintakerev":
								revPayloadIssues = validateExtractionIntakePayload(c.receipt, rec.Parts, revInfo.rawPayload)
							}
							if len(revPayloadIssues) > 0 {
								return nil, fmt.Errorf("malformed %s record %d: %s", c.name, idx, revPayloadIssues[0].Message)
							}
						}
					}
				}
				continue
			}

			switch c.name {
			case "scenario":
				scenarios[rec.Parts[0]] = struct{}{}
				currentEntities["scenario"][entityKeyID(rec.Parts)] = struct{}{}
			case "dataset":
				datasets[rec.Parts[0]] = struct{}{}
			case "inventory":
				inventories[rec.Parts[0]] = struct{}{}
			case "quote", "equitygrant", "realestate", "hsareceipt", "currency":
				currentEntities[c.name][entityKeyID(rec.Parts)] = struct{}{}
			case "householdentity", "estateinstrument", "ownershipedge", "documentref", "advisorcontact", "otherasset", "insurancepolicy", "householdmandate", "changeproposal", "decisionrecord", "exceptionstate", "monthlyclose", "datasource", "synccoverage", "sourcerecord", "householdgoal", "householdlifeevent", "baselineplan", "taxyearposition", "privatebusinessk1", "evidenceref", "extractionintake", "standingauthorization", "standingauthusage", "closepolicy":
				currentEntities[c.name][entityKeyID(rec.Parts)] = struct{}{}
				curState, curIssues := validateC1CurrentRow(c.name, c.receipt, rec.Parts, fields, len(rel.keys), false, activeHouseholdEntities)
				if len(curIssues) > 0 {
					if (c.name == "insurancepolicy" || c.name == "householdmandate" ||
						c.name == "changeproposal" || c.name == "decisionrecord" || c.name == "exceptionstate" || c.name == "monthlyclose" ||
						c.name == "datasource" || c.name == "synccoverage" || c.name == "sourcerecord" ||
						c.name == "householdgoal" || c.name == "householdlifeevent" || c.name == "baselineplan" || c.name == "taxyearposition" || c.name == "privatebusinessk1" || c.name == "evidenceref" || c.name == "extractionintake" || c.name == "standingauthorization" || c.name == "standingauthusage" || c.name == "closepolicy") && curState.schemaVersion > 1 {
						return nil, fmt.Errorf("malformed %s record %d: %w: %s", c.name, idx, ErrUnsupportedSchemaVersion, curIssues[0].Message)
					}
					return nil, fmt.Errorf("malformed %s record %d: %s", c.name, idx, curIssues[0].Message)
				}
				c1Current[c.name][entityKeyID(rec.Parts)] = curState
				if c.name == "householdentity" && curState.isActive && rec.Parts[0] != "" {
					activeHouseholdEntities[rec.Parts[0]] = struct{}{}
				}
			case "assumption", "account", "statement":
				if _, ok := scenarios[rec.Parts[0]]; !ok {
					return nil, fmt.Errorf("malformed %s record %d: missing referenced scenario %q", c.name, idx, rec.Parts[0])
				}
			case "review":
				if _, ok := scenarios[rec.Parts[0]]; !ok {
					return nil, fmt.Errorf("malformed review record %d: missing referenced scenario %q", idx, rec.Parts[0])
				}
				var digest string
				if rawDigest, ok := fields["history_digest"]; !ok || json.Unmarshal(rawDigest, &digest) != nil || digest == "" {
					return nil, fmt.Errorf("malformed review record %d: missing history_digest", idx)
				}
				if _, ok := datasets[digest]; !ok {
					return nil, fmt.Errorf("malformed review record %d: missing referenced dataset %q", idx, digest)
				}
			case "transfer":
				var scenarioID string
				if rawID, ok := fields["scenario_id"]; !ok || json.Unmarshal(rawID, &scenarioID) != nil || scenarioID == "" {
					return nil, fmt.Errorf("malformed transfer record %d: missing scenario_id", idx)
				}
				if _, ok := scenarios[scenarioID]; !ok {
					return nil, fmt.Errorf("malformed transfer record %d: missing referenced scenario %q", idx, scenarioID)
				}
			case "valuation":
				if _, ok := inventories[rec.Parts[0]]; !ok {
					return nil, fmt.Errorf("malformed valuation record %d: missing referenced investment account %q", idx, rec.Parts[0])
				}
			}
		}
		if isRevCollection {
			if revSpec.strictCurrentHistory {
				if revIssues := checkStrictCurrentHistory(c.receipt, revSpec, c1Current[revSpec.parentName], latestByEntity, revisionsByEntity); len(revIssues) > 0 {
					return nil, fmt.Errorf("malformed %s: %s", c.name, revIssues[0].Message)
				}
			} else {
				parents := currentEntities[revSpec.parentName]
				for eKey, state := range latestByEntity {
					_, existsInCurrent := parents[eKey]
					targetKey := formatTargetKey(state.entityParts)
					switch state.status {
					case EnvelopeStatusActive:
						if !existsInCurrent {
							return nil, fmt.Errorf("malformed %s record %s: missing referenced %s %q", c.name, formatRecordKey(state.parts), revSpec.parentReceipt, targetKey)
						}
					case EnvelopeStatusTombstoned:
						if existsInCurrent {
							return nil, fmt.Errorf("malformed %s record %s: highest revision is tombstoned but %s %q still exists", c.name, formatRecordKey(state.parts), revSpec.parentReceipt, targetKey)
						}
					}
				}
			}
		}
	}
	return byName, nil
}
