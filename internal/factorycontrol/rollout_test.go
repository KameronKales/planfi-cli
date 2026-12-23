package factorycontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func makeStorageRoot(t *testing.T, filenames ...string) string {
	t.Helper()
	root := t.TempDir()
	storageDir := filepath.Join(root, "internal", "storage")
	if err := os.MkdirAll(storageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range filenames {
		if err := os.WriteFile(filepath.Join(storageDir, name), []byte("-- migration\n"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestDiscoverHighestStorageMigration(t *testing.T) {
	// (a) Live repo root (internal/storage/001.sql..023.sql+).
	repoRoot := filepath.Join("..", "..")
	gotRepo, err := DiscoverHighestStorageMigration(repoRoot)
	if err != nil {
		t.Fatalf("DiscoverHighestStorageMigration(repoRoot) failed: %v", err)
	}
	if gotRepo < 23 {
		t.Fatalf("DiscoverHighestStorageMigration(repoRoot) = %d, want >= 23", gotRepo)
	}

	// (b) Temp dir with numbered migrations + non-migration files.
	tmpRoot := makeStorageRoot(t, "001.sql", "010.sql", "025.sql", "README.md", "notes.sql")
	gotTmp, err := DiscoverHighestStorageMigration(tmpRoot)
	if err != nil {
		t.Fatalf("DiscoverHighestStorageMigration(tmpRoot) failed: %v", err)
	}
	if gotTmp != 25 {
		t.Fatalf("DiscoverHighestStorageMigration(tmpRoot) = %d, want 25", gotTmp)
	}

	// (c) Missing internal/storage directory returns (0, nil).
	emptyRoot := t.TempDir()
	gotEmpty, err := DiscoverHighestStorageMigration(emptyRoot)
	if err != nil {
		t.Fatalf("DiscoverHighestStorageMigration(emptyRoot) failed: %v", err)
	}
	if gotEmpty != 0 {
		t.Fatalf("DiscoverHighestStorageMigration(emptyRoot) = %d, want 0", gotEmpty)
	}
}

func TestRolloutAuditDeclaredVsHeuristicMigrations(t *testing.T) {
	root := makeStorageRoot(t, "001.sql", "022.sql", "023.sql")
	t0 := time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

	// (a) Slice declaring occupied 022.sql -> blocking declared conflict, PreserveAllowed: false.
	sliceOccupied := Issue{
		Number: 984,
		Title:  "Private business K-1 storage migration",
		Body:   "Add schema migration.\n<!-- planfi-migration-target: {\"file\":\"022.sql\"} -->\n",
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready"},
		Slice:  &SliceMeta{ParentCapability: 942, SliceKey: "cap-942:storage"},
	}

	// (b) Same slice after trusted OWNER comment retargets to 024.sql -> conflict cleared.
	sliceRetargeted := sliceOccupied
	sliceRetargeted.Number = 985
	sliceRetargeted.Comments = []Comment{
		{
			ID:                10,
			Author:            "maintainer",
			AuthorAssociation: "OWNER",
			Body:              "Retargeting after 023.sql landed:\n<!-- planfi-migration-target: {\"file\":\"024.sql\"} -->",
			CreatedAt:         t0,
		},
	}

	// (c) Untrusted comments (NONE, CONTRIBUTOR, "") cannot forge 024.sql over 022.sql
	// or poison a clean 024.sql declaration with 022.sql / malformed JSON.
	sliceUntrustedForgeClear := sliceOccupied
	sliceUntrustedForgeClear.Number = 986
	sliceUntrustedForgeClear.Comments = []Comment{
		{ID: 1, Author: "rando1", AuthorAssociation: "NONE", Body: `<!-- planfi-migration-target: {"file":"024.sql"} -->`, CreatedAt: t0},
		{ID: 2, Author: "rando2", AuthorAssociation: "CONTRIBUTOR", Body: `<!-- planfi-migration-target: {"file":"025.sql"} -->`, CreatedAt: t0.Add(time.Minute)},
		{ID: 3, Author: "rando3", AuthorAssociation: "", Body: `<!-- planfi-migration-target: {"file":"026.sql"} -->`, CreatedAt: t0.Add(2 * time.Minute)},
	}

	sliceUntrustedPoison := Issue{
		Number: 987,
		Title:  "Clean 024.sql migration with untrusted poison comments",
		Body:   `<!-- planfi-migration-target: {"file":"024.sql"} -->`,
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready"},
		Comments: []Comment{
			{ID: 1, Author: "attacker1", AuthorAssociation: "NONE", Body: `<!-- planfi-migration-target: {"file":"022.sql"} -->`, CreatedAt: t0},
			{ID: 2, Author: "attacker2", AuthorAssociation: "", Body: `<!-- planfi-migration-target: {bad json -->`, CreatedAt: t0.Add(time.Minute)},
		},
	}

	// (d) Contradictory file/version declaration -> invalid_migration_target (blocking).
	sliceInvalidDecl := Issue{
		Number: 988,
		Title:  "Contradictory migration marker",
		Body:   `<!-- planfi-migration-target: {"file":"024.sql","version":22} -->`,
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready"},
	}

	// (e) Legacy prose-only slice mentioning 022.sql without a marker -> heuristic, non-blocking, PreserveAllowed: true.
	sliceHeuristic := Issue{
		Number: 1011,
		Title:  "C11 storage migration (022.sql)",
		Body:   "Add internal/storage/022.sql for C11.",
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready"},
		Slice:  &SliceMeta{ParentCapability: 937, SliceKey: "cap-937:storage"},
	}

	// (f) Slice mentioning 022.sql ONLY under ## Out of Scope -> zero conflicts.
	sliceOutOfScope := Issue{
		Number: 1013,
		Title:  "Clean reporting slice",
		Body:   "Implement report formatter.\n\n## Out of Scope\nDo not touch 022.sql or 023.sql.\n",
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready"},
	}

	// (g) Clean approved slice + untouched needs-human issue.
	sliceClean := Issue{
		Number: 1002,
		Title:  "Clean approved A2 slice",
		Body:   "No storage changes.",
		State:  "open",
		Labels: []string{LabelTypeSlice, "stage:ready"},
		Slice:  &SliceMeta{ParentCapability: 929, SliceKey: "cap-929:a2"},
	}
	pausedNeedsHuman := Issue{
		Number: 502,
		Title:  "Paused TLH issue mentioning 022.sql",
		Body:   `<!-- planfi-migration-target: {"file":"022.sql"} -->`,
		State:  "open",
		Labels: []string{"needs-human"},
	}

	// Direct ResolveMigrationTarget unit checks.
	if ver, found, err := ResolveMigrationTarget(sliceOccupied); err != nil || !found || ver != 22 {
		t.Fatalf("ResolveMigrationTarget(984) = (%d, %v, %v), want (22, true, nil)", ver, found, err)
	}
	if ver, found, err := ResolveMigrationTarget(sliceRetargeted); err != nil || !found || ver != 24 {
		t.Fatalf("ResolveMigrationTarget(985) = (%d, %v, %v), want (24, true, nil)", ver, found, err)
	}
	if ver, found, err := ResolveMigrationTarget(sliceUntrustedForgeClear); err != nil || !found || ver != 22 {
		t.Fatalf("ResolveMigrationTarget(986) = (%d, %v, %v), want (22, true, nil)", ver, found, err)
	}
	if ver, found, err := ResolveMigrationTarget(sliceUntrustedPoison); err != nil || !found || ver != 24 {
		t.Fatalf("ResolveMigrationTarget(987) = (%d, %v, %v), want (24, true, nil)", ver, found, err)
	}
	if _, found, err := ResolveMigrationTarget(sliceInvalidDecl); !found || err == nil {
		t.Fatalf("ResolveMigrationTarget(988) expected found=true with error, got found=%v err=%v", found, err)
	}
	if _, found, err := ResolveMigrationTarget(sliceHeuristic); found || err != nil {
		t.Fatalf("ResolveMigrationTarget(1011) expected (0, false, nil), got found=%v err=%v", found, err)
	}

	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []Issue{
			sliceOccupied,
			sliceRetargeted,
			sliceUntrustedForgeClear,
			sliceUntrustedPoison,
			sliceInvalidDecl,
			sliceHeuristic,
			sliceOutOfScope,
			sliceClean,
			pausedNeedsHuman,
		},
	}

	report, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{RootDir: root})
	if err != nil {
		t.Fatalf("AuditArchitectureGateRollout failed: %v", err)
	}
	if report.HighestStorageMigration != 23 || report.NextFreeStorageMigration != 24 {
		t.Fatalf("migrations = (%d, %d), want (23, 24)", report.HighestStorageMigration, report.NextFreeStorageMigration)
	}

	inFlightByNum := make(map[int]InFlightSliceEntry, len(report.InFlightWork))
	for _, s := range report.InFlightWork {
		inFlightByNum[s.Number] = s
	}
	conflictsByIssue := make(map[int][]RolloutConflict)
	for _, c := range report.ConcreteConflicts {
		conflictsByIssue[c.Issue] = append(conflictsByIssue[c.Issue], c)
	}

	// (a) #984: declared occupied_storage_migration, blocking=true, PreserveAllowed=false.
	if s := inFlightByNum[984]; s.PreserveAllowed || s.DeclaredMigration != 22 {
		t.Fatalf("#984 in-flight = %+v, want PreserveAllowed=false DeclaredMigration=22", s)
	}
	if cs := conflictsByIssue[984]; len(cs) != 1 || cs[0].Code != RolloutConflictOccupiedMigration || cs[0].Confidence != RolloutConfidenceDeclared || !cs[0].Blocking || cs[0].TargetMigration != 22 {
		t.Fatalf("#984 conflicts = %+v, want single blocking declared occupied_storage_migration", cs)
	}

	// (b) #985: retargeted to 024.sql -> cleared, PreserveAllowed=true.
	if s := inFlightByNum[985]; !s.PreserveAllowed || s.DeclaredMigration != 24 || len(conflictsByIssue[985]) != 0 {
		t.Fatalf("#985 in-flight=%+v conflicts=%+v, want PreserveAllowed=true DeclaredMigration=24 zero conflicts", s, conflictsByIssue[985])
	}

	// (c) #986 stays blocked (untrusted cannot clear), #987 stays clean (untrusted cannot poison).
	if s := inFlightByNum[986]; s.PreserveAllowed || len(conflictsByIssue[986]) != 1 || !conflictsByIssue[986][0].Blocking {
		t.Fatalf("#986 untrusted forge should be ignored: in-flight=%+v conflicts=%+v", s, conflictsByIssue[986])
	}
	if s := inFlightByNum[987]; !s.PreserveAllowed || s.DeclaredMigration != 24 || len(conflictsByIssue[987]) != 0 {
		t.Fatalf("#987 untrusted poison should be ignored: in-flight=%+v conflicts=%+v", s, conflictsByIssue[987])
	}

	// (d) #988: invalid_migration_target, declared, blocking=true, PreserveAllowed=false.
	if s := inFlightByNum[988]; s.PreserveAllowed {
		t.Fatalf("#988 expected PreserveAllowed=false, got %+v", s)
	}
	if cs := conflictsByIssue[988]; len(cs) != 1 || cs[0].Code != RolloutConflictInvalidMigration || cs[0].Confidence != RolloutConfidenceDeclared || !cs[0].Blocking {
		t.Fatalf("#988 conflicts = %+v, want blocking declared invalid_migration_target", cs)
	}

	// (e) #1011: heuristic occupied_storage_migration, blocking=false, PreserveAllowed=true.
	if s := inFlightByNum[1011]; !s.PreserveAllowed || s.DeclaredMigration != 0 {
		t.Fatalf("#1011 in-flight = %+v, want PreserveAllowed=true DeclaredMigration=0", s)
	}
	if cs := conflictsByIssue[1011]; len(cs) != 1 || cs[0].Code != RolloutConflictOccupiedMigration || cs[0].Confidence != RolloutConfidenceHeuristic || cs[0].Blocking {
		t.Fatalf("#1011 conflicts = %+v, want non-blocking heuristic occupied_storage_migration", cs)
	}

	// (f) & (g) #1013 and #1002 have zero conflicts and PreserveAllowed=true; #502 is untouched.
	for _, num := range []int{1002, 1013} {
		if s := inFlightByNum[num]; !s.PreserveAllowed || len(conflictsByIssue[num]) != 0 {
			t.Fatalf("#%d expected clean PreserveAllowed=true, got in-flight=%+v conflicts=%+v", num, s, conflictsByIssue[num])
		}
	}
	if _, exists := inFlightByNum[502]; exists || len(conflictsByIssue[502]) != 0 {
		t.Fatalf("#502 needs-human should be untouched and excluded from conflicts")
	}

	if report.Summary.BlockingConflictsCount != 3 || report.Summary.HeuristicConflictsCount != 1 {
		t.Fatalf("summary conflicts = (blocking=%d, heuristic=%d), want (3, 1)", report.Summary.BlockingConflictsCount, report.Summary.HeuristicConflictsCount)
	}
	if report.Summary.InFlightSlicesCount != 8 || report.Summary.PreservedSlicesCount != 5 {
		t.Fatalf("summary slices = (in_flight=%d, preserved=%d), want (8, 5)", report.Summary.InFlightSlicesCount, report.Summary.PreservedSlicesCount)
	}
}

func TestRolloutAuditPolicyDrivenCallers(t *testing.T) {
	root := makeStorageRoot(t, "023.sql")
	checklistRel := filepath.Join("docs", "custom-checklist.md")
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, checklistRel), []byte("# Redesign Checklist\n- #930 needs review\n- #938 needs review\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []Issue{
			{Number: 1032, Title: "Prereq 1032", State: "closed"},
			{Number: 1033, Title: "Prereq 1033", State: "closed"},
			{Number: 2001, Title: "Future prereq 2001", State: "open", Labels: []string{"stage:ready"}},
			{Number: 1040, Title: "Replace preC11OverallDigest ladder", Body: "Replace preC11OverallDigest with householdStateDomains.", State: "open", Labels: []string{LabelTypeSlice, "stage:ready"}},
			{Number: 1012, Title: "C11 state parity", Body: "Extend preC11OverallDigest and LegacyTaxTableV1.", State: "open", Labels: []string{LabelTypeSlice, "stage:ready"}},
			{Number: 930, Title: "A3 capability", State: "open", Labels: []string{LabelTypeCapability, "stage:spec", "risk:high"}},
			{Number: 938, Title: "A5 capability", State: "open", Labels: []string{LabelTypeCapability, "stage:spec", "risk:high"}},
			{Number: 819, Title: "V1 capability", State: "open", Labels: []string{LabelTypeCapability, "stage:spec", "risk:standard"}},
		},
	}

	// Caller (a): C8-style policy with blocking literal rule + exclude [1040] + checklist doc.
	c8Report, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{
		RootDir: root,
		Policy: RolloutPolicy{
			SelfIssue:          1038,
			Phase0PrereqIssues: []int{1032, 1033},
			ChecklistDocPath:   checklistRel,
			ConflictRules: []ConflictRule{
				{
					Code:              "superseded_contract_pattern",
					Pattern:           "preC11OverallDigest",
					ExcludeIssues:     []int{1040},
					RecommendedAction: "align_canonical_descriptors",
					Disposition:       "Use householdStateDomains descriptor table",
					Blocking:          true,
				},
			},
			Attestations: RolloutAttestations{ControllerFlagsDeployed: true},
		},
	})
	if err != nil {
		t.Fatalf("caller (a) failed: %v", err)
	}
	if c8Report.Schema != RolloutAuditSchemaVersion {
		t.Fatalf("schema = %q, want %q", c8Report.Schema, RolloutAuditSchemaVersion)
	}
	if c8Report.ChecklistSource != "docs/custom-checklist.md" {
		t.Fatalf("checklist_source = %q, want docs/custom-checklist.md", c8Report.ChecklistSource)
	}
	if len(c8Report.ConcreteConflicts) != 1 || c8Report.ConcreteConflicts[0].Issue != 1012 || !c8Report.ConcreteConflicts[0].Blocking || c8Report.ConcreteConflicts[0].Confidence != RolloutConfidenceDeclared {
		t.Fatalf("caller (a) conflicts = %+v, want only #1012 blocking (#1040 excluded)", c8Report.ConcreteConflicts)
	}
	qsByNum := map[int]QueuedSpecEntry{}
	for _, q := range c8Report.QueuedSpecs {
		qsByNum[q.Number] = q
	}
	if !qsByNum[930].ChecklistReferenced || !qsByNum[938].ChecklistReferenced || qsByNum[819].ChecklistReferenced {
		t.Fatalf("caller (a) checklist refs mismatch: 930=%v 938=%v 819=%v", qsByNum[930].ChecklistReferenced, qsByNum[938].ChecklistReferenced, qsByNum[819].ChecklistReferenced)
	}

	// Caller (b): Future rollout policy with custom prereqs and advisory (non-blocking) rule.
	futureReport, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{
		RootDir: root,
		Policy: RolloutPolicy{
			Phase0PrereqIssues: []int{2001},
			Phase2PrereqIssues: []int{2001},
			ConflictRules: []ConflictRule{
				{
					Code:              "legacy_tax_table",
					Pattern:           "legacytaxtablev1",
					CaseInsensitive:   true,
					RecommendedAction: "migrate_tax_rules_json",
					Blocking:          false,
				},
			},
			Attestations: RolloutAttestations{ControllerFlagsDeployed: true},
		},
	})
	if err != nil {
		t.Fatalf("caller (b) failed: %v", err)
	}
	if len(futureReport.ConcreteConflicts) != 1 || futureReport.ConcreteConflicts[0].Code != "legacy_tax_table" || futureReport.ConcreteConflicts[0].Blocking || futureReport.ConcreteConflicts[0].Confidence != RolloutConfidenceHeuristic {
		t.Fatalf("caller (b) conflicts = %+v, want single advisory legacy_tax_table conflict", futureReport.ConcreteConflicts)
	}
	if futureReport.PhaseReadiness[0].Ready {
		t.Fatalf("caller (b) phase0 should be blocked by open #2001, got %+v", futureReport.PhaseReadiness[0])
	}

	// Caller (c): Empty RolloutPolicy -> zero hardcoded prerequisites or contract conflicts.
	emptyReport, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{
		RootDir: root,
		Policy:  RolloutPolicy{},
	})
	if err != nil {
		t.Fatalf("caller (c) failed: %v", err)
	}
	if len(emptyReport.ConcreteConflicts) != 0 {
		t.Fatalf("caller (c) expected zero hardcoded conflicts, got %+v", emptyReport.ConcreteConflicts)
	}
	for _, q := range emptyReport.QueuedSpecs {
		if q.ChecklistReferenced {
			t.Fatalf("caller (c) expected no hardcoded checklist refs, got %+v", q)
		}
	}

	// Invalid ConflictRule rejection.
	invalidRules := []ConflictRule{
		{Code: "", Pattern: "foo", RecommendedAction: "act"},
		{Code: "c1", Pattern: "", RecommendedAction: "act"},
		{Code: "c1", Pattern: "foo", RecommendedAction: ""},
	}
	for i, bad := range invalidRules {
		_, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{
			RootDir: root,
			Policy:  RolloutPolicy{ConflictRules: []ConflictRule{bad}},
		})
		if !errors.Is(err, ErrInvalidRolloutPolicy) {
			t.Fatalf("invalid rule[%d] (%+v) expected ErrInvalidRolloutPolicy, got %v", i, bad, err)
		}
	}
}

func TestRolloutAuditEnrollmentAndMarkdownSafety(t *testing.T) {
	root := makeStorageRoot(t, "023.sql")
	secretComment := "UNTRUSTED_RAW_COMMENT_INJECTION_999"
	advTitle := "Adv | [evil](https://x) <script>alert(1)</script> `code`\nnextline"

	snap := Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []Issue{
			// (a) No labels from OWNER -> unenrolled, TrustedAuthor=true.
			{Number: 1, Title: "Owner draft", State: "open", Author: "owner-user", AuthorAssociation: "OWNER"},
			// (b) No labels from NONE and "" -> unenrolled, TrustedAuthor=false; COLLABORATOR -> true.
			{Number: 2, Title: "External NONE", State: "open", Author: "ext-none", AuthorAssociation: "NONE"},
			{Number: 3, Title: "External empty", State: "open", Author: "ext-empty", AuthorAssociation: ""},
			{Number: 4, Title: "Collaborator draft", State: "open", Author: "collab-user", AuthorAssociation: "COLLABORATOR"},
			// (c) Only mix:dx + risk:standard -> unenrolled.
			{Number: 5, Title: "Unstaged DX", State: "open", Author: "member-user", AuthorAssociation: "MEMBER", Labels: []string{"mix:dx", "risk:standard"}},
			// (d) Recognized enrollment labels -> NOT flagged as unenrolled.
			{Number: 6, Title: "Research item", State: "open", Labels: []string{"stage:research"}},
			{Number: 7, Title: "Arch review item", State: "open", Labels: []string{LabelStageArchReview}},
			{Number: 8, Title: "Paused item", State: "open", Labels: []string{"needs-human"}},
			{
				Number: 9,
				Title:  "Capability with arch exemption comment",
				State:  "open",
				Labels: []string{LabelTypeCapability, "stage:spec"},
				Comments: []Comment{
					{ID: 1, Author: "owner", AuthorAssociation: "OWNER", Body: `<!-- planfi-arch-exemption: {"issue":9,"reason":"legacy","approved_by":"owner"} -->`},
				},
			},
			// (e) Adversarial title + untrusted comment containing injection text.
			{
				Number:            10,
				Title:             advTitle,
				State:             "open",
				Author:            "bad|author<tag>",
				AuthorAssociation: "NONE",
				Comments: []Comment{
					{ID: 2, Author: "attacker", AuthorAssociation: "NONE", Body: secretComment},
				},
			},
		},
	}

	report, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{RootDir: root})
	if err != nil {
		t.Fatalf("AuditArchitectureGateRollout failed: %v", err)
	}

	unenrolled := make(map[int]UnenrolledIssueEntry, len(report.UnenrolledIssues))
	for _, u := range report.UnenrolledIssues {
		unenrolled[u.Number] = u
	}

	wantUnenrolled := map[int]bool{
		1:  true,  // OWNER -> trusted
		2:  false, // NONE -> untrusted
		3:  false, // "" -> untrusted (fail-closed)
		4:  true,  // COLLABORATOR -> trusted
		5:  true,  // MEMBER -> trusted
		10: false, // NONE -> untrusted
	}
	if len(unenrolled) != len(wantUnenrolled) {
		t.Fatalf("unenrolled count = %d, want %d (%+v)", len(unenrolled), len(wantUnenrolled), report.UnenrolledIssues)
	}
	for num, wantTrusted := range wantUnenrolled {
		u, ok := unenrolled[num]
		if !ok {
			t.Fatalf("expected issue #%d in UnenrolledIssues", num)
		}
		if u.TrustedAuthor != wantTrusted {
			t.Fatalf("issue #%d TrustedAuthor = %v, want %v", num, u.TrustedAuthor, wantTrusted)
		}
	}
	for _, enrolledNum := range []int{6, 7, 8, 9} {
		if _, found := unenrolled[enrolledNum]; found {
			t.Fatalf("enrolled issue #%d should not appear in UnenrolledIssues", enrolledNum)
		}
	}

	// Verify report JSON and Markdown contain zero raw comment text and zero planfi-arch-exemption parsing.
	rawJSON, err := json.Marshal(report)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(rawJSON, []byte(secretComment)) {
		t.Fatalf("report JSON leaked raw comment body")
	}
	if bytes.Contains(rawJSON, []byte("has_owner_exemption")) || bytes.Contains(rawJSON, []byte("planfi-arch-exemption")) {
		t.Fatalf("report JSON must not parse or expose planfi-arch-exemption")
	}

	md := FormatRolloutAuditMarkdown(report)
	if strings.Contains(md, secretComment) {
		t.Fatalf("markdown leaked raw comment text:\n%s", md)
	}
	if strings.Contains(md, "<script>") || strings.Contains(md, "<tag>") || strings.Contains(md, "[evil](") {
		t.Fatalf("markdown failed to escape adversarial HTML/link tokens:\n%s", md)
	}
	if !strings.Contains(md, `\| \[evil\](https://x) &lt;script&gt;alert(1)&lt;/script&gt;`) {
		t.Fatalf("markdown missing expected escaped title:\n%s", md)
	}
	if strings.Contains(md, "\r") {
		t.Fatalf("markdown must be LF-only")
	}
}

func TestRolloutAuditPhaseReadinessDAG(t *testing.T) {
	root := makeStorageRoot(t, "023.sql")

	findPhase := func(t *testing.T, r RolloutAuditReport, name string) PhaseGateCheck {
		t.Helper()
		for _, p := range r.PhaseReadiness {
			if p.Phase == name {
				return p
			}
		}
		t.Fatalf("phase %q not found in %+v", name, r.PhaseReadiness)
		return PhaseGateCheck{}
	}

	// (a) SelfIssue=1038 listed in Phase0/Phase2 prereqs while #1038 is open -> excluded, never blocks itself.
	snapA := Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []Issue{
			{Number: 1032, Title: "Prereq 1032", State: "closed"},
			{Number: 1033, Title: "Prereq 1033", State: "closed"},
			{Number: 1038, Title: "Rollout audit (self)", State: "open", Labels: []string{"stage:ready", "priority:p0"}},
		},
	}
	repA, err := AuditArchitectureGateRollout(snapA, RolloutAuditOptions{
		RootDir: root,
		Policy: RolloutPolicy{
			SelfIssue:          1038,
			Phase0PrereqIssues: []int{1032, 1033, 1038},
			Phase2PrereqIssues: []int{1032, 1033, 1038},
			Attestations:       RolloutAttestations{ControllerFlagsDeployed: true, ShadowSoakVerified: true},
		},
	})
	if err != nil {
		t.Fatalf("state (a) failed: %v", err)
	}
	for _, p := range repA.PhaseReadiness {
		if !p.Ready {
			t.Fatalf("state (a) phase %s should be ready (SelfIssue excluded), got %+v", p.Phase, p)
		}
	}

	// (b) Phase0PrereqIssues closed, ControllerFlagsDeployed=false -> phase0 & phase1 & phase2 all not ready.
	repB, err := AuditArchitectureGateRollout(snapA, RolloutAuditOptions{
		RootDir: root,
		Policy: RolloutPolicy{
			SelfIssue:          1038,
			Phase0PrereqIssues: []int{1032, 1033},
			Phase2PrereqIssues: []int{1032, 1033},
			Attestations:       RolloutAttestations{ControllerFlagsDeployed: false},
		},
	})
	if err != nil {
		t.Fatalf("state (b) failed: %v", err)
	}
	if findPhase(t, repB, "phase0_prereqs").Ready || findPhase(t, repB, "phase1_hold_shadow").Ready || findPhase(t, repB, "phase2_enforce").Ready {
		t.Fatalf("state (b) all phases should be false when ControllerFlagsDeployed=false: %+v", repB.PhaseReadiness)
	}

	// (c) Phase0PrereqIssues closed + ControllerFlagsDeployed=true + BlockingConflictsCount==0
	// + open P0 (#1035) + heuristic hint present -> phase0=true, phase1=true (HumanSignOff=true), phase2=false.
	snapC := Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []Issue{
			{Number: 1032, Title: "Prereq 1032", State: "closed"},
			{Number: 1033, Title: "Prereq 1033", State: "closed"},
			{Number: 1035, Title: "Open P0 #1035", State: "open", Labels: []string{"stage:ready", "priority:p0"}},
			{Number: 1011, Title: "Heuristic prose slice", Body: "Mentions 022.sql in prose only.", State: "open", Labels: []string{LabelTypeSlice, "stage:ready"}},
		},
	}
	repC, err := AuditArchitectureGateRollout(snapC, RolloutAuditOptions{
		RootDir: root,
		Policy: RolloutPolicy{
			SelfIssue:          1038,
			Phase0PrereqIssues: []int{1032, 1033},
			Phase2PrereqIssues: []int{1032, 1033, 1035},
			Attestations:       RolloutAttestations{ControllerFlagsDeployed: true},
		},
	})
	if err != nil {
		t.Fatalf("state (c) failed: %v", err)
	}
	if repC.Summary.HeuristicConflictsCount != 1 || repC.Summary.BlockingConflictsCount != 0 {
		t.Fatalf("state (c) expected 1 heuristic / 0 blocking conflicts, got %+v", repC.Summary)
	}
	p0C := findPhase(t, repC, "phase0_prereqs")
	p1C := findPhase(t, repC, "phase1_hold_shadow")
	p2C := findPhase(t, repC, "phase2_enforce")
	if !p0C.Ready || p0C.RequiresHumanSignOff {
		t.Fatalf("state (c) phase0 = %+v, want Ready=true RequiresHumanSignOff=false", p0C)
	}
	if !p1C.Ready || !p1C.RequiresHumanSignOff {
		t.Fatalf("state (c) phase1 = %+v, want Ready=true RequiresHumanSignOff=true (heuristic must not block)", p1C)
	}
	if p2C.Ready || !p2C.RequiresHumanSignOff {
		t.Fatalf("state (c) phase2 = %+v, want Ready=false RequiresHumanSignOff=true", p2C)
	}

	// (d) Same with zero open priority:p0 issues -> emits non-P0 gate-lifted warning note.
	snapD := Snapshot{
		Repository: "synthetic/planfi-cli",
		Issues: []Issue{
			{Number: 1032, Title: "Prereq 1032", State: "closed"},
			{Number: 1033, Title: "Prereq 1033", State: "closed"},
			{Number: 1035, Title: "Closed #1035", State: "closed"},
		},
	}
	repD, err := AuditArchitectureGateRollout(snapD, RolloutAuditOptions{
		RootDir: root,
		Policy: RolloutPolicy{
			Phase0PrereqIssues: []int{1032, 1033},
			Phase2PrereqIssues: []int{1032, 1033, 1035},
			Attestations:       RolloutAttestations{ControllerFlagsDeployed: true, ShadowSoakVerified: false},
		},
	})
	if err != nil {
		t.Fatalf("state (d) failed: %v", err)
	}
	p1D := findPhase(t, repD, "phase1_hold_shadow")
	if !strings.Contains(strings.Join(p1D.Notes, "\n"), "no open priority:p0 issues remain; non-P0 gate has already lifted") {
		t.Fatalf("state (d) missing non-P0 gate-lifted warning note: %+v", p1D.Notes)
	}

	// (e) All Phase2PrereqIssues closed + ShadowSoakVerified=true -> all 3 phases Ready=true, DryRun=true.
	repE, err := AuditArchitectureGateRollout(snapD, RolloutAuditOptions{
		RootDir: root,
		Policy: RolloutPolicy{
			Phase0PrereqIssues: []int{1032, 1033},
			Phase2PrereqIssues: []int{1032, 1033, 1035},
			Attestations:       RolloutAttestations{ControllerFlagsDeployed: true, ShadowSoakVerified: true},
		},
	})
	if err != nil {
		t.Fatalf("state (e) failed: %v", err)
	}
	if !repE.DryRun {
		t.Fatal("expected DryRun=true")
	}
	for _, p := range repE.PhaseReadiness {
		if !p.Ready {
			t.Fatalf("state (e) phase %s expected Ready=true, got %+v", p.Phase, p)
		}
	}

	// Markdown output is byte-identical across repeated runs and LF-only without BOM.
	md1 := FormatRolloutAuditMarkdown(repC)
	md2 := FormatRolloutAuditMarkdown(repC)
	if md1 != md2 {
		t.Fatal("FormatRolloutAuditMarkdown is non-deterministic")
	}
	if strings.Contains(md1, "\r") || strings.HasPrefix(md1, "\xef\xbb\xbf") {
		t.Fatal("FormatRolloutAuditMarkdown must emit LF-only UTF-8 without BOM")
	}
}

func TestRolloutAuditRegressionFixes(t *testing.T) {
	root := makeStorageRoot(t, "022.sql", "023.sql")
	t0 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)

	t.Run("explicit_closed_state_required_for_prerequisites", func(t *testing.T) {
		for _, badState := range []string{"unknown", "OPEN", "", "draft"} {
			snap := Snapshot{
				Repository: "synthetic/planfi-cli",
				Issues: []Issue{
					{Number: 1032, Title: "Prereq with non-closed state", State: badState},
				},
			}
			rep, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{
				RootDir: root,
				Policy: RolloutPolicy{
					Phase0PrereqIssues: []int{1032},
					Phase2PrereqIssues: []int{1032},
					Attestations: RolloutAttestations{
						ControllerFlagsDeployed: true,
						ShadowSoakVerified:      true,
					},
				},
			})
			if err != nil {
				t.Fatalf("state=%q audit failed: %v", badState, err)
			}
			for _, p := range rep.PhaseReadiness {
				if p.Ready {
					t.Fatalf("state=%q expected phase %s Ready=false, got %+v", badState, p.Phase, p)
				}
			}
		}
	})

	t.Run("preserve_dependency_evaluator_blockers_for_closed_unmerged_dep", func(t *testing.T) {
		snap := Snapshot{
			Repository: "synthetic/planfi-cli",
			Issues: []Issue{
				{
					Number: 1,
					Title:  "Dependency closed as not_planned (no merged PR)",
					State:  "closed",
					Labels: []string{LabelTypeSlice},
					Slice:  &SliceMeta{ParentCapability: 900, SliceKey: "s1"},
				},
				{
					Number: 2,
					Title:  "Dependent slice",
					State:  "open",
					Labels: []string{LabelTypeSlice, "stage:ready"},
					Slice:  &SliceMeta{ParentCapability: 900, SliceKey: "s2", DependsOn: []int{1}},
				},
			},
		}
		_, _, capBlocked, _ := BuildCapabilityStatuses(snap, DefaultConfig())
		rep, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{RootDir: root})
		if err != nil {
			t.Fatalf("audit failed: %v", err)
		}
		if len(capBlocked[2]) != 1 || capBlocked[2][0] != 1 {
			t.Fatalf("expected BuildCapabilityStatuses blocked_by=[1], got %v", capBlocked[2])
		}
		if len(rep.InFlightWork) != 1 || len(rep.InFlightWork[0].BlockedBy) != 1 || rep.InFlightWork[0].BlockedBy[0] != 1 {
			t.Fatalf("expected rollout audit to preserve blocked_by=[1] from evaluator, got %+v", rep.InFlightWork)
		}
	})

	t.Run("architecture_route_parity_for_triggered_single_slice_spec", func(t *testing.T) {
		triggeredSingle := Issue{
			Number: 501,
			Title:  "Update ViewScope authorization boundary",
			State:  "open",
			Labels: []string{"stage:spec"},
			ScopeAssessment: &ScopeAssessment{
				SecurityBoundary: true,
				AffectedDomains:  []string{"planning"},
			},
		}
		routineSingle := Issue{
			Number: 502,
			Title:  "Clarify help message",
			State:  "open",
			Labels: []string{"stage:spec"},
			ScopeAssessment: &ScopeAssessment{
				AffectedDomains: []string{"cli"},
			},
		}
		exemptCap := Issue{
			Number: 503,
			Title:  "Grandfathered capability",
			State:  "open",
			Labels: []string{LabelTypeCapability, "stage:spec"},
			Comments: []Comment{
				{ID: 1, Author: "owner", AuthorAssociation: "OWNER", Body: `<!-- planfi-arch-exemption: {"issue":503,"reason":"grandfathered","approved_by":"owner"} -->`, CreatedAt: t0},
			},
		}
		snap := Snapshot{
			Repository: "synthetic/planfi-cli",
			Issues:     []Issue{triggeredSingle, routineSingle, exemptCap},
		}
		clsTriggered := ClassifyArchitectureGate(triggeredSingle, ArchGateContext{})
		if !clsTriggered.Required {
			t.Fatalf("expected ClassifyArchitectureGate to require review for #501, got %+v", clsTriggered)
		}
		rep, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{RootDir: root})
		if err != nil {
			t.Fatalf("audit failed: %v", err)
		}
		byNum := make(map[int]QueuedSpecEntry, len(rep.QueuedSpecs))
		for _, q := range rep.QueuedSpecs {
			byNum[q.Number] = q
		}
		if got := byNum[501].MigrationPath; got != "stage:spec -> stage:arch-review -> stage:ready" {
			t.Fatalf("#501 MigrationPath = %q, want %q", got, "stage:spec -> stage:arch-review -> stage:ready")
		}
		if byNum[501].IsCapability {
			t.Fatalf("#501 should remain single-slice (IsCapability=false)")
		}
		if got := byNum[502].MigrationPath; got != "stage:spec -> stage:ready" {
			t.Fatalf("#502 MigrationPath = %q, want %q", got, "stage:spec -> stage:ready")
		}
		if got := byNum[503].MigrationPath; got != "stage:spec -> stage:decompose" {
			t.Fatalf("#503 MigrationPath = %q, want %q (owner exemption handled by arch classifier)", got, "stage:spec -> stage:decompose")
		}
	})

	t.Run("migration_field_presence_and_zero_comment_text_leakage", func(t *testing.T) {
		secretSentence := "This ordinary comment sentence must never appear in report diagnostics."
		secretJSONToken := "SECRET_MALFORMED_JSON_SENTENCE_XYZ"

		invalidCases := []struct {
			num  int
			body string
			comm string
		}{
			{num: 601, body: `<!-- planfi-migration-target: {"file":"024.sql","version":0} -->`},
			{num: 602, body: `<!-- planfi-migration-target: {"file":"024.sql","version":-1} -->`},
			{num: 603, body: `<!-- planfi-migration-target: {"file":"024.sql","version":null} -->`},
			{num: 604, body: `<!-- planfi-migration-target: {"file":"","version":24} -->`},
			{num: 605, body: `<!-- planfi-migration-target: {"version":0} -->`},
			{num: 606, comm: `<!-- planfi-migration-target: {"file":"` + secretSentence + `"} -->`},
			{num: 607, comm: `<!-- planfi-migration-target: {` + secretJSONToken + `} -->`},
		}
		var issues []Issue
		for _, tc := range invalidCases {
			iss := Issue{
				Number: tc.num,
				Title:  "Migration validation case",
				Body:   tc.body,
				State:  "open",
				Labels: []string{LabelTypeSlice, "stage:ready"},
			}
			if tc.comm != "" {
				iss.Comments = []Comment{
					{ID: int64(tc.num), Author: "maintainer", AuthorAssociation: "OWNER", Body: tc.comm, CreatedAt: t0},
				}
			}
			issues = append(issues, iss)
		}
		// Also include a valid dual-field declaration {"file":"024.sql","version":24}.
		issues = append(issues, Issue{
			Number: 608,
			Title:  "Valid dual-field migration",
			Body:   `<!-- planfi-migration-target: {"file":"024.sql","version":24} -->`,
			State:  "open",
			Labels: []string{LabelTypeSlice, "stage:ready"},
		})

		rep, err := AuditArchitectureGateRollout(Snapshot{Repository: "synthetic/planfi-cli", Issues: issues}, RolloutAuditOptions{RootDir: root})
		if err != nil {
			t.Fatalf("audit failed: %v", err)
		}
		if rep.Summary.BlockingConflictsCount != len(invalidCases) {
			t.Fatalf("BlockingConflictsCount = %d, want %d (conflicts=%+v)", rep.Summary.BlockingConflictsCount, len(invalidCases), rep.ConcreteConflicts)
		}
		conflictsByIssue := make(map[int]RolloutConflict, len(rep.ConcreteConflicts))
		for _, c := range rep.ConcreteConflicts {
			conflictsByIssue[c.Issue] = c
		}
		for _, tc := range invalidCases {
			c, ok := conflictsByIssue[tc.num]
			if !ok {
				t.Fatalf("expected blocking invalid_migration_target for #%d", tc.num)
			}
			if c.Code != RolloutConflictInvalidMigration || !c.Blocking || c.Confidence != RolloutConfidenceDeclared {
				t.Fatalf("#%d conflict = %+v, want blocking declared invalid_migration_target", tc.num, c)
			}
		}
		if !strings.Contains(conflictsByIssue[606].Detail, `"file"`) || !strings.Contains(conflictsByIssue[606].Detail, "NNN.sql") {
			t.Fatalf("#606 detail should name bad field and expected format, got %q", conflictsByIssue[606].Detail)
		}
		if _, hasConflict := conflictsByIssue[608]; hasConflict {
			t.Fatalf("#608 valid dual-field migration should have zero conflicts")
		}

		// Serialized JSON and Markdown must NEVER leak raw comment text.
		rawJSON, err := json.Marshal(rep)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(rawJSON, []byte(secretSentence)) || bytes.Contains(rawJSON, []byte(secretJSONToken)) {
			t.Fatalf("serialized JSON leaked comment text:\n%s", string(rawJSON))
		}
		md := FormatRolloutAuditMarkdown(rep)
		if strings.Contains(md, secretSentence) || strings.Contains(md, secretJSONToken) {
			t.Fatalf("rendered Markdown leaked comment text:\n%s", md)
		}
	})

	t.Run("markdown_escapes_literal_backslashes_adjacent_to_delimiters", func(t *testing.T) {
		trickyTitle := `dir\|pipe \[link](https://x) \` + "`code`"
		rep, err := AuditArchitectureGateRollout(Snapshot{
			Repository: "synthetic/planfi-cli",
			Issues: []Issue{
				{
					Number:            701,
					Title:             trickyTitle,
					State:             "open",
					Author:            `user\|name`,
					AuthorAssociation: "NONE",
				},
			},
		}, RolloutAuditOptions{RootDir: root})
		if err != nil {
			t.Fatalf("audit failed: %v", err)
		}
		md := FormatRolloutAuditMarkdown(rep)
		wantCell := `dir\\\|pipe \\\[link\](https://x) \\\` + "`code\\`"
		if !strings.Contains(md, wantCell) {
			t.Fatalf("expected backslash-escaped cell %q in markdown:\n%s", wantCell, md)
		}
		// Verify the rendered table row for #701 still has exactly 6 columns (7 unescaped '|' delimiters).
		var rowLine string
		for _, line := range strings.Split(md, "\n") {
			if strings.HasPrefix(line, "| #701 |") {
				rowLine = line
				break
			}
		}
		if rowLine == "" {
			t.Fatalf("missing #701 table row in markdown:\n%s", md)
		}
		unescapedPipes := 0
		escaped := false
		for i := 0; i < len(rowLine); i++ {
			ch := rowLine[i]
			if escaped {
				escaped = false
				continue
			}
			if ch == '\\' {
				escaped = true
				continue
			}
			if ch == '|' {
				unescapedPipes++
			}
		}
		if unescapedPipes != 7 {
			t.Fatalf("expected 7 unescaped pipe delimiters (6 columns) in row %q, got %d", rowLine, unescapedPipes)
		}
	})
}
