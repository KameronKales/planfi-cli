package factorycontrol

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type syntheticGitRepo struct {
	t   *testing.T
	dir string
}

func newSyntheticGitRepo(t *testing.T) *syntheticGitRepo {
	t.Helper()
	dir := t.TempDir()
	r := &syntheticGitRepo{t: t, dir: dir}
	r.git("init", "-b", "main")
	r.git("config", "user.name", "Synthetic Maintainer")
	r.git("config", "user.email", "synthetic@example.invalid")
	r.git("config", "commit.gpgsign", "false")
	r.git("config", "tag.gpgsign", "false")
	return r
}

func (r *syntheticGitRepo) git(args ...string) string {
	r.t.Helper()
	return r.gitWithEnv(nil, args...)
}

func (r *syntheticGitRepo) gitWithEnv(extraEnv []string, args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", r.dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C")
	cmd.Env = append(cmd.Env, extraEnv...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func (r *syntheticGitRepo) writeFile(relSlash, content string) {
	r.t.Helper()
	full := filepath.Join(r.dir, filepath.FromSlash(relSlash))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		r.t.Fatalf("mkdir %s: %v", relSlash, err)
	}
	if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
		r.t.Fatalf("write %s: %v", relSlash, err)
	}
}

func (r *syntheticGitRepo) removeFile(relSlash string) {
	r.t.Helper()
	full := filepath.Join(r.dir, filepath.FromSlash(relSlash))
	if err := os.Remove(full); err != nil {
		r.t.Fatalf("remove %s: %v", relSlash, err)
	}
}

func (r *syntheticGitRepo) commitAt(ts time.Time, msg string, authorName, authorEmail string) string {
	r.t.Helper()
	r.git("add", "-A")
	stamp := ts.UTC().Format(time.RFC3339)
	env := []string{
		"GIT_AUTHOR_DATE=" + stamp,
		"GIT_COMMITTER_DATE=" + stamp,
	}
	if authorName != "" {
		env = append(env, "GIT_AUTHOR_NAME="+authorName, "GIT_COMMITTER_NAME="+authorName)
	}
	if authorEmail != "" {
		env = append(env, "GIT_AUTHOR_EMAIL="+authorEmail, "GIT_COMMITTER_EMAIL="+authorEmail)
	}
	r.gitWithEnv(env, "commit", "-m", msg)
	return r.git("rev-parse", "HEAD")
}

func (r *syntheticGitRepo) tagAt(ts time.Time, name string, annotated bool) {
	r.t.Helper()
	if !annotated {
		r.git("tag", name)
		return
	}
	stamp := ts.UTC().Format(time.RFC3339)
	r.gitWithEnv([]string{
		"GIT_COMMITTER_DATE=" + stamp,
	}, "tag", "-a", name, "-m", "Release "+name)
}

func makeCompleteArchMetricsSnapshot(since, until time.Time) Snapshot {
	obsAt := until
	return Snapshot{
		Repository:  "KameronKales/planfi-cli",
		GeneratedAt: until,
		ObservedAt:  &obsAt,
		ObservationCompleteness: &SnapshotObservationCompleteness{
			Issues:       &CollectionObservationCompleteness{Complete: boolPtr(true)},
			PullRequests: &CollectionObservationCompleteness{Complete: boolPtr(true)},
		},
	}
}

func TestArchMetricsGitContractChurnBoundaryF4(t *testing.T) {
	r := newSyntheticGitRepo(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	// Baseline anchor at v0.1.0-rc.28
	r.writeFile("cli/ops_budget.go", `package cli

func init() {
	registerOperation(operation[monthRequest, planning.BudgetMonth]("budget", "budget-month", "Read monthly budget.", "read"))
}
`)
	r.writeFile("cli/ops_loans.go", `package cli

func init() {
	registerOperation(operation[planning.PropertySummaryRequest, planning.PropertySummaryResult]("loans", "property-summary", "Read property summary.", "read"))
}
`)
	r.writeFile("internal/storage/023.sql", "CREATE TABLE tax_year_positions (id TEXT PRIMARY KEY);\n")
	anchorSHA := r.commitAt(t0, "baseline v0.1.0-rc.28", "", "")
	r.tagAt(t0, "v0.1.0-rc.28", true)

	// Commit 1: new cli/ops_tax.go (+3 canonical ops)
	r.writeFile("cli/ops_tax.go", `package cli

func init() {
	registerOperation(operation[planning.SaveTaxYearPositionRequest, planning.VersionedEnvelope[planning.TaxYearPosition]]("tax", "save-tax-year-position", "Save tax position.", "write"))
	registerOperation(operation[planning.GetTaxYearPositionRequest, planning.VersionedEnvelope[planning.TaxYearPosition]]("tax", "get-tax-year-position", "Get tax position.", "read"))
	registerOperation(operation[planning.ListTaxYearPositionsRequest, []planning.VersionedEnvelope[planning.TaxYearPosition]]("tax", "list-tax-year-positions", "List tax positions.", "read"))
}
`)
	r.commitAt(t0.Add(24*time.Hour), "feat: add 3 tax ops", "", "")

	// Commit 2: new unshipped internal/storage/024.sql
	r.writeFile("internal/storage/024.sql", "CREATE TABLE evidence_refs (id TEXT PRIMARY KEY);\n")
	r.commitAt(t0.Add(48*time.Hour), "feat: add 024.sql", "", "")

	// Commit 3: edit unshipped internal/storage/024.sql (must NOT count as migration rework)
	r.writeFile("internal/storage/024.sql", "CREATE TABLE evidence_refs (id TEXT PRIMARY KEY, verified INTEGER NOT NULL DEFAULT 0);\n")
	r.commitAt(t0.Add(72*time.Hour), "chore: refine unshipped 024.sql", "", "")

	// Commit 4: move property-summary from cli/ops_loans.go to cli/ops_property_summary.go (same signature)
	r.writeFile("cli/ops_loans.go", "package cli\n")
	r.writeFile("cli/ops_property_summary.go", `package cli

func init() {
	registerOperation(operation[planning.PropertySummaryRequest, planning.PropertySummaryResult]("loans", "property-summary", "Read property summary (moved).", "read"))
}
`)
	r.commitAt(t0.Add(96*time.Hour), "refactor: split property-summary into dedicated ops file", "", "")

	// Commit 5: change shipped budget-month RequestType
	r.writeFile("cli/ops_budget.go", `package cli

func init() {
	registerOperation(operation[planning.BudgetMonthRequestV2, planning.BudgetMonth]("budget", "budget-month", "Read monthly budget.", "read"))
}
`)
	r.commitAt(t0.Add(120*time.Hour), "feat!: change budget-month request type", "", "")

	// Commit 6: add deprecatedOperation[...] in cli/ops_bank.go
	r.writeFile("cli/ops_bank.go", `package cli

func init() {
	registerOperation(deprecatedOperation[struct{}, []planning.BankTransfer]("bank", "bank-transfers", "list-bank-transfers", "Legacy alias.", "read"))
}
`)
	r.commitAt(t0.Add(144*time.Hour), "chore: add deprecated bank-transfers alias", "", "")

	// Commit 7: edit shipped internal/storage/023.sql
	r.writeFile("internal/storage/023.sql", "CREATE TABLE tax_year_positions (id TEXT PRIMARY KEY, status TEXT NOT NULL);\n")
	r.commitAt(t0.Add(168*time.Hour), "fix: rework shipped 023.sql", "", "")

	// Add an untracked working-tree file to prove CollectGitContractWindow never mutates or reads dirty worktree.
	r.writeFile("cli/ops_dirty_untracked.go", "package cli\n// untracked dirty file\n")
	statusBefore := r.git("status", "--porcelain")

	until := t0.Add(200 * time.Hour)

	// Full scan (MaxCommits = 500)
	gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
		Since:      t0,
		Until:      until,
		MaxCommits: 500,
	})
	if err != nil {
		t.Fatalf("CollectGitContractWindow full scan: %v", err)
	}

	statusAfter := r.git("status", "--porcelain")
	if statusBefore != statusAfter {
		t.Fatalf("working tree mutated: before=%q after=%q", statusBefore, statusAfter)
	}

	if gw.Schema != FactoryGitContractWindowSchemaV1 {
		t.Fatalf("schema = %q, want %q", gw.Schema, FactoryGitContractWindowSchemaV1)
	}
	if gw.ShippedAnchorSource != ShippedAnchorSourceLatestReleaseTagBeforeSince {
		t.Fatalf("shipped_anchor_source = %q, want %q", gw.ShippedAnchorSource, ShippedAnchorSourceLatestReleaseTagBeforeSince)
	}
	if gw.ShippedAnchorRef != "v0.1.0-rc.28" || gw.ShippedAnchorSHA != anchorSHA {
		t.Fatalf("shipped anchor = (%q, %q), want (v0.1.0-rc.28, %q)", gw.ShippedAnchorRef, gw.ShippedAnchorSHA, anchorSHA)
	}
	if gw.CommitsAnalyzed != 7 || gw.CommitsTruncated {
		t.Fatalf("commits_analyzed=%d commits_truncated=%v, want 7, false", gw.CommitsAnalyzed, gw.CommitsTruncated)
	}
	if gw.AdditiveOpsCount != 3 ||
		gw.ModifiedShippedOpsCount != 1 ||
		gw.DeprecatedOpsAddedCount != 1 ||
		gw.MigrationReworkCommitsCount != 1 ||
		gw.RenameOnlyOpsMovesCount != 1 ||
		gw.ADRRevisionsCount != 0 {
		t.Fatalf("unexpected F-4 counts: %+v", gw)
	}

	// Evaluate through pure EvaluateArchMetrics
	snap := makeCompleteArchMetricsSnapshot(t0, until)
	rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{
		Since:             t0,
		Until:             until,
		GitContractWindow: &gw,
	})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics full F-4: %v", err)
	}
	pc := rep.Outcomes.PublicContractChurn
	if pc.EvidenceStatus != EvidenceStatusComplete || len(pc.MissingEvidence) != 0 {
		t.Fatalf("public_contract_churn evidence = (%q, %v), want complete/empty", pc.EvidenceStatus, pc.MissingEvidence)
	}
	if pc.ContractChurnRatio == nil || *pc.ContractChurnRatio != 0.5 {
		t.Fatalf("contract_churn_ratio = %v, want 0.5", pc.ContractChurnRatio)
	}

	// Adjacent cap truncation (MaxCommits = 2) -> fail closed
	truncGW, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
		Since:      t0,
		Until:      until,
		MaxCommits: 2,
	})
	if err != nil {
		t.Fatalf("CollectGitContractWindow truncated: %v", err)
	}
	if !truncGW.CommitsTruncated || truncGW.CommitsAnalyzed != 2 {
		t.Fatalf("truncated window = (truncated=%v, analyzed=%d), want (true, 2)", truncGW.CommitsTruncated, truncGW.CommitsAnalyzed)
	}
	if len(truncGW.Commits) != 0 {
		t.Fatalf("truncated window should not emit partial commits, got %d", len(truncGW.Commits))
	}

	truncRep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{
		Since:             t0,
		Until:             until,
		GitContractWindow: &truncGW,
	})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics truncated F-4: %v", err)
	}
	tpc := truncRep.Outcomes.PublicContractChurn
	if tpc.EvidenceStatus != EvidenceStatusIndeterminate {
		t.Fatalf("truncated evidence_status = %q, want indeterminate", tpc.EvidenceStatus)
	}
	if !reflect.DeepEqual(tpc.MissingEvidence, []string{"git_history:commits_truncated"}) {
		t.Fatalf("truncated missing_evidence = %v, want [git_history:commits_truncated]", tpc.MissingEvidence)
	}
	if tpc.CommitsAnalyzed == nil || *tpc.CommitsAnalyzed != 2 || !tpc.CommitsTruncated {
		t.Fatalf("truncated commits metadata = (%v, %v), want (2, true)", tpc.CommitsAnalyzed, tpc.CommitsTruncated)
	}
	rawJSON, err := json.Marshal(tpc)
	if err != nil {
		t.Fatalf("marshal truncated outcome: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(rawJSON, &decoded); err != nil {
		t.Fatalf("unmarshal truncated outcome: %v", err)
	}
	for _, nullField := range []string{
		"additive_ops_count",
		"modified_shipped_ops_count",
		"deprecated_ops_added_count",
		"migration_rework_commits_count",
		"rename_only_ops_moves_count",
		"adr_revisions_count",
		"contract_churn_ratio",
	} {
		if val, ok := decoded[nullField]; !ok || val != nil {
			t.Fatalf("truncated field %q = %#v (present=%v), want JSON null", nullField, val, ok)
		}
	}
}

func TestArchMetricsGitContractChurnAnchorResolutionModes(t *testing.T) {
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	t.Run("empty_repo_unborn_head", func(t *testing.T) {
		r := newSyntheticGitRepo(t)
		gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since: t0,
			Until: t0.Add(24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("empty repo: %v", err)
		}
		if gw.ShippedAnchorSource != ShippedAnchorSourceEmptyRepo || gw.ShippedAnchorSHA != "" || gw.CommitsAnalyzed != 0 {
			t.Fatalf("unexpected empty repo anchor: %+v", gw)
		}
	})

	t.Run("empty_repo_no_commit_before_since", func(t *testing.T) {
		r := newSyntheticGitRepo(t)
		r.writeFile("cli/ops_new.go", `package cli
func init() { registerOperation(operation[Req, Res]("tax", "first-op", "First.", "read")) }
`)
		r.commitAt(t0.Add(12*time.Hour), "initial commit inside window", "", "")

		gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since: t0,
			Until: t0.Add(24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("no commit before since: %v", err)
		}
		if gw.ShippedAnchorSource != ShippedAnchorSourceEmptyRepo || gw.ShippedAnchorSHA != "" {
			t.Fatalf("got source=%q sha=%q, want empty_repo", gw.ShippedAnchorSource, gw.ShippedAnchorSHA)
		}
		if gw.AdditiveOpsCount != 1 || gw.ModifiedShippedOpsCount != 0 {
			t.Fatalf("unexpected counts: %+v", gw)
		}
	})

	t.Run("window_start_parent_without_release_tags", func(t *testing.T) {
		r := newSyntheticGitRepo(t)
		r.writeFile("cli/ops_base.go", `package cli
func init() { registerOperation(operation[Req, Res]("budget", "base-op", "Base.", "read")) }
`)
		preSHA := r.commitAt(t0.Add(-24*time.Hour), "pre-window baseline", "", "")
		// Non-release tag must NOT trigger latest_release_tag_before_since.
		r.tagAt(t0.Add(-24*time.Hour), "checkpoint-1", false)

		r.writeFile("cli/ops_extra.go", `package cli
func init() { registerOperation(operation[Req, Res]("budget", "extra-op", "Extra.", "read")) }
`)
		r.commitAt(t0.Add(12*time.Hour), "in-window commit", "", "")

		gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since: t0,
			Until: t0.Add(24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("window_start_parent: %v", err)
		}
		if gw.ShippedAnchorSource != ShippedAnchorSourceWindowStartParent || gw.ShippedAnchorSHA != preSHA || gw.ShippedAnchorRef != "" {
			t.Fatalf("got (%q, %q, %q), want (window_start_parent, %q, \"\")", gw.ShippedAnchorSource, gw.ShippedAnchorSHA, gw.ShippedAnchorRef, preSHA)
		}
		if _, ok := gw.ShippedOps["base-op"]; !ok {
			t.Fatalf("expected base-op in shipped_ops, got %+v", gw.ShippedOps)
		}
		if gw.AdditiveOpsCount != 1 {
			t.Fatalf("additive_ops_count = %d, want 1", gw.AdditiveOpsCount)
		}
	})

	t.Run("latest_release_tag_before_since_ignores_future_tags", func(t *testing.T) {
		r := newSyntheticGitRepo(t)
		r.writeFile("cli/ops_v1.go", `package cli
func init() { registerOperation(operation[Req, Res]("budget", "op-v1", "v1.", "read")) }
`)
		r.commitAt(t0.Add(-72*time.Hour), "v0.1.0", "", "")
		r.tagAt(t0.Add(-72*time.Hour), "v0.1.0", false)

		r.writeFile("cli/ops_v2.go", `package cli
func init() { registerOperation(operation[Req, Res]("budget", "op-v2", "v2.", "read")) }
`)
		shaV2 := r.commitAt(t0.Add(-24*time.Hour), "v0.2.0", "", "")
		r.tagAt(t0.Add(-24*time.Hour), "v0.2.0", true)

		r.writeFile("cli/ops_v3.go", `package cli
func init() { registerOperation(operation[Req, Res]("budget", "op-v3", "v3.", "read")) }
`)
		r.commitAt(t0.Add(24*time.Hour), "v0.3.0 after since", "", "")
		r.tagAt(t0.Add(24*time.Hour), "v0.3.0", true)

		gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since: t0,
			Until: t0.Add(48 * time.Hour),
		})
		if err != nil {
			t.Fatalf("latest_release_tag_before_since: %v", err)
		}
		if gw.ShippedAnchorSource != ShippedAnchorSourceLatestReleaseTagBeforeSince || gw.ShippedAnchorRef != "v0.2.0" || gw.ShippedAnchorSHA != shaV2 {
			t.Fatalf("got (%q, %q, %q), want (latest_release_tag_before_since, v0.2.0, %q)", gw.ShippedAnchorSource, gw.ShippedAnchorRef, gw.ShippedAnchorSHA, shaV2)
		}
	})

	t.Run("explicit_ref_and_fail_closed_validation", func(t *testing.T) {
		r := newSyntheticGitRepo(t)
		r.writeFile("cli/ops_v1.go", `package cli
func init() { registerOperation(operation[Req, Res]("budget", "op-v1", "v1.", "read")) }
`)
		sha1 := r.commitAt(t0.Add(-48*time.Hour), "c1", "", "")
		r.tagAt(t0.Add(-48*time.Hour), "v0.1.0", false)

		r.writeFile("cli/ops_v2.go", `package cli
func init() { registerOperation(operation[Req, Res]("budget", "op-v2", "v2.", "read")) }
`)
		r.commitAt(t0.Add(-24*time.Hour), "c2", "", "")
		r.tagAt(t0.Add(-24*time.Hour), "v0.2.0", false)

		gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since:            t0,
			Until:            t0.Add(24 * time.Hour),
			ShippedAnchorRef: "v0.1.0",
		})
		if err != nil {
			t.Fatalf("explicit_ref: %v", err)
		}
		if gw.ShippedAnchorSource != ShippedAnchorSourceExplicitRef || gw.ShippedAnchorRef != "v0.1.0" || gw.ShippedAnchorSHA != sha1 {
			t.Fatalf("got (%q, %q, %q), want (explicit_ref, v0.1.0, %q)", gw.ShippedAnchorSource, gw.ShippedAnchorRef, gw.ShippedAnchorSHA, sha1)
		}

		// Invalid explicit ref must fail closed.
		if _, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since:            t0,
			Until:            t0.Add(24 * time.Hour),
			ShippedAnchorRef: "refs/tags/does-not-exist",
		}); err == nil {
			t.Fatalf("expected error for invalid ShippedAnchorRef")
		}

		// Leading-dash ref must fail closed.
		if _, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since:            t0,
			Until:            t0.Add(24 * time.Hour),
			ShippedAnchorRef: "--all",
		}); err == nil {
			t.Fatalf("expected error for leading-dash ShippedAnchorRef")
		}

		// Out-of-range MaxCommits must fail closed.
		for _, badMax := range []int{-1, MaxGitContractMaxCommits + 1} {
			if _, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
				Since:      t0,
				Until:      t0.Add(24 * time.Hour),
				MaxCommits: badMax,
			}); err == nil {
				t.Fatalf("expected error for MaxCommits=%d", badMax)
			}
		}

		// Inverted window must fail closed.
		if _, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
			Since: t0,
			Until: t0,
		}); err == nil {
			t.Fatalf("expected error for Since == Until")
		}
	})
}

func TestArchMetricsGitContractChurnRenameMoveCRLFAndADRs(t *testing.T) {
	r := newSyntheticGitRepo(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	r.writeFile("cli/ops_a.go", `package cli

func init() {
	registerOperation(operation[planning.ReqA, planning.VersionedEnvelope[planning.ResA]]("budget", "op-a", "Desc A.", "read"))
}
`)
	r.writeFile("internal/storage/010.sql", "CREATE TABLE t1 (id TEXT);\n")
	r.writeFile("docs/adr/0001-initial.md", "# ADR-0001\n\nInitial text.\n")
	r.commitAt(t0, "baseline", "", "")
	r.tagAt(t0, "v1.0.0", false)

	// 1. git mv cli/ops_a.go cli/ops_b.go -> 0 churn, rename_only_ops_moves_count = 1
	r.git("mv", "cli/ops_a.go", "cli/ops_b.go")
	r.commitAt(t0.Add(1*time.Hour), "refactor: git mv ops_a.go to ops_b.go", "", "")

	// 2. Edit description, comments, formatting only -> 0 churn, 0 rename moves
	r.writeFile("cli/ops_b.go", `package cli

// Added doc comment.
func init() {
	registerOperation(
		operation[planning.ReqA, planning.VersionedEnvelope[planning.ResA]](
			"budget",
			"op-a",
			"Updated description prose only.",
			"read",
		),
	)
}
`)
	r.commitAt(t0.Add(2*time.Hour), "docs: polish description", "", "")

	// 3. CRLF-only change to shipped 010.sql -> LF-normalized SHA-256 identical -> 0 migration rework
	r.writeFile("internal/storage/010.sql", "CREATE TABLE t1 (id TEXT);\r\n")
	r.commitAt(t0.Add(3*time.Hour), "chore: CRLF line ending", "", "")

	// 4. Revise shipped ADR-0001 -> counts in adr_revisions_count, NOT in contract_churn_ratio numerator
	r.writeFile("docs/adr/0001-initial.md", "# ADR-0001\n\nAmended text.\n")
	r.commitAt(t0.Add(4*time.Hour), "docs: revise ADR-0001", "", "")

	until := t0.Add(10 * time.Hour)
	gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
		Since: t0,
		Until: until,
	})
	if err != nil {
		t.Fatalf("CollectGitContractWindow: %v", err)
	}
	if gw.AdditiveOpsCount != 0 || gw.ModifiedShippedOpsCount != 0 || gw.DeprecatedOpsAddedCount != 0 || gw.MigrationReworkCommitsCount != 0 {
		t.Fatalf("expected 0 churn counts, got %+v", gw)
	}
	if gw.RenameOnlyOpsMovesCount != 1 {
		t.Fatalf("rename_only_ops_moves_count = %d, want 1", gw.RenameOnlyOpsMovesCount)
	}
	if gw.ADRRevisionsCount != 1 {
		t.Fatalf("adr_revisions_count = %d, want 1", gw.ADRRevisionsCount)
	}

	// Verify ADR revision is excluded from contract_churn_ratio numerator -> denom == 0 => ratio nil.
	snap := makeCompleteArchMetricsSnapshot(t0, until)
	rep, err := EvaluateArchMetrics(snap, ArchMetricsOptions{
		Since:             t0,
		Until:             until,
		GitContractWindow: &gw,
	})
	if err != nil {
		t.Fatalf("EvaluateArchMetrics: %v", err)
	}
	pc := rep.Outcomes.PublicContractChurn
	if pc.ADRRevisionsCount == nil || *pc.ADRRevisionsCount != 1 {
		t.Fatalf("adr_revisions_count = %v, want 1", pc.ADRRevisionsCount)
	}
	if pc.ContractChurnRatio != nil {
		t.Fatalf("contract_churn_ratio = %v, want nil (ADR revisions excluded from churn numerator)", *pc.ContractChurnRatio)
	}
}

func TestArchMetricsGitContractChurnCustomPathsAndPrivacy(t *testing.T) {
	r := newSyntheticGitRepo(t)
	t0 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	r.writeFile("pkg/api/handlers_core.go", `package api
func init() {
	registerOperation(operation[CoreReq, CoreRes]("core", "get-ledger", "Get ledger.", "read"))
}
`)
	r.writeFile("db/migrations/V0001__init.sql", "CREATE TABLE ledgers (id TEXT);\n")
	r.writeFile("architecture/decisions/0001-core.md", "# ADR-0001\n")
	r.commitAt(t0, "baseline fork commit", "Alice Private", "alice-secret@private.corp")
	r.tagAt(t0, "v2.0.0", true)

	// In-window commit with sensitive author email, prose, and raw diff tokens.
	r.writeFile("pkg/api/handlers_extra.go", `package api
// SECRET_DIFF_PAYLOAD_DO_NOT_EMIT
func init() {
	registerOperation(operation[ExtraReq, ExtraRes]("core", "save-ledger", "Save ledger.", "write"))
}
`)
	r.writeFile("db/migrations/V0001__init.sql", "CREATE TABLE ledgers (id TEXT, SECRET_DIFF_COLUMN TEXT);\n")
	r.writeFile("architecture/decisions/0001-core.md", "# ADR-0001\nUpdated.\n")
	r.commitAt(t0.Add(2*time.Hour), "SECRET_COMMIT_PROSE_TOKEN: update custom fork", "Bob Private", "bob-secret@private.corp")

	gw, err := CollectGitContractWindow(r.dir, GitContractWindowOptions{
		Since:           t0,
		Until:           t0.Add(24 * time.Hour),
		OpsDir:          "pkg/api",
		OpsFilePattern:  "handlers_*.go",
		MigrationsDir:   "db/migrations",
		MigrationFileRe: `^V\d{4}__.*\.sql$`,
		ADRDir:          "architecture/decisions",
	})
	if err != nil {
		t.Fatalf("custom fork paths: %v", err)
	}
	if gw.AdditiveOpsCount != 1 || gw.MigrationReworkCommitsCount != 1 || gw.ADRRevisionsCount != 1 {
		t.Fatalf("unexpected custom fork counts: %+v", gw)
	}

	raw, err := json.Marshal(gw)
	if err != nil {
		t.Fatalf("marshal GitContractWindow: %v", err)
	}
	jsonStr := string(raw)
	for _, forbidden := range []string{
		"alice-secret@private.corp",
		"bob-secret@private.corp",
		"Alice Private",
		"Bob Private",
		"SECRET_COMMIT_PROSE_TOKEN",
		"SECRET_DIFF_PAYLOAD_DO_NOT_EMIT",
		"SECRET_DIFF_COLUMN",
	} {
		if strings.Contains(jsonStr, forbidden) {
			t.Fatalf("GitContractWindow JSON leaked forbidden token %q:\n%s", forbidden, jsonStr)
		}
	}
}

func TestArchMetricsGitContractChurnLiveRepoParity(t *testing.T) {
	repoRoot := filepath.Join("..", "..")
	headOut, err := runGitReadOnly(repoRoot, "show", "-s", "--format=%H%x09%ct", "HEAD")
	if err != nil {
		t.Skipf("live git repo unavailable: %v", err)
	}
	parts := strings.Split(strings.TrimSpace(string(headOut)), "\t")
	if len(parts) != 2 {
		t.Fatalf("unexpected git show output: %q", string(headOut))
	}
	// Use explicit_ref=HEAD over a 1-hour future window so the test is fast and
	// validates full live-repo AST snapshot parsing of all real cli/ops*.go files.
	now := time.Now().UTC().Add(24 * time.Hour)
	gw, err := CollectGitContractWindow(repoRoot, GitContractWindowOptions{
		Since:            now,
		Until:            now.Add(1 * time.Hour),
		MaxCommits:       50,
		ShippedAnchorRef: "HEAD",
	})
	if err != nil {
		t.Fatalf("CollectGitContractWindow on live repo: %v", err)
	}
	if gw.ShippedAnchorSource != ShippedAnchorSourceExplicitRef {
		t.Fatalf("anchor source = %q, want explicit_ref", gw.ShippedAnchorSource)
	}
	if len(gw.ShippedOps) < 200 {
		t.Fatalf("expected >= 200 live shipped ops parsed from cli/ops*.go, got %d", len(gw.ShippedOps))
	}
	sig, ok := gw.ShippedOps["get-data-source"]
	if !ok {
		t.Fatalf("expected get-data-source in live shipped_ops")
	}
	if sig.ResultType != "planning.VersionedEnvelope[planning.DataSource]" {
		t.Fatalf("get-data-source ResultType = %q, want planning.VersionedEnvelope[planning.DataSource]", sig.ResultType)
	}
	depSig, ok := gw.ShippedOps["budget-records"]
	if !ok || !depSig.Deprecated || depSig.Replacement != "list-budget-records" {
		t.Fatalf("unexpected live deprecated op signature for budget-records: %+v (ok=%v)", depSig, ok)
	}
	if len(gw.ShippedMigrations) < 20 {
		t.Fatalf("expected >= 20 live shipped migrations, got %d", len(gw.ShippedMigrations))
	}
}
