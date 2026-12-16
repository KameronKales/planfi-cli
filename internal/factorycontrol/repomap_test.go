package factorycontrol

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestBuildRepoMapDeterministicFromLiveRepo(t *testing.T) {
	root := filepath.Join("..", "..")
	fixedNow := time.Date(2026, 12, 11, 20, 0, 0, 0, time.UTC)

	full, err := BuildRepoMap(root, RepoMapOptions{Now: fixedNow})
	if err != nil {
		t.Fatalf("BuildRepoMap: %v", err)
	}
	if full.OperationCount < 50 || len(full.Operations) != full.OperationCount {
		t.Fatalf("expected >= 50 registered operations, got %d", full.OperationCount)
	}
	if len(full.StorageMigrations) == 0 || len(full.ConformanceGroups) == 0 || len(full.Docs) == 0 {
		t.Fatalf("expected non-empty migrations/conformance/docs, got mig=%d conf=%d docs=%d",
			len(full.StorageMigrations), len(full.ConformanceGroups), len(full.Docs))
	}
	if len(full.ActiveLearnings) == 0 {
		t.Fatalf("expected active learnings extracted from docs/factory-learnings.md")
	}
	for _, l := range full.ActiveLearnings {
		if l.Status != "active" {
			t.Fatalf("expected only active learnings, got %+v", l)
		}
	}

	// Verify every indexed operation resolves to a non-empty domain/feature handler and schema file.
	for _, op := range full.Operations {
		if op.HandlerFile == "" || op.HandlerFile == "cli/ops.go" {
			t.Errorf("operation %q has invalid HandlerFile %q", op.Name, op.HandlerFile)
		}
		if op.SchemaFile == "" || op.SchemaFile == "cli/ops_schema.go" {
			t.Errorf("operation %q has invalid SchemaFile %q", op.Name, op.SchemaFile)
		}
	}

	// Verify a known operation resolves with exact types and handler file.
	found := false
	for _, op := range full.Operations {
		if op.Name == "compare-mortgage-refinance" {
			found = true
			if op.Domain != "loans" || op.RequestType != "planning.MortgageRefinanceRequest" || op.HandlerFile == "" {
				t.Fatalf("unexpected compare-mortgage-refinance mapping: %+v", op)
			}
		}
	}
	if !found {
		t.Fatalf("expected compare-mortgage-refinance in RepoMap")
	}

	// Domain filter narrows operations deterministically.
	loansOnly, err := BuildRepoMap(root, RepoMapOptions{Domain: "loans", Area: "planning", Now: fixedNow})
	if err != nil {
		t.Fatalf("BuildRepoMap filtered: %v", err)
	}
	if loansOnly.OperationCount == 0 || loansOnly.OperationCount >= full.OperationCount {
		t.Fatalf("expected filtered loans count between 1 and %d, got %d", full.OperationCount-1, loansOnly.OperationCount)
	}
	for _, op := range loansOnly.Operations {
		if op.Domain != "loans" {
			t.Fatalf("expected only loans domain, got %+v", op)
		}
	}

	md := FormatRepoMapMarkdown(loansOnly)
	if !strings.Contains(md, "compare-mortgage-refinance") || !strings.Contains(md, "Registered Operations") {
		t.Fatalf("unexpected markdown output:\n%s", md)
	}
}
