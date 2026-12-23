package factorycontrol

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	// RolloutAuditSchemaVersion identifies the stable JSON schema for rollout audits.
	RolloutAuditSchemaVersion = "factory-rollout-audit/v1"

	// RolloutConflictOccupiedMigration indicates an issue targets a storage migration
	// number already occupied in internal/storage/.
	RolloutConflictOccupiedMigration = "occupied_storage_migration"

	// RolloutConflictInvalidMigration indicates a structured planfi-migration-target
	// marker is syntactically malformed or internally inconsistent.
	RolloutConflictInvalidMigration = "invalid_migration_target"

	// RolloutConfidenceDeclared marks conflicts derived from structured declarations
	// or explicit blocking policy rules.
	RolloutConfidenceDeclared = "declared"

	// RolloutConfidenceHeuristic marks advisory findings derived from prose scanning
	// or non-blocking policy rules.
	RolloutConfidenceHeuristic = "heuristic"
)

// ErrInvalidRolloutPolicy is returned when a caller-supplied RolloutPolicy fails validation.
var ErrInvalidRolloutPolicy = errors.New("invalid rollout policy")

var (
	storageMigrationFileRe  = regexp.MustCompile(`^([0-9]{3})\.sql$`)
	migrationTargetMarkerRe = regexp.MustCompile(`(?is)<!--\s*planfi-migration-target\s*:(.*?)-->`)
	migrationDeclFileRe     = regexp.MustCompile(`^([0-9]{1,3})\.sql$`)
	proseMigrationMentionRe = regexp.MustCompile(`\b0?([0-9]{2,3})\.sql\b`)

	recognizedEnrollmentLabels = []string{
		"stage:research",
		"stage:spec",
		LabelStageArchReview,
		LabelStageDecompose,
		"stage:ready",
		"stage:review",
		LabelStageVerify,
		"needs-human",
		"incident",
		LabelTypeCapability,
	}
)

// MigrationTargetDeclaration is the structured JSON payload inside a
// `<!-- planfi-migration-target: {...} -->` marker.
type MigrationTargetDeclaration struct {
	File    string `json:"file,omitempty"`    // e.g. "024.sql"
	Version int    `json:"version,omitempty"` // optional integer version, e.g. 24
}

// ConflictRule defines a caller-supplied literal-substring rollout conflict rule.
type ConflictRule struct {
	Code              string `json:"code"`
	Pattern           string `json:"pattern"` // literal substring (NOT regex/DSL)
	CaseInsensitive   bool   `json:"case_insensitive,omitempty"`
	ExcludeIssues     []int  `json:"exclude_issues,omitempty"`
	RecommendedAction string `json:"recommended_action"`
	Disposition       string `json:"disposition,omitempty"`
	Blocking          bool   `json:"blocking,omitempty"` // default false (advisory)
}

// RolloutAttestations holds explicit human/operator attestations about external
// control-plane rollout milestones that cannot be verified from a repo snapshot alone.
type RolloutAttestations struct {
	ControllerFlagsDeployed bool `json:"controller_flags_deployed,omitempty"`
	ShadowSoakVerified      bool `json:"shadow_soak_verified,omitempty"`
}

// RolloutPolicy supplies all rollout-specific policy data (prerequisites, literal
// conflict rules, optional checklist document path, and operator attestations) so
// the rollout auditor remains completely reusable across rollouts.
type RolloutPolicy struct {
	SelfIssue          int                 `json:"self_issue,omitempty"`
	Phase0PrereqIssues []int               `json:"phase0_prereq_issues,omitempty"`
	Phase2PrereqIssues []int               `json:"phase2_prereq_issues,omitempty"`
	ConflictRules      []ConflictRule      `json:"conflict_rules,omitempty"`
	ChecklistDocPath   string              `json:"checklist_doc_path,omitempty"`
	Attestations       RolloutAttestations `json:"attestations,omitempty"`
}

// RolloutAuditOptions configures AuditArchitectureGateRollout.
type RolloutAuditOptions struct {
	RootDir string        // Repository root for scanning internal/storage/NNN.sql (default ".")
	Policy  RolloutPolicy // Explicit rollout policy data (zero hardcoded rollout IDs)
}

// RolloutConflict records a single declared or heuristic conflict detected on an
// open in-flight issue.
type RolloutConflict struct {
	Issue                    int    `json:"issue"`
	Title                    string `json:"title"`
	Stage                    string `json:"stage,omitempty"`
	ParentCapability         int    `json:"parent_capability,omitempty"`
	Code                     string `json:"code"`
	Confidence               string `json:"confidence"` // "declared" | "heuristic"
	Blocking                 bool   `json:"blocking"`
	Detail                   string `json:"detail"`
	TargetMigration          int    `json:"target_migration,omitempty"`
	HighestExistingMigration int    `json:"highest_existing_migration,omitempty"`
	RecommendedAction        string `json:"recommended_action"`
	Disposition              string `json:"disposition"`
}

// QueuedSpecEntry describes an open stage:spec issue awaiting architecture review
// and/or decomposition.
type QueuedSpecEntry struct {
	Number              int    `json:"number"`
	Title               string `json:"title"`
	Stage               string `json:"stage"`
	Risk                string `json:"risk"` // "risk:high" | "risk:standard"
	IsCapability        bool   `json:"is_capability"`
	MigrationPath       string `json:"migration_path"`
	ChecklistReferenced bool   `json:"checklist_referenced,omitempty"`
}

// InFlightSliceEntry describes an already-approved open implementation slice/issue
// preserved during a phased rollout unless a blocking conflict exists.
type InFlightSliceEntry struct {
	Number            int      `json:"number"`
	Title             string   `json:"title"`
	Stage             string   `json:"stage,omitempty"`
	ParentCapability  int      `json:"parent_capability,omitempty"`
	OpenPR            int      `json:"open_pr,omitempty"`
	BlockedBy         []int    `json:"blocked_by,omitempty"`
	DeclaredMigration int      `json:"declared_migration,omitempty"`
	PreserveAllowed   bool     `json:"preserve_allowed"` // false only when a blocking conflict exists
	ConflictCodes     []string `json:"conflict_codes,omitempty"`
}

// UnenrolledIssueEntry reports an open issue lacking any recognized factory
// enrollment label.
type UnenrolledIssueEntry struct {
	Number                int    `json:"number"`
	Title                 string `json:"title"`
	Author                string `json:"author,omitempty"`
	AuthorAssociation     string `json:"author_association,omitempty"`
	TrustedAuthor         bool   `json:"trusted_author"`
	RecommendedEnrollment string `json:"recommended_enrollment"`
}

// PhaseGateCheck reports deterministic readiness for one rollout phase.
type PhaseGateCheck struct {
	Phase                string   `json:"phase"` // "phase0_prereqs" | "phase1_hold_shadow" | "phase2_enforce"
	Ready                bool     `json:"ready"`
	RequiresHumanSignOff bool     `json:"requires_human_sign_off"`
	BlockingItems        []string `json:"blocking_items,omitempty"`
	Notes                []string `json:"notes,omitempty"`
}

// RolloutAuditSummary aggregates counts across RolloutAuditReport.
type RolloutAuditSummary struct {
	TotalOpenIssues         int `json:"total_open_issues"`
	QueuedSpecsCount        int `json:"queued_specs_count"`
	QueuedCapabilitiesCount int `json:"queued_capabilities_count"`
	InFlightSlicesCount     int `json:"in_flight_slices_count"`
	PreservedSlicesCount    int `json:"preserved_slices_count"`
	BlockingConflictsCount  int `json:"blocking_conflicts_count"`
	HeuristicConflictsCount int `json:"heuristic_conflicts_count"`
	UnenrolledIssuesCount   int `json:"unenrolled_issues_count"`
	OpenPriorityP0Count     int `json:"open_priority_p0_count"`
}

// RolloutAuditReport is the deterministic, read-only rollout readiness report.
type RolloutAuditReport struct {
	Schema                   string                 `json:"schema"` // "factory-rollout-audit/v1"
	Repository               string                 `json:"repository"`
	DryRun                   bool                   `json:"dry_run"` // Always true
	HighestStorageMigration  int                    `json:"highest_storage_migration"`
	NextFreeStorageMigration int                    `json:"next_free_storage_migration"`
	ChecklistSource          string                 `json:"checklist_source,omitempty"`
	OpenPriorityP0Issues     []int                  `json:"open_priority_p0_issues,omitempty"`
	ActiveDecomposeIssues    []int                  `json:"active_decompose_issues,omitempty"`
	ActiveArchReviewIssues   []int                  `json:"active_arch_review_issues,omitempty"`
	QueuedSpecs              []QueuedSpecEntry      `json:"queued_specs"`
	InFlightWork             []InFlightSliceEntry   `json:"in_flight_work"`
	ConcreteConflicts        []RolloutConflict      `json:"concrete_conflicts"`
	UnenrolledIssues         []UnenrolledIssueEntry `json:"unenrolled_issues"`
	PhaseReadiness           []PhaseGateCheck       `json:"phase_readiness"`
	Summary                  RolloutAuditSummary    `json:"summary"`
}

// DiscoverHighestStorageMigration scans `<rootDir>/internal/storage/` for
// sequential `NNN.sql` migration files and returns the highest numeric migration
// version. If the storage directory does not exist, it returns (0, nil).
func DiscoverHighestStorageMigration(rootDir string) (int, error) {
	root := strings.TrimSpace(rootDir)
	if root == "" {
		root = "."
	}
	storageDir := filepath.Join(filepath.Clean(root), "internal", "storage")
	entries, err := os.ReadDir(storageDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, nil
		}
		return 0, fmt.Errorf("read storage migrations directory %s: %w", storageDir, err)
	}
	highest := 0
	for _, ent := range entries {
		if ent.IsDir() {
			continue
		}
		m := storageMigrationFileRe.FindStringSubmatch(ent.Name())
		if len(m) != 2 {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		if n > highest {
			highest = n
		}
	}
	return highest, nil
}

// ResolveMigrationTarget extracts the latest structured
// `<!-- planfi-migration-target: {...} -->` declaration from the issue body and
// strictly trusted comments (OWNER|MEMBER|COLLABORATOR). Untrusted comments are
// ignored completely.
func ResolveMigrationTarget(iss Issue) (int, bool, error) {
	var sources []string
	if iss.Body != "" {
		sources = append(sources, iss.Body)
	}
	for _, c := range sortedCommentsChronological(iss.Comments) {
		if !isExplicitlyTrustedAssociation(c.AuthorAssociation) {
			continue
		}
		if c.Body != "" {
			sources = append(sources, c.Body)
		}
	}

	found := false
	latestVer := 0
	var latestErr error

	for _, text := range sources {
		for _, m := range migrationTargetMarkerRe.FindAllStringSubmatch(text, -1) {
			if len(m) != 2 {
				continue
			}
			found = true
			ver, err := parseMigrationTargetDeclaration(strings.TrimSpace(m[1]))
			latestVer = ver
			latestErr = err
		}
	}

	if !found {
		return 0, false, nil
	}
	if latestErr != nil {
		return 0, true, latestErr
	}
	return latestVer, true, nil
}

func parseMigrationTargetDeclaration(payload string) (int, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(payload), &fields); err != nil || fields == nil {
		return 0, errors.New(`invalid planfi-migration-target: expected JSON object with "file" (NNN.sql) and/or positive "version"`)
	}

	var rawFile, rawVersion json.RawMessage
	hasFile, hasVersion := false, false
	for k, v := range fields {
		switch {
		case strings.EqualFold(k, "file"):
			if hasFile {
				return 0, errors.New(`invalid planfi-migration-target: duplicate "file" field (expected NNN.sql)`)
			}
			rawFile = v
			hasFile = true
		case strings.EqualFold(k, "version"):
			if hasVersion {
				return 0, errors.New(`invalid planfi-migration-target: duplicate "version" field (expected positive integer)`)
			}
			rawVersion = v
			hasVersion = true
		}
	}

	if !hasFile && !hasVersion {
		return 0, errors.New(`invalid planfi-migration-target: must specify "file" (NNN.sql) or positive "version"`)
	}

	fileVer := 0
	if hasFile {
		if bytes.Equal(bytes.TrimSpace(rawFile), []byte("null")) {
			return 0, errors.New(`invalid planfi-migration-target: "file" must be a non-empty string matching NNN.sql`)
		}
		var fileVal string
		if err := json.Unmarshal(rawFile, &fileVal); err != nil {
			return 0, errors.New(`invalid planfi-migration-target: "file" must be a string matching NNN.sql`)
		}
		file := strings.TrimSpace(fileVal)
		m := migrationDeclFileRe.FindStringSubmatch(file)
		if len(m) != 2 {
			return 0, errors.New(`invalid planfi-migration-target: "file" must match NNN.sql (positive 1-3 digit migration number)`)
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 {
			return 0, errors.New(`invalid planfi-migration-target: "file" migration number must be positive (expected NNN.sql)`)
		}
		fileVer = n
	}

	explicitVer := 0
	if hasVersion {
		if bytes.Equal(bytes.TrimSpace(rawVersion), []byte("null")) {
			return 0, errors.New(`invalid planfi-migration-target: "version" must be a positive integer`)
		}
		var v int
		if err := json.Unmarshal(rawVersion, &v); err != nil || v <= 0 {
			return 0, errors.New(`invalid planfi-migration-target: "version" must be a positive integer`)
		}
		explicitVer = v
	}

	if hasFile && hasVersion && fileVer != explicitVer {
		return 0, errors.New(`invalid planfi-migration-target: "file" and "version" disagree (expected matching NNN.sql and positive integer)`)
	}
	if hasFile {
		return fileVer, nil
	}
	return explicitVer, nil
}

func validateRolloutPolicy(policy RolloutPolicy) error {
	for i, rule := range policy.ConflictRules {
		if strings.TrimSpace(rule.Code) == "" {
			return fmt.Errorf("%w: conflict_rules[%d].code must be non-empty", ErrInvalidRolloutPolicy, i)
		}
		if rule.Pattern == "" {
			return fmt.Errorf("%w: conflict_rules[%d].pattern must be non-empty", ErrInvalidRolloutPolicy, i)
		}
		if strings.TrimSpace(rule.RecommendedAction) == "" {
			return fmt.Errorf("%w: conflict_rules[%d].recommended_action must be non-empty", ErrInvalidRolloutPolicy, i)
		}
	}
	return nil
}

func loadChecklistReferences(rootDir, checklistPath string) (string, map[int]bool, error) {
	trimmed := strings.TrimSpace(checklistPath)
	if trimmed == "" {
		return "", nil, nil
	}
	cleaned := filepath.Clean(trimmed)
	resolved := cleaned
	if !filepath.IsAbs(resolved) {
		root := strings.TrimSpace(rootDir)
		if root == "" {
			root = "."
		}
		resolved = filepath.Join(filepath.Clean(root), cleaned)
	}
	raw, err := os.ReadFile(resolved)
	if err != nil {
		return "", nil, fmt.Errorf("read checklist doc %s: %w", resolved, err)
	}
	refs := make(map[int]bool)
	for _, m := range issueNumTokenRe.FindAllStringSubmatch(string(raw), -1) {
		if len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				refs[n] = true
			}
		}
	}
	return filepath.ToSlash(cleaned), refs, nil
}

// AuditArchitectureGateRollout performs a deterministic, strictly read-only
// rollout-readiness and conflict-detection audit over snap using explicit
// caller-supplied RolloutPolicy data.
func AuditArchitectureGateRollout(snap Snapshot, opts RolloutAuditOptions) (RolloutAuditReport, error) {
	if err := validateRolloutPolicy(opts.Policy); err != nil {
		return RolloutAuditReport{}, err
	}

	root := strings.TrimSpace(opts.RootDir)
	if root == "" {
		root = "."
	}
	highestMigration, err := DiscoverHighestStorageMigration(root)
	if err != nil {
		return RolloutAuditReport{}, err
	}
	nextFreeMigration := highestMigration + 1

	checklistSource, checklistRefs, err := loadChecklistReferences(root, opts.Policy.ChecklistDocPath)
	if err != nil {
		return RolloutAuditReport{}, err
	}

	issues := append([]Issue(nil), snap.Issues...)
	sort.Slice(issues, func(i, j int) bool {
		return issues[i].Number < issues[j].Number
	})

	issueByNum := make(map[int]Issue, len(issues))
	for _, iss := range issues {
		issueByNum[iss.Number] = iss
	}

	openPRByIssue := mapOpenPRsByIssue(snap.PullRequests, snap.Repository)
	mergedPRByIssue := mapMergedPRsByIssue(snap.PullRequests)
	_, _, capBlockedByNums, _ := BuildCapabilityStatuses(snap, DefaultConfig())

	report := RolloutAuditReport{
		Schema:                   RolloutAuditSchemaVersion,
		Repository:               snap.Repository,
		DryRun:                   true,
		HighestStorageMigration:  highestMigration,
		NextFreeStorageMigration: nextFreeMigration,
		ChecklistSource:          checklistSource,
		QueuedSpecs:              []QueuedSpecEntry{},
		InFlightWork:             []InFlightSliceEntry{},
		ConcreteConflicts:        []RolloutConflict{},
		UnenrolledIssues:         []UnenrolledIssueEntry{},
		PhaseReadiness:           []PhaseGateCheck{},
	}

	for _, iss := range issues {
		if !isOpen(iss.State) {
			continue
		}
		report.Summary.TotalOpenIssues++

		if hasLabel(iss.Labels, "priority:p0") {
			report.OpenPriorityP0Issues = append(report.OpenPriorityP0Issues, iss.Number)
		}

		st := issueStage(iss.Labels)
		if st == "decompose" && !hasLabel(iss.Labels, "needs-human") {
			report.ActiveDecomposeIssues = append(report.ActiveDecomposeIssues, iss.Number)
		}
		if st == "arch-review" && !hasLabel(iss.Labels, "needs-human") {
			report.ActiveArchReviewIssues = append(report.ActiveArchReviewIssues, iss.Number)
		}

		if !hasAnyRecognizedEnrollmentLabel(iss.Labels) {
			trusted := isExplicitlyTrustedAssociation(iss.AuthorAssociation)
			rec := "Triage external issue before applying any stage:* label"
			if trusted {
				rec = "Apply stage:research, stage:spec, stage:ready, or needs-human to enroll maintainer issue"
			}
			report.UnenrolledIssues = append(report.UnenrolledIssues, UnenrolledIssueEntry{
				Number:                iss.Number,
				Title:                 iss.Title,
				Author:                iss.Author,
				AuthorAssociation:     iss.AuthorAssociation,
				TrustedAuthor:         trusted,
				RecommendedEnrollment: rec,
			})
			continue
		}

		if st == "spec" && !hasLabel(iss.Labels, "needs-human") {
			sa := ResolveScopeAssessment(iss)
			taxRollover := isAnnualTaxYearRollover(iss, extractPositiveSpecText(iss))
			isCap := isMultiSliceIssue(iss, sa, taxRollover)
			archGate := ClassifyArchitectureGate(iss, ArchGateContext{
				OpenPR:                  openPRByIssue[iss.Number] != nil,
				HasMaterializedChildren: HasMaterializedChildrenForIssue(snap, iss.Number),
			})
			risk := "risk:standard"
			if hasLabel(iss.Labels, "risk:high") {
				risk = "risk:high"
			}
			proceedStage := "stage:ready"
			if isCap {
				proceedStage = LabelStageDecompose
			}
			migPath := "stage:spec -> " + proceedStage
			if archGate.Required {
				migPath = "stage:spec -> " + LabelStageArchReview + " -> " + proceedStage
			}
			report.QueuedSpecs = append(report.QueuedSpecs, QueuedSpecEntry{
				Number:              iss.Number,
				Title:               iss.Title,
				Stage:               st,
				Risk:                risk,
				IsCapability:        isCap,
				MigrationPath:       migPath,
				ChecklistReferenced: checklistRefs[iss.Number],
			})
			if isCap {
				report.Summary.QueuedCapabilitiesCount++
			}
			continue
		}

		// In-flight slice / approved work detection and conflict scanning.
		if !isInFlightWorkCandidate(iss, st, openPRByIssue, mergedPRByIssue) {
			continue
		}

		sm := ResolveSliceMeta(iss)
		parentCap := 0
		if sm != nil {
			parentCap = sm.ParentCapability
		} else if iss.ParentIssue > 0 {
			parentCap = iss.ParentIssue
		}

		openPRNum := 0
		if pr := openPRByIssue[iss.Number]; pr != nil {
			openPRNum = pr.Number
		}

		var blockedBy []int
		for _, depNum := range capBlockedByNums[iss.Number] {
			blockedBy = appendUniqueInt(blockedBy, depNum)
		}
		sort.Ints(blockedBy)

		entry := InFlightSliceEntry{
			Number:           iss.Number,
			Title:            iss.Title,
			Stage:            st,
			ParentCapability: parentCap,
			OpenPR:           openPRNum,
			BlockedBy:        blockedBy,
			PreserveAllowed:  true,
		}

		var issueConflicts []RolloutConflict
		sanitizedText := iss.Title + "\n" + stripExcludedSections(stripControlMarkers(iss.Body))

		// 1. Structured migration target declaration (blocking on conflict or invalid syntax).
		declVer, hasDecl, declErr := ResolveMigrationTarget(iss)
		if hasDecl {
			if declErr != nil {
				issueConflicts = append(issueConflicts, RolloutConflict{
					Issue:                    iss.Number,
					Title:                    iss.Title,
					Stage:                    st,
					ParentCapability:         parentCap,
					Code:                     RolloutConflictInvalidMigration,
					Confidence:               RolloutConfidenceDeclared,
					Blocking:                 true,
					Detail:                   declErr.Error(),
					HighestExistingMigration: highestMigration,
					RecommendedAction:        "retarget_migration",
					Disposition:              fmt.Sprintf("Post a valid <!-- planfi-migration-target: {\"file\":\"%03d.sql\"} --> declaration", nextFreeMigration),
				})
			} else {
				entry.DeclaredMigration = declVer
				if highestMigration > 0 && declVer <= highestMigration {
					issueConflicts = append(issueConflicts, RolloutConflict{
						Issue:                    iss.Number,
						Title:                    iss.Title,
						Stage:                    st,
						ParentCapability:         parentCap,
						Code:                     RolloutConflictOccupiedMigration,
						Confidence:               RolloutConfidenceDeclared,
						Blocking:                 true,
						Detail:                   fmt.Sprintf("declared migration target %03d.sql is already occupied (highest existing: %03d.sql)", declVer, highestMigration),
						TargetMigration:          declVer,
						HighestExistingMigration: highestMigration,
						RecommendedAction:        "retarget_migration",
						Disposition:              fmt.Sprintf("Post a trusted comment retargeting to %03d.sql or higher via <!-- planfi-migration-target: {\"file\":\"%03d.sql\"} -->", nextFreeMigration, nextFreeMigration),
					})
				}
			}
		} else if highestMigration > 0 {
			// 2. Advisory prose heuristic (ONLY when no structured marker exists; never blocking).
			if mentioned := highestOccupiedMigrationMention(sanitizedText, highestMigration); mentioned > 0 {
				issueConflicts = append(issueConflicts, RolloutConflict{
					Issue:                    iss.Number,
					Title:                    iss.Title,
					Stage:                    st,
					ParentCapability:         parentCap,
					Code:                     RolloutConflictOccupiedMigration,
					Confidence:               RolloutConfidenceHeuristic,
					Blocking:                 false,
					Detail:                   fmt.Sprintf("prose mentions occupied migration %03d.sql without a structured planfi-migration-target declaration (highest existing: %03d.sql)", mentioned, highestMigration),
					TargetMigration:          mentioned,
					HighestExistingMigration: highestMigration,
					RecommendedAction:        "declare_migration_target",
					Disposition:              fmt.Sprintf("Verify target migration and add an explicit <!-- planfi-migration-target: {\"file\":\"%03d.sql\"} --> declaration", nextFreeMigration),
				})
			}
		}

		// 3. Caller-supplied literal policy rules (never regex/DSL, never comments).
		for _, rule := range opts.Policy.ConflictRules {
			if containsInt(rule.ExcludeIssues, iss.Number) {
				continue
			}
			if !matchesLiteralRule(sanitizedText, rule) {
				continue
			}
			conf := RolloutConfidenceHeuristic
			if rule.Blocking {
				conf = RolloutConfidenceDeclared
			}
			disp := strings.TrimSpace(rule.Disposition)
			if disp == "" {
				disp = fmt.Sprintf("Resolve policy rule %q (%s)", rule.Code, rule.RecommendedAction)
			}
			issueConflicts = append(issueConflicts, RolloutConflict{
				Issue:             iss.Number,
				Title:             iss.Title,
				Stage:             st,
				ParentCapability:  parentCap,
				Code:              strings.TrimSpace(rule.Code),
				Confidence:        conf,
				Blocking:          rule.Blocking,
				Detail:            fmt.Sprintf("matched policy rule %q (literal pattern %q)", strings.TrimSpace(rule.Code), rule.Pattern),
				RecommendedAction: strings.TrimSpace(rule.RecommendedAction),
				Disposition:       disp,
			})
		}

		hasBlocking := false
		for _, c := range issueConflicts {
			entry.ConflictCodes = appendUniqueString(entry.ConflictCodes, c.Code)
			if c.Blocking {
				hasBlocking = true
			}
			report.ConcreteConflicts = append(report.ConcreteConflicts, c)
		}
		sort.Strings(entry.ConflictCodes)
		entry.PreserveAllowed = !hasBlocking
		report.InFlightWork = append(report.InFlightWork, entry)
	}

	// Deterministic sorting of conflicts (issues were already processed in ascending order).
	sort.Slice(report.ConcreteConflicts, func(i, j int) bool {
		a, b := report.ConcreteConflicts[i], report.ConcreteConflicts[j]
		if a.Issue != b.Issue {
			return a.Issue < b.Issue
		}
		if a.Code != b.Code {
			return a.Code < b.Code
		}
		if a.Blocking != b.Blocking {
			return a.Blocking
		}
		return a.Detail < b.Detail
	})

	// Populate summary counts.
	report.Summary.QueuedSpecsCount = len(report.QueuedSpecs)
	report.Summary.InFlightSlicesCount = len(report.InFlightWork)
	for _, entry := range report.InFlightWork {
		if entry.PreserveAllowed {
			report.Summary.PreservedSlicesCount++
		}
	}
	for _, c := range report.ConcreteConflicts {
		if c.Blocking {
			report.Summary.BlockingConflictsCount++
		} else {
			report.Summary.HeuristicConflictsCount++
		}
	}
	report.Summary.UnenrolledIssuesCount = len(report.UnenrolledIssues)
	report.Summary.OpenPriorityP0Count = len(report.OpenPriorityP0Issues)

	// Evaluate acyclic 3-phase readiness DAG.
	report.PhaseReadiness = evaluateRolloutPhases(opts.Policy, issueByNum, report)

	return report, nil
}

func hasAnyRecognizedEnrollmentLabel(labels []string) bool {
	for _, target := range recognizedEnrollmentLabels {
		if hasLabel(labels, target) {
			return true
		}
	}
	return false
}

func isInFlightWorkCandidate(iss Issue, stage string, openPRByIssue map[int]*PullRequest, mergedPRByIssue map[int]*PullRequest) bool {
	if !isOpen(iss.State) {
		return false
	}
	if mergedPRByIssue[iss.Number] != nil {
		return false
	}
	if hasLabel(iss.Labels, "needs-human") || hasLabel(iss.Labels, "incident") {
		return false
	}
	if IsCapabilityIssue(iss) {
		return false
	}
	if stage == "ready" || stage == "review" || openPRByIssue[iss.Number] != nil {
		return true
	}
	if hasLabel(iss.Labels, LabelTypeSlice) || iss.Slice != nil {
		return true
	}
	return false
}

func highestOccupiedMigrationMention(text string, highestExisting int) int {
	best := 0
	for _, m := range proseMigrationMentionRe.FindAllStringSubmatch(text, -1) {
		if len(m) != 2 {
			continue
		}
		n, err := strconv.Atoi(m[1])
		if err != nil || n <= 0 || n > highestExisting {
			continue
		}
		if n > best {
			best = n
		}
	}
	return best
}

func matchesLiteralRule(text string, rule ConflictRule) bool {
	if rule.CaseInsensitive {
		return strings.Contains(strings.ToLower(text), strings.ToLower(rule.Pattern))
	}
	return strings.Contains(text, rule.Pattern)
}

func containsInt(list []int, target int) bool {
	for _, n := range list {
		if n == target {
			return true
		}
	}
	return false
}

func isClosed(state string) bool {
	return strings.EqualFold(strings.TrimSpace(state), "closed")
}

func evaluateRolloutPhases(policy RolloutPolicy, issueByNum map[int]Issue, report RolloutAuditReport) []PhaseGateCheck {
	checkPrereqs := func(prereqs []int) []string {
		var sorted []int
		for _, n := range prereqs {
			if n <= 0 || (policy.SelfIssue > 0 && n == policy.SelfIssue) {
				continue
			}
			sorted = appendUniqueInt(sorted, n)
		}
		sort.Ints(sorted)
		var blocking []string
		for _, n := range sorted {
			iss, ok := issueByNum[n]
			if !ok {
				blocking = append(blocking, fmt.Sprintf("prerequisite issue #%d not found as closed in snapshot", n))
				continue
			}
			if !isClosed(iss.State) {
				if isOpen(iss.State) {
					blocking = append(blocking, fmt.Sprintf("prerequisite issue #%d is still open", n))
				} else {
					blocking = append(blocking, fmt.Sprintf("prerequisite issue #%d is not closed", n))
				}
			}
		}
		return blocking
	}

	// Phase 0: Validators & controller flags ready for hold + shadow.
	p0Blocking := checkPrereqs(policy.Phase0PrereqIssues)
	if !policy.Attestations.ControllerFlagsDeployed {
		p0Blocking = append(p0Blocking, "controller_flags_deployed attestation is false (controller must support HOLD_NEW_DECOMPOSITION and ARCH_GATE_MODE)")
	}
	p0Notes := []string{
		"Other open priority:p0 issues do not block phase0_prereqs; keeping at least one priority:p0 issue open holds non-P0 specs until Phase 1 activates.",
	}
	if policy.SelfIssue > 0 && (containsInt(policy.Phase0PrereqIssues, policy.SelfIssue) || containsInt(policy.Phase2PrereqIssues, policy.SelfIssue)) {
		p0Notes = append(p0Notes, fmt.Sprintf("self_issue #%d is excluded from prerequisite checks to prevent circular readiness.", policy.SelfIssue))
	}
	phase0 := PhaseGateCheck{
		Phase:                "phase0_prereqs",
		Ready:                len(p0Blocking) == 0,
		RequiresHumanSignOff: false,
		BlockingItems:        p0Blocking,
		Notes:                p0Notes,
	}

	// Phase 1: Activate HOLD_NEW_DECOMPOSITION=true + ARCH_GATE_MODE=shadow (ENABLE_CAPABILITIES=true).
	var p1Blocking []string
	if !phase0.Ready {
		p1Blocking = append(p1Blocking, "phase0_prereqs is not ready")
	}
	if len(report.ActiveDecomposeIssues) > 0 {
		p1Blocking = append(p1Blocking, fmt.Sprintf("active stage:decompose issues must drain first: %s", formatIssueNums(report.ActiveDecomposeIssues)))
	}
	if report.Summary.BlockingConflictsCount > 0 {
		p1Blocking = append(p1Blocking, fmt.Sprintf("%d blocking rollout conflict(s) remain unresolved", report.Summary.BlockingConflictsCount))
	}
	p1Notes := []string{
		"ENABLE_CAPABILITIES must remain true so dependency gating and non-conflicting approved slices continue uninterrupted.",
	}
	if len(report.OpenPriorityP0Issues) == 0 {
		p1Notes = append(p1Notes, "no open priority:p0 issues remain; non-P0 gate has already lifted")
	} else {
		p1Notes = append(p1Notes, fmt.Sprintf("%d open priority:p0 issue(s) currently hold non-P0 specs; activate Phase 1 before closing the final priority:p0 issue.", len(report.OpenPriorityP0Issues)))
	}
	phase1 := PhaseGateCheck{
		Phase:                "phase1_hold_shadow",
		Ready:                len(p1Blocking) == 0,
		RequiresHumanSignOff: true,
		BlockingItems:        p1Blocking,
		Notes:                p1Notes,
	}

	// Phase 2: Promote ARCH_GATE_MODE=enforce + HOLD_NEW_DECOMPOSITION=false.
	var p2Blocking []string
	if !phase1.Ready {
		p2Blocking = append(p2Blocking, "phase1_hold_shadow is not ready")
	}
	p2Blocking = append(p2Blocking, checkPrereqs(policy.Phase2PrereqIssues)...)
	if !policy.Attestations.ShadowSoakVerified {
		p2Blocking = append(p2Blocking, "shadow_soak_verified attestation is false (verify zero false positives in shadow mode before enforcing)")
	}
	p2Notes := []string{
		"Requires explicit human sign-off after shadow-mode soak verification; promotes ARCH_GATE_MODE=enforce and clears HOLD_NEW_DECOMPOSITION.",
	}
	phase2 := PhaseGateCheck{
		Phase:                "phase2_enforce",
		Ready:                len(p2Blocking) == 0,
		RequiresHumanSignOff: true,
		BlockingItems:        p2Blocking,
		Notes:                p2Notes,
	}

	return []PhaseGateCheck{phase0, phase1, phase2}
}

func formatIssueNums(nums []int) string {
	parts := make([]string, 0, len(nums))
	for _, n := range nums {
		parts = append(parts, fmt.Sprintf("#%d", n))
	}
	return strings.Join(parts, ", ")
}

// escapeRolloutMarkdown neutralizes Markdown table, link, inline-code, backslash,
// newline, and raw HTML delimiters in untrusted external fields (issue titles, authors).
func escapeRolloutMarkdown(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	replacer := strings.NewReplacer(
		`\`, `\\`,
		`|`, `\|`,
		"`", "\\`",
		`[`, `\[`,
		`]`, `\]`,
		`<`, `&lt;`,
		`>`, `&gt;`,
	)
	return strings.TrimSpace(replacer.Replace(s))
}

// FormatRolloutAuditMarkdown renders a deterministic, LF-only UTF-8 Markdown
// summary of report without raw comment text and with escaped external strings.
func FormatRolloutAuditMarkdown(report RolloutAuditReport) string {
	var b strings.Builder
	b.WriteString("# Architecture-Gate Rollout Audit\n\n")
	fmt.Fprintf(&b, "- Schema: `%s`\n", report.Schema)
	fmt.Fprintf(&b, "- Repository: `%s`\n", escapeRolloutMarkdown(report.Repository))
	fmt.Fprintf(&b, "- Dry-run (read-only): `%t`\n", report.DryRun)
	fmt.Fprintf(&b, "- Highest storage migration: `%03d.sql` (next free: `%03d.sql`)\n", report.HighestStorageMigration, report.NextFreeStorageMigration)
	if report.ChecklistSource != "" {
		fmt.Fprintf(&b, "- Checklist source: `%s`\n", escapeRolloutMarkdown(report.ChecklistSource))
	}
	fmt.Fprintf(&b, "- Open issues: **%d** | Open `priority:p0`: **%d** | Queued specs: **%d** (%d capabilities) | In-flight slices: **%d** (%d preserved) | Blocking conflicts: **%d** | Heuristic hints: **%d** | Unenrolled issues: **%d**\n",
		report.Summary.TotalOpenIssues,
		report.Summary.OpenPriorityP0Count,
		report.Summary.QueuedSpecsCount,
		report.Summary.QueuedCapabilitiesCount,
		report.Summary.InFlightSlicesCount,
		report.Summary.PreservedSlicesCount,
		report.Summary.BlockingConflictsCount,
		report.Summary.HeuristicConflictsCount,
		report.Summary.UnenrolledIssuesCount,
	)

	b.WriteString("\n## Phase Readiness\n\n")
	b.WriteString("| Phase | Ready | Human Sign-Off | Blocking Items | Notes |\n")
	b.WriteString("| --- | --- | --- | --- | --- |\n")
	for _, p := range report.PhaseReadiness {
		blocking := "none"
		if len(p.BlockingItems) > 0 {
			escaped := make([]string, len(p.BlockingItems))
			for i, item := range p.BlockingItems {
				escaped[i] = escapeRolloutMarkdown(item)
			}
			blocking = strings.Join(escaped, "; ")
		}
		notes := "none"
		if len(p.Notes) > 0 {
			escaped := make([]string, len(p.Notes))
			for i, item := range p.Notes {
				escaped[i] = escapeRolloutMarkdown(item)
			}
			notes = strings.Join(escaped, "; ")
		}
		fmt.Fprintf(&b, "| `%s` | `%t` | `%t` | %s | %s |\n", p.Phase, p.Ready, p.RequiresHumanSignOff, blocking, notes)
	}

	b.WriteString("\n## Concrete Conflicts\n\n")
	if len(report.ConcreteConflicts) == 0 {
		b.WriteString("None.\n")
	} else {
		b.WriteString("| Issue | Title | Code | Confidence | Blocking | Action | Disposition |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- |\n")
		for _, c := range report.ConcreteConflicts {
			fmt.Fprintf(&b, "| #%d | %s | `%s` | `%s` | `%t` | `%s` | %s |\n",
				c.Issue,
				escapeRolloutMarkdown(c.Title),
				escapeRolloutMarkdown(c.Code),
				escapeRolloutMarkdown(c.Confidence),
				c.Blocking,
				escapeRolloutMarkdown(c.RecommendedAction),
				escapeRolloutMarkdown(c.Disposition),
			)
		}
	}

	b.WriteString("\n## In-Flight Work\n\n")
	if len(report.InFlightWork) == 0 {
		b.WriteString("None.\n")
	} else {
		b.WriteString("| Issue | Title | Stage | Parent | Open PR | Blocked By | Declared Migration | Preserve Allowed | Conflicts |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- | --- | --- | --- |\n")
		for _, s := range report.InFlightWork {
			parent := "-"
			if s.ParentCapability > 0 {
				parent = fmt.Sprintf("#%d", s.ParentCapability)
			}
			openPR := "-"
			if s.OpenPR > 0 {
				openPR = fmt.Sprintf("#%d", s.OpenPR)
			}
			blockedBy := "-"
			if len(s.BlockedBy) > 0 {
				blockedBy = formatIssueNums(s.BlockedBy)
			}
			declMig := "-"
			if s.DeclaredMigration > 0 {
				declMig = fmt.Sprintf("%03d.sql", s.DeclaredMigration)
			}
			conflicts := "none"
			if len(s.ConflictCodes) > 0 {
				conflicts = strings.Join(s.ConflictCodes, ", ")
			}
			fmt.Fprintf(&b, "| #%d | %s | `%s` | %s | %s | %s | `%s` | `%t` | %s |\n",
				s.Number,
				escapeRolloutMarkdown(s.Title),
				escapeRolloutMarkdown(s.Stage),
				parent,
				openPR,
				blockedBy,
				declMig,
				s.PreserveAllowed,
				escapeRolloutMarkdown(conflicts),
			)
		}
	}

	b.WriteString("\n## Queued Specs\n\n")
	if len(report.QueuedSpecs) == 0 {
		b.WriteString("None.\n")
	} else {
		b.WriteString("| Issue | Title | Risk | Capability | Checklist Referenced | Migration Path |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, q := range report.QueuedSpecs {
			fmt.Fprintf(&b, "| #%d | %s | `%s` | `%t` | `%t` | %s |\n",
				q.Number,
				escapeRolloutMarkdown(q.Title),
				escapeRolloutMarkdown(q.Risk),
				q.IsCapability,
				q.ChecklistReferenced,
				escapeRolloutMarkdown(q.MigrationPath),
			)
		}
	}

	b.WriteString("\n## Unenrolled Issues\n\n")
	if len(report.UnenrolledIssues) == 0 {
		b.WriteString("None.\n")
	} else {
		b.WriteString("| Issue | Title | Author | Association | Trusted | Recommended Enrollment |\n")
		b.WriteString("| --- | --- | --- | --- | --- | --- |\n")
		for _, u := range report.UnenrolledIssues {
			author := "-"
			if strings.TrimSpace(u.Author) != "" {
				author = escapeRolloutMarkdown(u.Author)
			}
			assoc := "-"
			if strings.TrimSpace(u.AuthorAssociation) != "" {
				assoc = escapeRolloutMarkdown(u.AuthorAssociation)
			}
			fmt.Fprintf(&b, "| #%d | %s | %s | `%s` | `%t` | %s |\n",
				u.Number,
				escapeRolloutMarkdown(u.Title),
				author,
				assoc,
				u.TrustedAuthor,
				escapeRolloutMarkdown(u.RecommendedEnrollment),
			)
		}
	}

	return b.String()
}
