//go:build !planfi_nosqlite

package storage

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
			if err := db.Close(); err != nil {
				t.Fatalf("close upgraded db: %v", err)
			}

			// 3. Post-upgrade storage.Verify must match manifest record counts across all 21 collections.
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
		})
	}
}
