package storage

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/KameronKales/planfi-cli/household"
	"github.com/KameronKales/planfi-cli/household/memory"
)

func testValidClosePolicyPayload(tz string) string {
	return fmt.Sprintf(
		`{"reportingTimezone":%q,"earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"excludedCompletenessDomains":["loans","payroll"],"excludedCompletenessTargets":["bank:checking-archive","card:card-legacy"]}`,
		tz,
	)
}

func TestUpgradeToVersion27ClosePolicyFromPriorVersions(t *testing.T) {
	requireSQLite(t)
	ctx := t.Context()

	for _, startVersion := range []int{1, 5, 25, 26} {
		t.Run(fmt.Sprintf("from_v%d", startVersion), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), fmt.Sprintf("upgrade-v%d-to-v27.sqlite", startVersion))
			rawDB, err := sql.Open("sqlite", path)
			if err != nil {
				t.Fatal(err)
			}
			for i := 0; i < startVersion; i++ {
				if _, err := rawDB.ExecContext(ctx, migrations[i]); err != nil {
					rawDB.Close()
					t.Fatalf("apply migration %d: %v", i+1, err)
				}
			}
			if _, err := rawDB.ExecContext(ctx, fmt.Sprintf("PRAGMA application_id=%d; PRAGMA user_version=%d", applicationID, startVersion)); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			// Seed an existing row that must survive upgrade untouched.
			if _, err := rawDB.ExecContext(ctx, `INSERT INTO plan(id, revision, payload) VALUES('@cash', 'rev-pre-27', '{"cash_cents":12345,"as_of":"2026-01-01"}')`); err != nil {
				rawDB.Close()
				t.Fatal(err)
			}
			if err := rawDB.Close(); err != nil {
				t.Fatal(err)
			}

			// Reopen with Open to run migrations up to Version (27).
			upgraded, err := Open(ctx, path)
			if err != nil {
				t.Fatalf("Open(v%d -> v27): %v", startVersion, err)
			}
			defer upgraded.Close()

			var gotVersion int
			if err := upgraded.QueryRowContext(ctx, "PRAGMA user_version").Scan(&gotVersion); err != nil || gotVersion != Version {
				t.Fatalf("user_version = %d (err=%v), want %d", gotVersion, err, Version)
			}
			var cashRev string
			if err := upgraded.QueryRowContext(ctx, `SELECT revision FROM plan WHERE id='@cash'`).Scan(&cashRev); err != nil || cashRev != "rev-pre-27" {
				t.Fatalf("existing plan row lost/mutated after upgrade: rev=%q err=%v", cashRev, err)
			}

			// Verify strictly additive STRICT + CHECK constraints on close_policy & close_policy_revision.
			if _, err := upgraded.ExecContext(ctx, `INSERT INTO close_policy(id, revision, envelope_json) VALUES('not-default', 1, '{}')`); err == nil {
				t.Fatal("close_policy accepted non-default singleton id")
			}
			if _, err := upgraded.ExecContext(ctx, `INSERT INTO close_policy_revision(id, revision_key, revision, envelope_json) VALUES('not-default', '00000000000000000001', 1, '{}')`); err == nil {
				t.Fatal("close_policy_revision accepted non-default singleton id")
			}
			if _, err := upgraded.ExecContext(ctx, `INSERT INTO close_policy(id, revision, envelope_json) VALUES('default', 0, '{}')`); err == nil {
				t.Fatal("close_policy accepted revision=0")
			}
			if _, err := upgraded.ExecContext(ctx, `INSERT INTO close_policy_revision(id, revision_key, revision, envelope_json) VALUES('default', '00000000000000000001', 1, 'not-json')`); err == nil {
				t.Fatal("close_policy_revision accepted invalid JSON")
			}
			if _, err := upgraded.ExecContext(ctx, `INSERT INTO close_policy(id, revision, envelope_json) VALUES('default', 'not-int', '{}')`); err == nil {
				t.Fatal("close_policy STRICT table accepted non-integer revision")
			}

			receipt, err := Verify(ctx, path)
			if err != nil {
				t.Fatalf("Verify upgraded db: %v", err)
			}
			if receipt.SchemaVersion != Version {
				t.Fatalf("unexpected verify receipt after v%d->v27 upgrade: %+v", startVersion, receipt)
			}
			if _, ok := receipt.Records["close_policy"]; !ok {
				t.Fatalf("verify receipt missing close_policy key: %+v", receipt.Records)
			}
			if _, ok := receipt.Records["close_policy_revision"]; !ok {
				t.Fatalf("verify receipt missing close_policy_revision key: %+v", receipt.Records)
			}
		})
	}
}

func TestClosePolicyFourWayCopySnapshotVerifyAndBiTemporalParity(t *testing.T) {
	ctx := t.Context()
	t1 := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	t3 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	t4 := time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC)

	rev1Payload := testValidClosePolicyPayload("America/New_York")
	rev2Payload := `{"reportingTimezone":"America/Chicago","earliestEligibleDay":1,"targetCloseDay":4,"escalationDay":8,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":false,"quoteMaxAgeDays":0}`
	rev4Payload := `{"reportingTimezone":"Asia/Tokyo","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":false,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":90}`

	srcTarget, srcMem := registerMemoryStore(t)
	if err := srcMem.Update(ctx, func(w Writer) error {
		if err := writeC1Dual(t, w, "v1/closepolicy", "v1/closepolicyrev", "default", 1, "2026-05-01", t1, rev1Payload); err != nil {
			return err
		}
		if err := writeC1Dual(t, w, "v1/closepolicy", "v1/closepolicyrev", "default", 2, "2026-06-01", t2, rev2Payload); err != nil {
			return err
		}
		if err := TombstoneDual(w, DualWriteRequest{
			CurrentCollection:  "v1/closepolicy",
			RevisionCollection: "v1/closepolicyrev",
			EntityParts:        []string{"default"},
			SchemaVersion:      1,
			Revision:           3,
			EffectiveAt:        "2026-07-01",
			RecordedAt:         t3,
			Payload:            json.RawMessage(rev2Payload),
		}); err != nil {
			return err
		}
		return writeC1Dual(t, w, "v1/closepolicy", "v1/closepolicyrev", "default", 4, "2026-08-01", t4, rev4Payload)
	}); err != nil {
		t.Fatalf("seed close_policy lifecycle: %v", err)
	}

	checkStore := func(t *testing.T, label string, target string, st household.Store) {
		t.Helper()
		vr, err := VerifyStore(ctx, target)
		if err != nil {
			t.Fatalf("%s VerifyStore: %v", label, err)
		}
		if vr.Records["close_policy"] != 1 || vr.Records["close_policy_revision"] != 4 {
			t.Fatalf("%s counts = (%d, %d), want (1, 4)", label, vr.Records["close_policy"], vr.Records["close_policy_revision"])
		}
		if err := st.View(ctx, func(r Reader) error {
			// Rev 1 on 2026-05-15
			env1, err := ReadAsOf[json.RawMessage](r, "v1/closepolicyrev", []string{"default"}, AsOfQuery{EffectiveDate: "2026-05-15"}, 1, nil)
			if err != nil || env1.Revision != "1" {
				return fmt.Errorf("asOf 2026-05-15 = (%q, %v), want rev 1", env1.Revision, err)
			}
			// Rev 2 on 2026-06-15
			env2, err := ReadAsOf[json.RawMessage](r, "v1/closepolicyrev", []string{"default"}, AsOfQuery{EffectiveDate: "2026-06-15"}, 1, nil)
			if err != nil || env2.Revision != "2" {
				return fmt.Errorf("asOf 2026-06-15 = (%q, %v), want rev 2", env2.Revision, err)
			}
			// Tombstoned on 2026-07-15
			if _, err := ReadAsOf[json.RawMessage](r, "v1/closepolicyrev", []string{"default"}, AsOfQuery{EffectiveDate: "2026-07-15"}, 1, nil); !errors.Is(err, ErrNotFound) {
				return fmt.Errorf("asOf 2026-07-15 err = %v, want ErrNotFound", err)
			}
			// Re-adopted Rev 4 on 2026-08-15
			env4, err := ReadAsOf[json.RawMessage](r, "v1/closepolicyrev", []string{"default"}, AsOfQuery{EffectiveDate: "2026-08-15"}, 1, nil)
			if err != nil || env4.Revision != "4" {
				return fmt.Errorf("asOf 2026-08-15 = (%q, %v), want rev 4", env4.Revision, err)
			}
			return nil
		}); err != nil {
			t.Fatalf("%s bi-temporal ReadAsOf: %v", label, err)
		}
	}

	checkStore(t, "memory_src", srcTarget, srcMem)

	// Snapshot export -> Memory import.
	var snapBuf bytes.Buffer
	expReceipt, err := ExportSnapshot(ctx, srcTarget, &snapBuf)
	if err != nil {
		t.Fatalf("ExportSnapshot: %v", err)
	}
	if expReceipt.SchemaVersion != Version || expReceipt.Records["close_policy"] != 1 || expReceipt.Records["close_policy_revision"] != 4 {
		t.Fatalf("unexpected export receipt: %+v", expReceipt)
	}
	memSnapTarget, memSnapStore := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, memSnapTarget, bytes.NewReader(snapBuf.Bytes())); err != nil {
		t.Fatalf("ImportSnapshot(memory): %v", err)
	}
	checkStore(t, "memory_snapshot", memSnapTarget, memSnapStore)

	// Copy Memory -> Memory.
	memCopyTarget, memCopyStore := registerMemoryStore(t)
	if err := Copy(ctx, srcTarget, memCopyTarget); err != nil {
		t.Fatalf("Copy(memory->memory): %v", err)
	}
	checkStore(t, "memory_copy", memCopyTarget, memCopyStore)

	if sqliteEnabled {
		// Copy Memory -> SQLite -> Memory.
		sqlitePath := filepath.Join(t.TempDir(), "closepolicy-copy.sqlite")
		if err := Copy(ctx, srcTarget, sqlitePath); err != nil {
			t.Fatalf("Copy(memory->sqlite): %v", err)
		}
		sqlStore, err := OpenStore(ctx, sqlitePath)
		if err != nil {
			t.Fatalf("OpenStore(sqlite): %v", err)
		}
		defer sqlStore.Close()
		checkStore(t, "sqlite_copy", sqlitePath, sqlStore)

		// Snapshot import into SQLite.
		sqliteSnapPath := filepath.Join(t.TempDir(), "closepolicy-snap.sqlite")
		if _, err := ImportSnapshot(ctx, sqliteSnapPath, bytes.NewReader(snapBuf.Bytes())); err != nil {
			t.Fatalf("ImportSnapshot(sqlite): %v", err)
		}
		sqlSnapStore, err := OpenStore(ctx, sqliteSnapPath)
		if err != nil {
			t.Fatalf("OpenStore(sqlite_snap): %v", err)
		}
		defer sqlSnapStore.Close()
		checkStore(t, "sqlite_snapshot", sqliteSnapPath, sqlSnapStore)

		// Dump comparison between Memory source and SQLite snapshot.
		if !reflect.DeepEqual(dumpAllRevisions(t, ctx, srcMem), dumpAllRevisions(t, ctx, sqlSnapStore)) {
			t.Fatal("memory vs sqlite snapshot revision dump mismatch for ClosePolicy")
		}
	}

	// Pre-v27 legacy snapshot omitting closepolicy/closepolicyrev imports cleanly as empty.
	var legacySnap Snapshot
	if err := json.Unmarshal(snapBuf.Bytes(), &legacySnap); err != nil {
		t.Fatal(err)
	}
	filteredCols := make([]SnapshotCollection, 0, len(legacySnap.Collections))
	for _, col := range legacySnap.Collections {
		if col.Name == "closepolicy" || col.Name == "closepolicyrev" {
			continue
		}
		filteredCols = append(filteredCols, col)
	}
	legacySnap.SchemaVersion = 26
	legacySnap.Collections = filteredCols
	checksum, err := snapshotChecksum(legacySnap.Format, legacySnap.SchemaVersion, legacySnap.Collections)
	if err != nil {
		t.Fatal(err)
	}
	legacySnap.SHA256 = checksum
	legacySnapBytes, err := json.Marshal(legacySnap)
	if err != nil {
		t.Fatal(err)
	}
	legacyTarget, _ := registerMemoryStore(t)
	if _, err := ImportSnapshot(ctx, legacyTarget, bytes.NewReader(legacySnapBytes)); err != nil {
		t.Fatalf("ImportSnapshot(pre-v27 legacy snapshot): %v", err)
	}
}

func TestClosePolicyVerifyCopySnapshotRejectCorruptRecords(t *testing.T) {
	ctx := t.Context()
	ts := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	invalidPayloads := []struct {
		name    string
		payload string
	}{
		{"unknown_materiality_limit", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"restatementSingleMaterialityLimit":{"currency":"USD","amount":"50.00"}}`},
		{"unknown_cutoff_time", `{"reportingTimezone":"UTC","cutoffTime":"23:59","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"invalid_tz_local", `{"reportingTimezone":"Local","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"invalid_tz_localtime", `{"reportingTimezone":"localtime","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"invalid_tz_unknown", `{"reportingTimezone":"Mars/Olympus","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"invalid_tz_empty", `{"reportingTimezone":"","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"day_zero", `{"reportingTimezone":"UTC","earliestEligibleDay":0,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"day_29", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":29,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"target_before_earliest", `{"reportingTimezone":"UTC","earliestEligibleDay":6,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"escalation_before_target", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":10,"escalationDay":9,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
		{"quote_max_age_negative", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":-1}`},
		{"quote_max_age_over_90", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":91}`},
		{"unknown_completeness_domain", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"excludedCompletenessDomains":["not_a_domain"]}`},
		{"unsorted_completeness_domains", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"excludedCompletenessDomains":["payroll","loans"]}`},
		{"duplicate_completeness_domains", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"excludedCompletenessDomains":["loans","loans"]}`},
		{"invalid_target_ref", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7,"excludedCompletenessTargets":["bogus-ref"]}`},
		{"missing_required_bool", `{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}`},
	}

	for _, tc := range invalidPayloads {
		t.Run("payload_"+tc.name, func(t *testing.T) {
			target, mem := registerMemoryStore(t)
			if err := mem.Update(ctx, func(w Writer) error {
				return writeC1Dual(t, w, "v1/closepolicy", "v1/closepolicyrev", "default", 1, "2026-06-01", ts, tc.payload)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := VerifyStore(ctx, target); err == nil {
				t.Fatalf("expected VerifyStore to reject %s", tc.name)
			}
			dstTarget, _ := registerMemoryStore(t)
			if err := Copy(ctx, target, dstTarget); err == nil {
				t.Fatalf("expected Copy to reject corrupt close_policy %s", tc.name)
			}
		})
	}

	t.Run("non_singleton_key", func(t *testing.T) {
		target, mem := registerMemoryStore(t)
		if err := mem.Update(ctx, func(w Writer) error {
			return writeC1Dual(t, w, "v1/closepolicy", "v1/closepolicyrev", "custom", 1, "2026-06-01", ts, testValidClosePolicyPayload("UTC"))
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyStore(ctx, target); err == nil {
			t.Fatal("expected VerifyStore to reject non-singleton close_policy key")
		}
		dstTarget, _ := registerMemoryStore(t)
		if err := Copy(ctx, target, dstTarget); err == nil {
			t.Fatal("expected Copy to reject non-singleton close_policy key")
		}
	})

	t.Run("future_schema_version_fails_closed", func(t *testing.T) {
		target, mem := registerMemoryStore(t)
		futureEnv := `{"schemaVersion":2,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":{"reportingTimezone":"UTC","earliestEligibleDay":2,"targetCloseDay":5,"escalationDay":10,"requireFinancialCompleteness":true,"allowAuthorizedExceptions":true,"quoteMaxAgeDays":7}}`
		row := makeC1RowBytes(t, 1, futureEnv)
		if err := mem.Update(ctx, func(w Writer) error {
			if err := w.Put(K("closepolicy", "default"), row); err != nil {
				return err
			}
			return w.Put(K("closepolicyrev", "default", FormatRevisionKey(1)), row)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyStore(ctx, target); err == nil {
			t.Fatal("expected VerifyStore to reject close_policy schemaVersion=2")
		}
		var snapBuf bytes.Buffer
		if _, err := ExportSnapshot(ctx, target, &snapBuf); err != nil {
			t.Fatalf("ExportSnapshot: %v", err)
		}
		snapDst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, snapDst, bytes.NewReader(snapBuf.Bytes())); !errors.Is(err, ErrUnsupportedSchemaVersion) {
			t.Fatalf("ImportSnapshot future schemaVersion err = %v, want ErrUnsupportedSchemaVersion", err)
		}
	})

	t.Run("snapshot_rejects_missing_companion_rev", func(t *testing.T) {
		target, mem := registerMemoryStore(t)
		if err := mem.Update(ctx, func(w Writer) error {
			return writeC1Dual(t, w, "v1/closepolicy", "v1/closepolicyrev", "default", 1, "2026-06-01", ts, testValidClosePolicyPayload("UTC"))
		}); err != nil {
			t.Fatal(err)
		}
		var snapBuf bytes.Buffer
		if _, err := ExportSnapshot(ctx, target, &snapBuf); err != nil {
			t.Fatal(err)
		}
		var badSnap Snapshot
		if err := json.Unmarshal(snapBuf.Bytes(), &badSnap); err != nil {
			t.Fatal(err)
		}
		trimmedCols := make([]SnapshotCollection, 0, len(badSnap.Collections))
		for _, col := range badSnap.Collections {
			if col.Name == "closepolicyrev" {
				continue
			}
			trimmedCols = append(trimmedCols, col)
		}
		badSnap.Collections = trimmedCols
		checksum, err := snapshotChecksum(badSnap.Format, badSnap.SchemaVersion, badSnap.Collections)
		if err != nil {
			t.Fatal(err)
		}
		badSnap.SHA256 = checksum
		badSnapBytes, err := json.Marshal(badSnap)
		if err != nil {
			t.Fatal(err)
		}
		dstTarget, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, dstTarget, bytes.NewReader(badSnapBytes)); err == nil {
			t.Fatal("expected ImportSnapshot to reject closepolicy missing companion closepolicyrev")
		}
	})

	t.Run("tombstone_nonempty_corrupt_rejected_and_empty_preserved", func(t *testing.T) {
		validEnv := `{"schemaVersion":1,"revision":"1","status":"active","effectiveAt":"2026-06-01","recordedAt":"2026-06-01T12:00:00Z","payload":` + testValidClosePolicyPayload("UTC") + `}`
		validRow := makeC1RowBytes(t, 1, validEnv)

		// Corrupt nonempty tombstone must be rejected by Verify, Copy, and ImportSnapshot.
		corruptTomb := `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{"unexpectedField":true}}`
		corruptRow := makeC1RowBytes(t, 2, corruptTomb)
		badTarget, badMem := registerMemoryStore(t)
		if err := badMem.Update(ctx, func(w Writer) error {
			if err := w.Put(K("closepolicyrev", "default", FormatRevisionKey(1)), validRow); err != nil {
				return err
			}
			return w.Put(K("closepolicyrev", "default", FormatRevisionKey(2)), corruptRow)
		}); err != nil {
			t.Fatal(err)
		}
		if _, err := VerifyStore(ctx, badTarget); err == nil {
			t.Fatal("expected VerifyStore to reject corrupt nonempty close_policy tombstone")
		}
		badCopyDst, _ := registerMemoryStore(t)
		if err := Copy(ctx, badTarget, badCopyDst); err == nil {
			t.Fatal("expected Copy to reject corrupt nonempty close_policy tombstone")
		}
		var badSnap bytes.Buffer
		if _, err := ExportSnapshot(ctx, badTarget, &badSnap); err != nil {
			t.Fatalf("ExportSnapshot(corrupt tombstone): %v", err)
		}
		badSnapDst, _ := registerMemoryStore(t)
		if _, err := ImportSnapshot(ctx, badSnapDst, bytes.NewReader(badSnap.Bytes())); err == nil {
			t.Fatal("expected ImportSnapshot to reject corrupt nonempty close_policy tombstone")
		}

		// Generic C0 empty tombstones (omitted payload, null, {}, { }) must pass Verify, Copy, and ImportSnapshot.
		for _, tc := range []struct {
			name string
			env  string
		}{
			{"omitted", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z"}`},
			{"null", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":null}`},
			{"empty_obj", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{}}`},
			{"space_obj", `{"schemaVersion":1,"revision":"2","status":"tombstoned","effectiveAt":"2026-07-01","recordedAt":"2026-07-01T12:00:00Z","payload":{   }}`},
		} {
			okTarget, okMem := registerMemoryStore(t)
			tombRow := makeC1RowBytes(t, 2, tc.env)
			if err := okMem.Update(ctx, func(w Writer) error {
				if err := w.Put(K("closepolicyrev", "default", FormatRevisionKey(1)), validRow); err != nil {
					return err
				}
				return w.Put(K("closepolicyrev", "default", FormatRevisionKey(2)), tombRow)
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := VerifyStore(ctx, okTarget); err != nil {
				t.Fatalf("VerifyStore(empty tombstone %s): %v", tc.name, err)
			}
			okCopyDst, _ := registerMemoryStore(t)
			if err := Copy(ctx, okTarget, okCopyDst); err != nil {
				t.Fatalf("Copy(empty tombstone %s): %v", tc.name, err)
			}
			var okSnap bytes.Buffer
			if _, err := ExportSnapshot(ctx, okTarget, &okSnap); err != nil {
				t.Fatalf("ExportSnapshot(empty tombstone %s): %v", tc.name, err)
			}
			okSnapDst, _ := registerMemoryStore(t)
			if _, err := ImportSnapshot(ctx, okSnapDst, bytes.NewReader(okSnap.Bytes())); err != nil {
				t.Fatalf("ImportSnapshot(empty tombstone %s): %v", tc.name, err)
			}
		}
	})

	// Sanity check unused import guard.
	_ = context.Background()
	_ = memory.New
}
