package factorycontrol

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLearningsLedgerValidAndHealthStats(t *testing.T) {
	path := filepath.Join("..", "..", "docs", "factory-learnings.md")
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)
	health, err := AuditLearningsLedger(path, now)
	if err != nil {
		t.Fatalf("docs/factory-learnings.md failed audit: %v", err)
	}
	if health.ActiveEntries == 0 || health.PromotedEntries < 0 {
		t.Fatalf("expected active entries and non-negative promoted entries, got %+v", health)
	}
	if health.LineCount == 0 || health.LineCount > MaxLearningsLines {
		t.Fatalf("unexpected line_count: %+v", health)
	}
	if health.OldestActiveEntryDays < 0 {
		t.Fatalf("expected non-negative oldest_active_entry_days, got %d", health.OldestActiveEntryDays)
	}

	// Verify exact day calculation and active/promoted parsing against a synthetic fixture.
	synth := "| Date | Area | Trigger / Symptom | Rule / Fix | Promotion Status |\n| --- | --- | --- | --- | --- |\n| 2026-12-05 | ci | s | f | active |\n| 2026-12-05 | cli | s2 | f2 | promoted:cli/ops_schema_test.go |\n"
	synthHealth, err := auditLearningsContent(synth, now)
	if err != nil {
		t.Fatal(err)
	}
	if synthHealth.ActiveEntries != 1 || synthHealth.PromotedEntries != 1 || synthHealth.OldestActiveEntryDays != 10 {
		t.Fatalf("expected synthetic active=1 promoted=1 oldest_active_entry_days=10, got %+v", synthHealth)
	}
}

func TestLearningsLedgerRejectsOversizedMalformedAndSecrets(t *testing.T) {
	now := time.Date(2026, 12, 15, 0, 0, 0, 0, time.UTC)

	// 1. Oversized (>30 active entries).
	var tooMany strings.Builder
	tooMany.WriteString("| Date | Area | Trigger / Symptom | Rule / Fix | Promotion Status |\n| --- | --- | --- | --- | --- |\n")
	for i := 0; i < MaxLearningsActiveEntries+1; i++ {
		fmt.Fprintf(&tooMany, "| 2026-12-01 | cli | symptom %d | fix %d | active |\n", i, i)
	}
	if _, err := auditLearningsContent(tooMany.String(), now); err == nil {
		t.Fatal("expected error for >30 active entries")
	}

	// 2. Oversized (>150 lines).
	tooLong := strings.Repeat("\n", MaxLearningsLines) + "| Date | Area | Trigger / Symptom | Rule / Fix | Promotion Status |\n| --- | --- | --- | --- | --- |\n| 2026-12-01 | cli | s | f | active |\n"
	if _, err := auditLearningsContent(tooLong, now); err == nil {
		t.Fatal("expected error for >150 lines")
	}

	// 3. Malformed area / date / promotion status.
	for _, badRow := range []string{
		"| 12-01-2026 | cli | s | f | active |",
		"| 2026-12-01 | unknown | s | f | active |",
		"| 2026-12-01 | cli | s | f | stale |",
		"| 2026-12-01 | cli | s | f | promoted: |",
	} {
		doc := "| Date | Area | Trigger / Symptom | Rule / Fix | Promotion Status |\n| --- | --- | --- | --- | --- |\n" + badRow + "\n"
		if _, err := auditLearningsContent(doc, now); err == nil {
			t.Fatalf("expected malformed row failure for %q", badRow)
		}
	}

	// 4. Secret / household path leak.
	secretDoc := "| Date | Area | Trigger / Symptom | Rule / Fix | Promotion Status |\n| --- | --- | --- | --- | --- |\n| 2026-12-01 | ci | leaked ghp_1234567890abcdef | redact | active |\n"
	if _, err := auditLearningsContent(secretDoc, now); err == nil {
		t.Fatal("expected privacy failure for secret token in ledger")
	}
}
