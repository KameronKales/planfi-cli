package factorycontrol

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestArchMetricsDuplicatePrimitivesZeroFalsePositivesAndCounts(t *testing.T) {
	t.Run("zero_false_positives_on_distinct_financial_ops", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "cli/ops_forecast.go", `package cli

func init() {
	registerOperation(operation[planning.RothConversionComparisonRequest, planning.RothConversionComparisonResult]("forecast", "compare-roth-conversions", "Compare Roth conversion strategies.", "none"))
	registerOperation(operation[planning.InheritedIRARequest, planning.InheritedIRAResult]("forecast", "compare-inherited-ira", "Compare Traditional/Inherited IRA withdrawal rules.", "none"))
	registerOperation(operation[planning.HSAStrategyComparisonRequest, planning.HSAStrategyComparisonResult]("forecast", "compare-hsa-strategy", "Compare HSA spend vs. invest strategies.", "none"))
	registerOperation(operation[planning.Education529ComparisonRequest, planning.Education529ComparisonResult]("forecast", "compare-529-funding", "Compare 529 education funding strategies.", "none"))
}
`)
		writeTestFile(t, root, "cli/ops_loans.go", `package cli

func init() {
	registerOperation(operation[planning.CompareDebtPayoffRequest, planning.CompareDebtPayoffReport]("loans", "compare-debt-payoff", "Compare avalanche vs. snowball debt payoff.", "read"))
	registerOperation(operation[planning.CompareDebtVsInvestRequest, planning.CompareDebtVsInvestReport]("loans", "compare-debt-vs-invest", "Compare paying extra debt principal vs. investing.", "read"))
}
`)
		writeTestFile(t, root, "planning/household_state.go", `package planning

// Replaces superseded preC5OverallDigest..preA1OverallDigest helpers.
var docNote = "preC11OverallDigest"

func computeHouseholdOverallDigest() string { return "" }
`)

		scan, err := CollectStructuralDuplicateScan(root, StructuralDuplicateScanOptions{})
		if err != nil {
			t.Fatalf("CollectStructuralDuplicateScan: %v", err)
		}
		if scan.Schema != FactoryStructuralDuplicateScanSchemaV1 {
			t.Fatalf("schema = %q, want %q", scan.Schema, FactoryStructuralDuplicateScanSchemaV1)
		}
		if scan.DeprecatedOpAliasesCount != 0 ||
			scan.DuplicateOpNamesCount != 0 ||
			scan.BannedPatternDeclarationsCount != 0 ||
			scan.TrackedCohesionRemediationsCount != 0 {
			t.Fatalf("expected all zero counts on clean distinct financial ops, got %+v", scan)
		}
	})

	t.Run("accurate_counts_and_crlf_parity", func(t *testing.T) {
		root := t.TempDir()
		writeTestFile(t, root, "cli/ops_bank.go", strings.Join([]string{
			"package cli",
			"func init() {",
			`	registerOperation(operation[Req, Res]("bank", "list-bank-transfers", "List.", "read"))`,
			`	registerOperation(deprecatedOperation[Req, Res]("bank", "bank-transfers", "list-bank-transfers", "Legacy.", "read"))`,
			`	registerOperation(deprecatedOperation[Req, Res]("bank", "merchant-rules", "list-merchant-rules", "Legacy.", "read"))`,
			`	registerOperation(operation[Req, Res]("bank", "dup-op", "First registration.", "read"))`,
			"}",
		}, "\r\n")+"\r\n")
		writeTestFile(t, root, "cli/ops_extra.go", `package cli
func init() {
	registerOperation(operation[Req, Res]("bank", "dup-op", "Duplicate registration.", "read"))
}
`)
		// Test file must be ignored by OpsFilePattern scan.
		writeTestFile(t, root, "cli/ops_extra_test.go", `package cli
func helper() {
	_ = deprecatedOperation[Req, Res]("bank", "test-only-alias", "dup-op", "Test only.", "read")
	_ = operation[Req, Res]("bank", "list-bank-transfers", "Test duplicate.", "read")
}
`)
		writeTestFile(t, root, "planning/legacy_digest.go", strings.Join([]string{
			"package planning",
			"// Comment referencing preC99OverallDigest must not trigger.",
			`var msg = "preC98OverallDigest"`,
			"func preC11OverallDigest() string { return msg }",
			"var preC12OverallDigest = func() string { return msg }",
		}, "\r\n")+"\r\n")
		writeTestFile(t, root, "docs/architecture-cohesion.md", strings.Join([]string{
			"# Cohesion Guide (ARCH-COH-01)",
			"- **`COH-1`** (`#1040`): unified digest.",
			"- **`COH-2`** (`#1041`): unified MCP policy.",
			"- Summary: COH-1,COH-3 and invalid COH-0 / ARCH-COH-1 / COH-4-draft.",
		}, "\r\n")+"\r\n")

		scan, err := CollectStructuralDuplicateScan(root, StructuralDuplicateScanOptions{})
		if err != nil {
			t.Fatalf("CollectStructuralDuplicateScan: %v", err)
		}
		if scan.DeprecatedOpAliasesCount != 2 || !reflect.DeepEqual(scan.DeprecatedOpAliases, []string{"bank-transfers", "merchant-rules"}) {
			t.Fatalf("deprecated aliases = (%d, %v), want (2, [bank-transfers merchant-rules])", scan.DeprecatedOpAliasesCount, scan.DeprecatedOpAliases)
		}
		if scan.DuplicateOpNamesCount != 1 || !reflect.DeepEqual(scan.DuplicateOpNames, []string{"dup-op"}) {
			t.Fatalf("duplicate ops = (%d, %v), want (1, [dup-op])", scan.DuplicateOpNamesCount, scan.DuplicateOpNames)
		}
		wantBanned := []string{
			"planning/legacy_digest.go:preC11OverallDigest",
			"planning/legacy_digest.go:preC12OverallDigest",
		}
		if scan.BannedPatternDeclarationsCount != 2 || !reflect.DeepEqual(scan.BannedPatternDeclarations, wantBanned) {
			t.Fatalf("banned decls = (%d, %v), want (2, %v)", scan.BannedPatternDeclarationsCount, scan.BannedPatternDeclarations, wantBanned)
		}
		if scan.TrackedCohesionRemediationsCount != 3 || !reflect.DeepEqual(scan.CohesionIDs, []string{"COH-1", "COH-2", "COH-3"}) {
			t.Fatalf("cohesion = (%d, %v), want (3, [COH-1 COH-2 COH-3])", scan.TrackedCohesionRemediationsCount, scan.CohesionIDs)
		}

		// Verify integration with pure EvaluateArchMetrics.
		t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
		t1 := t0.Add(24 * time.Hour)
		rep, err := EvaluateArchMetrics(makeCompleteArchMetricsSnapshot(t0, t1), ArchMetricsOptions{
			Since:                   t0,
			Until:                   t1,
			StructuralDuplicateScan: &scan,
		})
		if err != nil {
			t.Fatalf("EvaluateArchMetrics: %v", err)
		}
		dp := rep.Outcomes.DuplicatePrimitives
		if dp.EvidenceStatus != EvidenceStatusComplete || len(dp.MissingEvidence) != 0 {
			t.Fatalf("duplicate_primitives evidence = (%q, %v), want complete/empty", dp.EvidenceStatus, dp.MissingEvidence)
		}
		if *dp.DeprecatedOpAliasesCount != 2 || *dp.DuplicateOpNamesCount != 1 || *dp.BannedPatternDeclarationsCount != 2 || *dp.TrackedCohesionRemediationsCount != 3 {
			t.Fatalf("unexpected evaluated duplicate_primitives: %+v", dp)
		}
	})
}

func TestArchMetricsDuplicatePrimitivesCustomForkPathsAndPrivacy(t *testing.T) {
	root := t.TempDir()
	writeTestFile(t, root, "pkg/endpoints/ep_orders.go", `package endpoints
func init() {
	registerOperation(deprecatedOperation[Req, Res]("orders", "old-orders", "list-orders", "Old.", "read"))
}
`)
	writeTestFile(t, root, "core/engine/legacy.go", `package engine
const legacyHashV2 = "SECRET_SOURCE_BODY_TOKEN"
`)

	scan, err := CollectStructuralDuplicateScan(root, StructuralDuplicateScanOptions{
		OpsDir:            "pkg/endpoints",
		OpsFilePattern:    "ep_*.go",
		PlanningDir:       "core/engine",
		BannedDeclPattern: `^legacyHashV[0-9]+$`,
	})
	if err != nil {
		t.Fatalf("custom fork scan: %v", err)
	}
	if scan.DeprecatedOpAliasesCount != 1 || scan.BannedPatternDeclarationsCount != 1 || scan.DuplicateOpNamesCount != 0 {
		t.Fatalf("unexpected custom fork scan: %+v", scan)
	}
	if !reflect.DeepEqual(scan.BannedPatternDeclarations, []string{"core/engine/legacy.go:legacyHashV2"}) {
		t.Fatalf("unexpected banned decls: %v", scan.BannedPatternDeclarations)
	}

	raw, err := json.Marshal(scan)
	if err != nil {
		t.Fatalf("marshal StructuralDuplicateScan: %v", err)
	}
	jsonStr := string(raw)
	if strings.Contains(jsonStr, root) || strings.Contains(jsonStr, filepath.ToSlash(root)) || strings.Contains(jsonStr, filepath.Base(root)) || strings.Contains(jsonStr, "SECRET_SOURCE_BODY_TOKEN") {
		t.Fatalf("StructuralDuplicateScan JSON leaked host path or source snippet:\n%s", jsonStr)
	}

	// Fail-closed validation checks.
	if _, err := CollectStructuralDuplicateScan(root, StructuralDuplicateScanOptions{
		BannedDeclPattern: "[invalid-regex",
	}); err == nil {
		t.Fatalf("expected error for invalid BannedDeclPattern")
	}
	if _, err := CollectStructuralDuplicateScan(root, StructuralDuplicateScanOptions{
		OpsDir: "does/not/exist",
	}); err == nil {
		t.Fatalf("expected error for missing explicit OpsDir")
	}
	if _, err := CollectStructuralDuplicateScan(root, StructuralDuplicateScanOptions{
		PlanningDir: "../escape",
	}); err == nil {
		t.Fatalf("expected error for path traversal in PlanningDir")
	}
}

func TestArchMetricsDuplicatePrimitivesLiveRepoParityAndIsolation(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	scan, err := CollectStructuralDuplicateScan(repoRoot, StructuralDuplicateScanOptions{})
	if err != nil {
		t.Fatalf("CollectStructuralDuplicateScan on live repo: %v", err)
	}
	if scan.Schema != FactoryStructuralDuplicateScanSchemaV1 {
		t.Fatalf("schema = %q, want %q", scan.Schema, FactoryStructuralDuplicateScanSchemaV1)
	}
	if scan.DeprecatedOpAliasesCount != 7 {
		t.Fatalf("live deprecated_op_aliases_count = %d (%v), want 7", scan.DeprecatedOpAliasesCount, scan.DeprecatedOpAliases)
	}
	if scan.DuplicateOpNamesCount != 0 {
		t.Fatalf("live duplicate_op_names_count = %d (%v), want 0", scan.DuplicateOpNamesCount, scan.DuplicateOpNames)
	}
	if scan.BannedPatternDeclarationsCount != 0 {
		t.Fatalf("live banned_pattern_declarations_count = %d (%v), want 0", scan.BannedPatternDeclarationsCount, scan.BannedPatternDeclarations)
	}
	if scan.TrackedCohesionRemediationsCount != 4 || !reflect.DeepEqual(scan.CohesionIDs, []string{"COH-1", "COH-2", "COH-3", "COH-4"}) {
		t.Fatalf("live cohesion remediations = (%d, %v), want (4, [COH-1 COH-2 COH-3 COH-4])", scan.TrackedCohesionRemediationsCount, scan.CohesionIDs)
	}

	// Enforce INV-0003-06 / INV-0003-07: zero imports of cli/ or planning/ in collector source files.
	fset := token.NewFileSet()
	for _, srcFile := range []string{"arch_metrics_git.go", "arch_metrics_structural.go"} {
		parsed, err := parser.ParseFile(fset, srcFile, nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse imports of %s: %v", srcFile, err)
		}
		for _, imp := range parsed.Imports {
			p := strings.Trim(imp.Path.Value, `"`)
			if strings.Contains(p, "/cli") || strings.Contains(p, "/planning") {
				t.Fatalf("%s must not import cli/ or planning/, found %q", srcFile, p)
			}
		}
	}
}

func writeTestFile(t *testing.T, root, relSlash, content string) {
	t.Helper()
	full := filepath.Join(root, filepath.FromSlash(relSlash))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", relSlash, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", relSlash, err)
	}
}
