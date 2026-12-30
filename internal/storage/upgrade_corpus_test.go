//go:build !planfi_nosqlite

package storage

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

type storageCorpusManifest struct {
	SnapshotID                    string `json:"snapshotId"`
	CapturedAtVersion             string `json:"capturedAtVersion"`
	InitialSchemaVersion          int    `json:"initialSchemaVersion"`
	ExpectedUpgradedSchemaVersion int    `json:"expectedUpgradedSchemaVersion"`
	ExpectedVerify                struct {
		Valid         bool             `json:"valid"`
		SchemaVersion int              `json:"schemaVersion"`
		Records       map[string]int64 `json:"records"`
		IssueCount    int              `json:"issueCount"`
	} `json:"expectedVerify"`
	ExpectedTotals struct {
		CashBalance         string `json:"cashBalance"`
		CashRevision        string `json:"cashRevision"`
		MinPlanHistorySeq   int64  `json:"minPlanHistorySeq"`
		HistoryStartSinceMs int64  `json:"historyStartSinceMs"`
		PlanHistoryActor    string `json:"planHistoryActor"`
		FXPair              string `json:"fxPair"`
		FXRate              string `json:"fxRate"`
	} `json:"expectedTotals"`
}

func storageFileSHA256(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func storageSnapshotHashes(t *testing.T, root string) map[string]string {
	t.Helper()
	hashes := map[string]string{}
	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if strings.HasSuffix(rel, "-wal") || strings.HasSuffix(rel, "-shm") {
			t.Fatalf("unexpected SQLite sidecar inside golden corpus: %s", rel)
		}
		hashes[rel] = storageFileSHA256(t, path)
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", root, err)
	}
	return hashes
}

func storageCopyFile(t *testing.T, src, dst string) {
	t.Helper()
	in, err := os.Open(src)
	if err != nil {
		t.Fatalf("open %s: %v", src, err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatalf("create %s: %v", dst, err)
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		t.Fatalf("copy %s -> %s: %v", src, dst, err)
	}
	if err := out.Close(); err != nil {
		t.Fatalf("close %s: %v", dst, err)
	}
}

func TestUpgradeCorpusStorage(t *testing.T) {
	ctx := t.Context()
	root := filepath.Join("..", "..", "testdata", "upgrade-corpus")
	beforeHashes := storageSnapshotHashes(t, root)
	t.Cleanup(func() {
		afterHashes := storageSnapshotHashes(t, root)
		if len(beforeHashes) != len(afterHashes) {
			t.Fatalf("corpus files mutated: before=%d after=%d", len(beforeHashes), len(afterHashes))
		}
		for k, before := range beforeHashes {
			if after := afterHashes[k]; after != before {
				t.Fatalf("checked-in fixture %s mutated: before=%s after=%s", k, before, after)
			}
		}
	})

	cases := []struct {
		dir    string
		dbFile string
	}{
		{"legacy-pre-v1", "budget.sqlite"},
		{"v6-pre-inventory", "household.sqlite"},
		{"v0.1.0-schema12", "household.sqlite"},
		{"v0.1.0-schema13", "household.sqlite"},
	}

	for _, tc := range cases {
		t.Run(tc.dir, func(t *testing.T) {
			manifestPath := filepath.Join(root, tc.dir, "manifest.json")
			manifestBytes, err := os.ReadFile(manifestPath)
			if err != nil {
				t.Fatalf("read manifest %s: %v", manifestPath, err)
			}
			if bytes.HasPrefix(manifestBytes, []byte{0xEF, 0xBB, 0xBF}) || bytes.Contains(manifestBytes, []byte("\r\n")) {
				t.Fatalf("manifest %s must be UTF-8 without BOM and LF line endings", manifestPath)
			}
			var manifest storageCorpusManifest
			if err := json.Unmarshal(manifestBytes, &manifest); err != nil {
				t.Fatalf("decode manifest %s: %v", manifestPath, err)
			}
			if manifest.ExpectedUpgradedSchemaVersion != Version {
				t.Fatalf("manifest expectedUpgradedSchemaVersion = %d, want %d", manifest.ExpectedUpgradedSchemaVersion, Version)
			}

			workPath := filepath.Join(t.TempDir(), tc.dbFile)
			storageCopyFile(t, filepath.Join(root, tc.dir, tc.dbFile), workPath)

			// 1. Read-only pre-upgrade Inspect & Verify must report initialSchemaVersion without mutating bytes.
			preSHA := storageFileSHA256(t, workPath)
			var inspectedVersion int
			var journalMode string
			if err := Inspect(ctx, workPath, func(tx *sql.Tx, version int) error {
				inspectedVersion = version
				return tx.QueryRowContext(ctx, "PRAGMA journal_mode").Scan(&journalMode)
			}); err != nil {
				t.Fatalf("pre-upgrade Inspect: %v", err)
			}
			if inspectedVersion != manifest.InitialSchemaVersion {
				t.Fatalf("Inspect version = %d, want %d", inspectedVersion, manifest.InitialSchemaVersion)
			}
			if !strings.EqualFold(journalMode, "delete") {
				t.Fatalf("golden fixture journal_mode = %q, want delete", journalMode)
			}

			preVerify, err := Verify(ctx, workPath)
			if err != nil {
				t.Fatalf("pre-upgrade Verify: %v", err)
			}
			if preVerify.SchemaVersion != manifest.InitialSchemaVersion {
				t.Fatalf("pre-upgrade Verify SchemaVersion = %d, want %d", preVerify.SchemaVersion, manifest.InitialSchemaVersion)
			}
			if afterReadOnlySHA := storageFileSHA256(t, workPath); afterReadOnlySHA != preSHA {
				t.Fatalf("read-only Inspect/Verify mutated temp copy: before=%s after=%s", preSHA, afterReadOnlySHA)
			}

			// 2. Open transparently upgrades to storage.Version while preserving revisions and audit cursors.
			db, err := Open(ctx, workPath)
			if err != nil {
				t.Fatalf("Open(%s): %v", tc.dir, err)
			}
			var appID, userVer int
			if err := db.QueryRowContext(ctx, "PRAGMA application_id").Scan(&appID); err != nil {
				db.Close()
				t.Fatalf("PRAGMA application_id: %v", err)
			}
			if err := db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&userVer); err != nil {
				db.Close()
				t.Fatalf("PRAGMA user_version: %v", err)
			}
			if appID != applicationID || userVer != Version {
				db.Close()
				t.Fatalf("post-upgrade identity=(%#x, v%d), want (%#x, v%d)", appID, userVer, applicationID, Version)
			}

			var cashRev string
			if err := db.QueryRowContext(ctx, "SELECT revision FROM plan WHERE id='@cash'").Scan(&cashRev); err != nil {
				db.Close()
				t.Fatalf("read @cash revision: %v", err)
			}
			if cashRev != manifest.ExpectedTotals.CashRevision {
				db.Close()
				t.Fatalf("@cash revision = %q, want %q", cashRev, manifest.ExpectedTotals.CashRevision)
			}

			var sinceMs, minSeq int64
			if err := db.QueryRowContext(ctx, "SELECT since_ms FROM history_start WHERE singleton=1").Scan(&sinceMs); err != nil {
				db.Close()
				t.Fatalf("read history_start: %v", err)
			}
			if sinceMs != manifest.ExpectedTotals.HistoryStartSinceMs {
				db.Close()
				t.Fatalf("history_start.since_ms = %d, want %d", sinceMs, manifest.ExpectedTotals.HistoryStartSinceMs)
			}
			if err := db.QueryRowContext(ctx, "SELECT min(seq) FROM plan_history").Scan(&minSeq); err != nil {
				db.Close()
				t.Fatalf("read min(seq) from plan_history: %v", err)
			}
			if minSeq != manifest.ExpectedTotals.MinPlanHistorySeq {
				db.Close()
				t.Fatalf("min(plan_history.seq) = %d, want %d", minSeq, manifest.ExpectedTotals.MinPlanHistorySeq)
			}
			if manifest.ExpectedTotals.PlanHistoryActor != "" {
				var actor string
				if err := db.QueryRowContext(ctx, "SELECT actor FROM plan_history WHERE seq=?", minSeq).Scan(&actor); err != nil {
					db.Close()
					t.Fatalf("read plan_history actor at seq %d: %v", minSeq, err)
				}
				if actor != manifest.ExpectedTotals.PlanHistoryActor {
					db.Close()
					t.Fatalf("plan_history actor = %q, want %q", actor, manifest.ExpectedTotals.PlanHistoryActor)
				}
			}

			if manifest.ExpectedTotals.FXPair != "" {
				var doc string
				if err := db.QueryRowContext(ctx, "SELECT document FROM household_currency_record WHERE kind='rate' LIMIT 1").Scan(&doc); err != nil {
					db.Close()
					t.Fatalf("read household_currency_record FX rate: %v", err)
				}
				if !strings.Contains(doc, manifest.ExpectedTotals.FXRate) {
					db.Close()
					t.Fatalf("FX rate document %s does not contain expected rate %s", doc, manifest.ExpectedTotals.FXRate)
				}
			}
			// Verify additive v18 household_mandate and v27 close_policy singleton CHECK (id = 'default') constraints on upgraded corpus DB.
			for _, tbl := range []string{"household_mandate", "close_policy"} {
				if _, err := db.ExecContext(ctx, "INSERT INTO "+tbl+"(id, revision, envelope_json) VALUES('non-default', 1, '{}')"); err == nil {
					db.Close()
					t.Fatalf("upgraded %s %s accepted non-default id", tc.dir, tbl)
				}
				if _, err := db.ExecContext(ctx, "INSERT INTO "+tbl+"_revision(id, revision_key, revision, envelope_json) VALUES('non-default', '00000000000000000001', 1, '{}')"); err == nil {
					db.Close()
					t.Fatalf("upgraded %s %s_revision accepted non-default id", tc.dir, tbl)
				}
			}
			// Verify additive v27 close_policy revision > 0 and json_valid(envelope_json) CHECK constraints on upgraded corpus DB.
			if _, err := db.ExecContext(ctx, `INSERT INTO close_policy(id, revision, envelope_json) VALUES('default', 0, '{}')`); err == nil {
				db.Close()
				t.Fatalf("upgraded %s close_policy accepted revision=0", tc.dir)
			}
			if _, err := db.ExecContext(ctx, `INSERT INTO close_policy_revision(id, revision_key, revision, envelope_json) VALUES('default', '00000000000000000001', 1, 'not-json')`); err == nil {
				db.Close()
				t.Fatalf("upgraded %s close_policy_revision accepted invalid JSON", tc.dir)
			}
			// Verify additive v19 C6, v20 C7, v21 A1, v22 C10, v23 TaxYearPosition, v24 PrivateBusinessK1, v25 C11, and v26 A3 STRICT dual-table CHECK constraints on upgraded corpus DB.
			for _, tbl := range []string{"change_proposal", "decision_record", "exception_state", "monthly_close", "data_source", "sync_coverage", "source_record", "household_goal", "household_life_event", "baseline_plan", "tax_year_position", "private_business_k1", "evidence_ref", "extraction_intake", "standing_authorization", "standing_auth_usage"} {
				if _, err := db.ExecContext(ctx, "INSERT INTO "+tbl+"(id, revision, envelope_json) VALUES('bad', 0, '{}')"); err == nil {
					db.Close()
					t.Fatalf("upgraded %s %s accepted revision=0", tc.dir, tbl)
				}
				if _, err := db.ExecContext(ctx, "INSERT INTO "+tbl+"_revision(id, revision_key, revision, envelope_json) VALUES('bad', '00000000000000000001', 1, 'not-json')"); err == nil {
					db.Close()
					t.Fatalf("upgraded %s %s_revision accepted invalid JSON", tc.dir, tbl)
				}
			}
			if err := db.Close(); err != nil {
				t.Fatalf("close upgraded db: %v", err)
			}

			// 3. Post-upgrade storage.Verify must match manifest record counts across all 27 collections.
			postVerify, err := Verify(ctx, workPath)
			if err != nil {
				t.Fatalf("post-upgrade Verify: %v", err)
			}
			if postVerify.SchemaVersion != manifest.ExpectedVerify.SchemaVersion {
				t.Fatalf("post-upgrade Verify SchemaVersion = %d, want %d", postVerify.SchemaVersion, manifest.ExpectedVerify.SchemaVersion)
			}
			if len(postVerify.Records) != len(manifest.ExpectedVerify.Records) {
				t.Fatalf("post-upgrade Verify collections = %d, want %d", len(postVerify.Records), len(manifest.ExpectedVerify.Records))
			}
			for col, wantCount := range manifest.ExpectedVerify.Records {
				if gotCount, ok := postVerify.Records[col]; !ok || gotCount != wantCount {
					t.Fatalf("post-upgrade Verify records[%q] = %d (present=%v), want %d", col, gotCount, ok, wantCount)
				}
			}

			// 4. Verify v13 revision envelopes for upgraded v12 and native v13 snapshots.
			if tc.dir == "v0.1.0-schema12" || tc.dir == "v0.1.0-schema13" {
				verifyStorageCorpusRevisionTables(t, workPath, tc.dir == "v0.1.0-schema12")
			}
		})
	}

	t.Run("envelopes", func(t *testing.T) {
		verifyStorageCorpusEnvelopes(t, filepath.Join(root, "envelopes"))
	})
}

func verifyStorageCorpusRevisionTables(t *testing.T, dbPath string, expectBackfillSentinel bool) {
	t.Helper()
	ctx := t.Context()
	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("reopen %s: %v", dbPath, err)
	}
	defer db.Close()

	tables := []string{
		"quote_observation",
		"scenario_revision",
		"equity_grant_revision",
		"real_estate_property_revision",
		"hsa_receipt_revision",
		"household_currency_revision",
	}
	for _, table := range tables {
		rows, err := db.QueryContext(ctx, "SELECT revision, envelope_json FROM "+table)
		if err != nil {
			t.Fatalf("query %s: %v", table, err)
		}
		count := 0
		for rows.Next() {
			var rev int64
			var raw string
			if err := rows.Scan(&rev, &raw); err != nil {
				rows.Close()
				t.Fatalf("scan %s: %v", table, err)
			}
			env, err := DecodeVersioned[json.RawMessage]([]byte(raw), 1, nil)
			if err != nil {
				rows.Close()
				t.Fatalf("DecodeVersioned(%s rev=%d): %v", table, rev, err)
			}
			if env.Revision != strconv.FormatInt(rev, 10) {
				rows.Close()
				t.Fatalf("%s revision mismatch: column=%d envelope=%q", table, rev, env.Revision)
			}
			if expectBackfillSentinel && env.RecordedAt != BackfillRecordedAt {
				rows.Close()
				t.Fatalf("%s seeded recordedAt = %q, want %q", table, env.RecordedAt, BackfillRecordedAt)
			}
			count++
		}
		if err := rows.Close(); err != nil {
			t.Fatalf("close %s rows: %v", table, err)
		}
		if count == 0 {
			t.Fatalf("%s has 0 rows, want >= 1", table)
		}
		if !expectBackfillSentinel && count < 2 {
			t.Fatalf("native schema-13 %s has %d rows, want >= 2 multi-revision entries", table, count)
		}
	}
}

type corpusEnvelopeV1Payload struct {
	ID     string `json:"id"`
	Amount string `json:"amount"`
}

type corpusEnvelopeV2Payload struct {
	ID         string `json:"id"`
	Amount     string `json:"amount"`
	BasisCents int64  `json:"basisCents"`
}

func parseCorpusAmountCents(amount string) (int64, error) {
	dollarsStr, centsStr, ok := strings.Cut(amount, ".")
	if !ok || len(centsStr) != 2 {
		return 0, errors.New("amount must have two decimal places")
	}
	dollars, err := strconv.ParseInt(dollarsStr, 10, 64)
	if err != nil {
		return 0, err
	}
	cents, err := strconv.ParseInt(centsStr, 10, 64)
	if err != nil {
		return 0, err
	}
	return dollars*100 + cents, nil
}

func verifyStorageCorpusEnvelopes(t *testing.T, dir string) {
	t.Helper()
	ctx := t.Context()

	readStrict := func(name string) []byte {
		t.Helper()
		p := filepath.Join(dir, name)
		data, err := os.ReadFile(p)
		if err != nil {
			t.Fatalf("read %s: %v", p, err)
		}
		if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) || bytes.Contains(data, []byte("\r\n")) {
			t.Fatalf("envelope fixture %s must be UTF-8 without BOM and LF line endings", name)
		}
		return data
	}

	activeRaw := readStrict("v1-active.envelope.json")
	tombRaw := readStrict("v1-tombstoned.envelope.json")
	futureRaw := readStrict("v99-future.envelope.json")

	pureV1ToV2 := map[int]UpcasterFunc{
		1: func(raw json.RawMessage) (json.RawMessage, error) {
			var v1 corpusEnvelopeV1Payload
			if err := json.Unmarshal(raw, &v1); err != nil {
				return nil, err
			}
			cents, err := parseCorpusAmountCents(v1.Amount)
			if err != nil {
				return nil, err
			}
			return json.Marshal(corpusEnvelopeV2Payload{
				ID:         v1.ID,
				Amount:     v1.Amount,
				BasisCents: cents,
			})
		},
	}

	// 1. Active v1 envelope: direct v1 decode, pure v1->v2 upcaster determinism, missing upcaster fail-closed.
	v1Decoded, err := DecodeVersioned[corpusEnvelopeV1Payload](activeRaw, 1, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-active at v1: %v", err)
	}
	if v1Decoded.SchemaVersion != 1 || v1Decoded.Revision != "1" || v1Decoded.Status != EnvelopeStatusActive ||
		v1Decoded.EffectiveAt != "2026-01-15" || v1Decoded.RecordedAt != "2026-01-15T12:00:00Z" ||
		v1Decoded.ActorEntityID != "alder-household-owner" || v1Decoded.SourceDocID != "doc-alder-2026-001" ||
		v1Decoded.ProposalID != "prop-alder-2026-001" ||
		v1Decoded.Payload.ID != "alder-envelope-item-1" || v1Decoded.Payload.Amount != "123.45" {
		t.Fatalf("unexpected v1-active decoded envelope: %+v", v1Decoded)
	}

	up1, err := DecodeVersioned[corpusEnvelopeV2Payload](activeRaw, 2, pureV1ToV2)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-active v1->v2 (pass 1): %v", err)
	}
	up2, err := DecodeVersioned[corpusEnvelopeV2Payload](activeRaw, 2, pureV1ToV2)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-active v1->v2 (pass 2): %v", err)
	}
	if up1.SchemaVersion != 2 || up1.Payload.BasisCents != 12345 || up1.Payload.Amount != "123.45" ||
		up1.ActorEntityID != "alder-household-owner" || up1.SourceDocID != "doc-alder-2026-001" || up1.ProposalID != "prop-alder-2026-001" {
		t.Fatalf("unexpected upcasted v2 envelope: %+v", up1)
	}
	b1, err := EncodeEnvelope(up1)
	if err != nil {
		t.Fatalf("EncodeEnvelope(up1): %v", err)
	}
	b2, err := EncodeEnvelope(up2)
	if err != nil {
		t.Fatalf("EncodeEnvelope(up2): %v", err)
	}
	if !bytes.Equal(b1, b2) {
		t.Fatalf("pure v1->v2 upcaster was not deterministic:\npass1=%s\npass2=%s", b1, b2)
	}
	if _, err := DecodeVersioned[corpusEnvelopeV2Payload](activeRaw, 2, nil); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("missing v1->v2 upcaster err = %v, want ErrUnsupportedSchemaVersion", err)
	}

	// 2. Tombstoned v1 envelope: decodes cleanly at v1 and v2 (with upcaster); missing upcaster fails closed.
	tombV1, err := DecodeVersioned[corpusEnvelopeV1Payload](tombRaw, 1, nil)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-tombstoned at v1: %v", err)
	}
	if tombV1.SchemaVersion != 1 || tombV1.Revision != "2" || tombV1.Status != EnvelopeStatusTombstoned ||
		tombV1.EffectiveAt != "2026-02-01" || tombV1.Payload != (corpusEnvelopeV1Payload{}) {
		t.Fatalf("unexpected v1-tombstoned at v1: %+v", tombV1)
	}
	tombV2, err := DecodeVersioned[corpusEnvelopeV2Payload](tombRaw, 2, pureV1ToV2)
	if err != nil {
		t.Fatalf("DecodeVersioned v1-tombstoned at v2: %v", err)
	}
	if tombV2.SchemaVersion != 2 || tombV2.Revision != "2" || tombV2.Status != EnvelopeStatusTombstoned ||
		tombV2.Payload != (corpusEnvelopeV2Payload{}) {
		t.Fatalf("unexpected v1-tombstoned at v2: %+v", tombV2)
	}
	if _, err := DecodeVersioned[corpusEnvelopeV2Payload](tombRaw, 2, nil); !errors.Is(err, ErrUnsupportedSchemaVersion) {
		t.Fatalf("v1-tombstoned missing upcaster err = %v, want ErrUnsupportedSchemaVersion", err)
	}

	// 3. Future v99 envelope: fails closed in DecodeVersioned AND ReadAsOf/ScanAsOf.
	for _, targetVer := range []int{1, 2} {
		if _, err := DecodeVersioned[corpusEnvelopeV2Payload](futureRaw, targetVer, pureV1ToV2); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("v99-future DecodeVersioned(target=%d) err = %v, want ErrUnsupportedSchemaVersion", targetVer, err)
		}
	}

	st := memory.New()
	defer st.Close()
	if err := st.Update(ctx, func(tx household.Writer) error {
		putRev := func(entity string, rev int64, rawEnv []byte) error {
			recBytes, err := json.Marshal(RevisionRecord{Revision: rev, Envelope: string(rawEnv)})
			if err != nil {
				return err
			}
			return tx.Put(household.Key{
				Collection: "v1/corpus_rev",
				Parts:      []string{entity, FormatRevisionKey(rev)},
			}, recBytes)
		}
		if err := putRev("item-1", 1, activeRaw); err != nil {
			return err
		}
		if err := putRev("item-1", 2, tombRaw); err != nil {
			return err
		}
		return putRev("item-future", 1, futureRaw)
	}); err != nil {
		t.Fatalf("seed memory corpus_rev: %v", err)
	}

	if err := st.View(ctx, func(r household.Reader) error {
		// Before tombstone (2026-01-31): active rev 1 upcasted cleanly to v2.
		got, err := ReadAsOf[corpusEnvelopeV2Payload](r, "v1/corpus_rev", []string{"item-1"}, AsOfQuery{EffectiveDate: "2026-01-31"}, 2, pureV1ToV2)
		if err != nil {
			t.Fatalf("ReadAsOf item-1 @ 2026-01-31: %v", err)
		}
		if got.Revision != "1" || got.SchemaVersion != 2 || got.Payload.BasisCents != 12345 {
			t.Fatalf("ReadAsOf item-1 @ 2026-01-31 = %+v", got)
		}
		// On tombstone date (2026-02-01): excluded by default, visible with IncludeTombstoned.
		if _, err := ReadAsOf[corpusEnvelopeV2Payload](r, "v1/corpus_rev", []string{"item-1"}, AsOfQuery{EffectiveDate: "2026-02-01"}, 2, pureV1ToV2); !errors.Is(err, household.ErrNotFound) {
			t.Fatalf("ReadAsOf tombstoned item-1 err = %v, want ErrNotFound", err)
		}
		gotTomb, err := ReadAsOf[corpusEnvelopeV2Payload](r, "v1/corpus_rev", []string{"item-1"}, AsOfQuery{EffectiveDate: "2026-02-01", IncludeTombstoned: true}, 2, pureV1ToV2)
		if err != nil || gotTomb.Status != EnvelopeStatusTombstoned || gotTomb.Revision != "2" {
			t.Fatalf("ReadAsOf IncludeTombstoned = (%+v, %v)", gotTomb, err)
		}
		// Future v99 entity fails closed in both ReadAsOf and ScanAsOf.
		if _, err := ReadAsOf[corpusEnvelopeV2Payload](r, "v1/corpus_rev", []string{"item-future"}, AsOfQuery{EffectiveDate: "2026-03-15"}, 2, pureV1ToV2); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ReadAsOf v99-future err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		if _, err := ScanAsOf[corpusEnvelopeV2Payload](r, "v1/corpus_rev", nil, AsOfQuery{EffectiveDate: "2026-03-15"}, 2, pureV1ToV2); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ScanAsOf with v99-future err = %v, want ErrUnsupportedSchemaVersion", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}
