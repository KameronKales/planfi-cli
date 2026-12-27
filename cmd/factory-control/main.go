package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/KameronKales/planfi-cli/internal/factorycontrol"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" || args[0] == "help" {
		printUsage(stdout)
		return 0
	}

	subcmd := args[0]
	if subcmd == "arch-metrics" {
		return runArchMetrics(args[1:], stdout, stderr)
	}
	if subcmd == "evaluate-capability-graph" {
		return runEvaluateCapabilityGraph(args[1:], stdout, stderr)
	}
	switch subcmd {
	case "status", "plan", "drill", "brief", "validate-decomposition", "validate-completeness", "validate-arch-approval", "spec-digest", "migrate", "repo-map", "rollout-audit", "evaluate-escalation", "evaluate-retries":
	default:
		fmt.Fprintf(stderr, "factory-control: unknown command %q\n", subcmd)
		printUsage(stderr)
		return 2
	}

	fs := flag.NewFlagSet(subcmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fixturePath := fs.String("fixture", "", "Path to an offline JSON snapshot fixture")
	repo := fs.String("repo", "", "GitHub repository in OWNER/REPO form for live evaluation")
	apiURL := fs.String("api-url", "", "Optional GitHub REST API base URL override")
	prometheus := fs.Bool("prometheus", false, "Emit Prometheus exposition text format instead of JSON")
	maxAttempts := fs.Int("max-attempts", 3, "Maximum autonomous attempts per ticket before escalating")
	outputPath := fs.String("output", "", "Optional file path to write the rendered output")
	failOnOpen := fs.Bool("fail-on-open", false, "Exit with status 2 when the circuit breaker is open")
	issueNum := fs.Int("issue", 0, "Target issue number for brief, validation, or evaluate-escalation subcommands")
	format := fs.String("format", "json", "Output format for brief/repo-map/rollout-audit/evaluate-escalation/evaluate-retries: json or markdown")
	maxBytes := fs.Int("max-bytes", factorycontrol.DefaultMaxBriefBytes, "Maximum byte budget for failure-attempt brief")
	enableCapabilities := fs.Bool("enable-capabilities", false, "Enable autonomous capability decomposition, dependency scheduling, and completeness verification")
	maxVerificationAttempts := fs.Int("max-verification-attempts", 3, "Maximum capability completeness verification attempts before escalating")
	maxFollowUpSlices := fs.Int("max-follow-up-slices", 5, "Maximum automatically generated corrective follow-up slices per capability")
	maxCapabilityExecutions := fs.Int("max-capability-executions", 25, "Maximum cumulative worker executions per capability")
	planPath := fs.String("plan", "", "Path to a JSON decomposition plan for validate-decomposition")
	reportPath := fs.String("report", "", "Path to a JSON completeness report for validate-completeness")
	headSHA := fs.String("head-sha", "", "Expected repository head commit SHA for validate-completeness")
	rootDir := fs.String("root", ".", "Repository root path for repo-map, spec-digest, and ADR validation")
	domainFilter := fs.String("domain", "", "Optional operation domain filter for repo-map")
	areaFilter := fs.String("area", "", "Optional learnings area filter for repo-map")
	specAuthor := fs.String("spec-author", "", "Spec author model/agent identity for independent reviewer verification")
	expectedReviewerGroup := fs.String("expected-reviewer-group", "", "Controller-asserted expected reviewer independence group")
	allowHumanOwnerOverride := fs.Bool("allow-human-owner-override", false, "Allow OWNER human:<login> review to satisfy expected-reviewer-group")
	maxArchReviewAttempts := fs.Int("max-arch-review-attempts", factorycontrol.DefaultMaxArchReviewAttempts, "Maximum REVISE architecture review cycles before escalating to needs-human")
	adrIDsCSV := fs.String("adr-ids", "", "Comma-separated ADR IDs (e.g. ADR-0000,ADR-0003) for spec-digest or validate-completeness")
	adrDir := fs.String("adr-dir", "", "Explicit directory containing ADR Markdown files for validate-completeness (overrides <--root>/docs/adr)")
	expectedADRDigest := fs.String("expected-adr-digest", "", "Optional expected canonical planfi-adr-digest/v1 SHA-256 for validate-completeness")
	requireArchChecks := fs.Bool("require-arch-checks", false, "Require architectural verification checks even when zero ADRs are attached in validate-completeness")
	policyPath := fs.String("policy", "", "Path to a JSON policy file for rollout-audit, evaluate-escalation, or evaluate-retries")
	selfIssue := fs.Int("self-issue", 0, "Issue number excluded from rollout prerequisite checks (rollout-audit)")
	phase0PrereqsCSV := fs.String("phase0-prereqs", "", "Comma-separated prerequisite issue numbers for phase0_prereqs (rollout-audit)")
	phase2PrereqsCSV := fs.String("phase2-prereqs", "", "Comma-separated prerequisite issue numbers for phase2_enforce (rollout-audit)")
	checklistDoc := fs.String("checklist-doc", "", "Optional Markdown checklist document path for rollout-audit")
	controllerFlagsDeployed := fs.Bool("controller-flags-deployed", false, "Attest that external controller rollout flags are deployed (rollout-audit)")
	shadowSoakVerified := fs.Bool("shadow-soak-verified", false, "Attest that shadow-mode soak completed with zero false positives (rollout-audit)")
	failOnConflicts := fs.Bool("fail-on-conflicts", false, "Exit with status 2 when blocking rollout conflicts exist (rollout-audit)")
	epochsPath := fs.String("epochs", "", "Path to a JSON ControllerObservationExport file for evaluate-escalation or evaluate-retries")
	includeP0 := fs.Bool("include-p0", false, "Include priority:p0 gate diagnostics in evaluate-escalation or evaluate-retries output")
	failOnDeadlock := fs.Bool("fail-on-deadlock", false, "Exit with status 2 when evaluate-escalation confirms a priority:p0 deadlock")
	targetKey := fs.String("target", "", "Optional target_key filter (e.g. issue-1016) for evaluate-retries")
	failOnQuarantine := fs.Bool("fail-on-quarantine", false, "Exit with status 2 when evaluate-retries reports >= 1 quarantined work item")

	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}

	visited := make(map[string]bool)
	fs.Visit(func(f *flag.Flag) {
		visited[f.Name] = true
	})

	if subcmd == "evaluate-escalation" {
		return runEvaluateEscalation(*fixturePath, *repo, *apiURL, *issueNum, *epochsPath, *policyPath, *includeP0, *format, *outputPath, *failOnDeadlock, stdout, stderr)
	}

	if subcmd == "evaluate-retries" {
		return runEvaluateRetries(*fixturePath, *repo, *apiURL, *epochsPath, *policyPath, *targetKey, visited["target"], *includeP0, *format, *outputPath, *failOnQuarantine, stdout, stderr)
	}

	if subcmd == "repo-map" {
		m, err := factorycontrol.BuildRepoMap(*rootDir, factorycontrol.RepoMapOptions{
			Domain: *domainFilter,
			Area:   *areaFilter,
		})
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: repo-map: %v\n", err)
			return 1
		}
		switch strings.ToLower(strings.TrimSpace(*format)) {
		case "markdown", "md":
			rendered := factorycontrol.FormatRepoMapMarkdown(m)
			if *outputPath != "" {
				if err := os.WriteFile(*outputPath, []byte(rendered), 0o600); err != nil {
					fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
					return 1
				}
			}
			_, _ = io.WriteString(stdout, rendered)
			return 0
		case "json", "":
			return writeJSONOutput(m, *outputPath, stdout, stderr, 0)
		default:
			fmt.Fprintf(stderr, "factory-control: unsupported --format %q (use json or markdown)\n", *format)
			return 2
		}
	}

	if subcmd == "rollout-audit" {
		fmtNorm := strings.ToLower(strings.TrimSpace(*format))
		switch fmtNorm {
		case "", "json", "markdown", "md":
		default:
			fmt.Fprintf(stderr, "factory-control: unsupported --format %q (use json or markdown)\n", *format)
			return 2
		}

		var phase0Override []int
		if visited["phase0-prereqs"] {
			parsed, err := parseIssueCSV(*phase0PrereqsCSV)
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid --phase0-prereqs: %v\n", err)
				return 2
			}
			phase0Override = parsed
		}
		var phase2Override []int
		if visited["phase2-prereqs"] {
			parsed, err := parseIssueCSV(*phase2PrereqsCSV)
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: invalid --phase2-prereqs: %v\n", err)
				return 2
			}
			phase2Override = parsed
		}
		if visited["self-issue"] && *selfIssue < 0 {
			fmt.Fprintf(stderr, "factory-control: invalid --self-issue %d (must be >= 0)\n", *selfIssue)
			return 2
		}

		var policy factorycontrol.RolloutPolicy
		if strings.TrimSpace(*policyPath) != "" {
			raw, err := os.ReadFile(*policyPath)
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: read policy: %v\n", err)
				return 1
			}
			if err := json.Unmarshal(raw, &policy); err != nil {
				fmt.Fprintf(stderr, "factory-control: parse policy JSON: %v\n", err)
				return 1
			}
		}
		if visited["self-issue"] {
			policy.SelfIssue = *selfIssue
		}
		if visited["phase0-prereqs"] {
			policy.Phase0PrereqIssues = phase0Override
		}
		if visited["phase2-prereqs"] {
			policy.Phase2PrereqIssues = phase2Override
		}
		if visited["checklist-doc"] {
			policy.ChecklistDocPath = *checklistDoc
		}
		if visited["controller-flags-deployed"] {
			policy.Attestations.ControllerFlagsDeployed = *controllerFlagsDeployed
		}
		if visited["shadow-soak-verified"] {
			policy.Attestations.ShadowSoakVerified = *shadowSoakVerified
		}

		snap, err := loadRolloutSnapshot(context.Background(), *fixturePath, *repo, *apiURL, policy)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: %v\n", err)
			return 1
		}

		report, err := factorycontrol.AuditArchitectureGateRollout(snap, factorycontrol.RolloutAuditOptions{
			RootDir: *rootDir,
			Policy:  policy,
		})
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: rollout-audit: %v\n", err)
			if errors.Is(err, factorycontrol.ErrInvalidRolloutPolicy) {
				return 2
			}
			return 1
		}

		code := 0
		if *failOnConflicts && report.Summary.BlockingConflictsCount > 0 {
			code = 2
		}
		if fmtNorm == "markdown" || fmtNorm == "md" {
			rendered := factorycontrol.FormatRolloutAuditMarkdown(report)
			if *outputPath != "" {
				if err := os.WriteFile(*outputPath, []byte(rendered), 0o600); err != nil {
					fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
					return 1
				}
			}
			if _, err := io.WriteString(stdout, rendered); err != nil {
				fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
				return 1
			}
			return code
		}
		return writeJSONOutput(report, *outputPath, stdout, stderr, code)
	}

	var snap factorycontrol.Snapshot
	var err error

	if subcmd == "drill" && *fixturePath == "" && *repo == "" {
		snap = builtInCircuitBreakerDrill()
	} else {
		snap, err = loadSnapshot(context.Background(), *fixturePath, *repo, *apiURL)
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: %v\n", err)
			return 1
		}
	}

	if subcmd == "brief" {
		if *issueNum <= 0 {
			fmt.Fprintln(stderr, "factory-control: --issue N is required for brief")
			return 2
		}
		brief := factorycontrol.BuildFailureBrief(snap, *issueNum, factorycontrol.BriefOptions{
			MaxAttempts: *maxAttempts,
			MaxBytes:    *maxBytes,
		})
		var rendered string
		switch strings.ToLower(strings.TrimSpace(*format)) {
		case "markdown", "md":
			rendered = brief.Markdown
		case "json", "":
			raw, err := json.MarshalIndent(brief, "", "  ")
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: marshal brief: %v\n", err)
				return 1
			}
			rendered = string(raw) + "\n"
		default:
			fmt.Fprintf(stderr, "factory-control: unsupported --format %q (use json or markdown)\n", *format)
			return 2
		}
		if *outputPath != "" {
			if err := os.WriteFile(*outputPath, []byte(rendered), 0o600); err != nil {
				fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
				return 1
			}
		}
		if _, err := io.WriteString(stdout, rendered); err != nil {
			fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
			return 1
		}
		return 0
	}

	if subcmd == "migrate" {
		cfg := factorycontrol.DefaultConfig()
		cfg.EnableCapabilities = true
		report := factorycontrol.PlanMigration(snap, cfg)
		return writeJSONOutput(report, *outputPath, stdout, stderr, 0)
	}

	if subcmd == "spec-digest" {
		if *issueNum <= 0 {
			fmt.Fprintln(stderr, "factory-control: --issue N is required for spec-digest")
			return 2
		}
		iss, ok := findIssue(snap, *issueNum)
		if !ok {
			fmt.Fprintf(stderr, "factory-control: issue #%d not found in snapshot\n", *issueNum)
			return 1
		}
		var rawIDs []string
		if strings.TrimSpace(*adrIDsCSV) != "" {
			rawIDs = strings.Split(*adrIDsCSV, ",")
		}
		canonicalIDs := factorycontrol.CanonicalizeADRIDs(rawIDs)
		if canonicalIDs == nil {
			canonicalIDs = []string{}
		}
		opts := factorycontrol.ArchApprovalOptions{
			ADRRootDir: *rootDir,
		}
		adrDocs, missing, conflicts := factorycontrol.ResolveADRDocuments(iss, canonicalIDs, opts)
		adrDigest := ""
		code := 0
		if len(missing) > 0 || len(conflicts) > 0 {
			code = 2
		} else {
			adrDigest, _ = factorycontrol.ComputeADRDigest(canonicalIDs, adrDocs)
		}
		out := struct {
			Issue             int      `json:"issue"`
			SpecDigestSHA256  string   `json:"spec_digest_sha256"`
			ADRIDs            []string `json:"adr_ids"`
			ADRDigestSHA256   string   `json:"adr_digest_sha256"`
			MissingADRIDs     []string `json:"missing_adr_ids,omitempty"`
			ConflictingADRIDs []string `json:"conflicting_adr_ids,omitempty"`
		}{
			Issue:             iss.Number,
			SpecDigestSHA256:  factorycontrol.ComputeSpecDigest(iss),
			ADRIDs:            canonicalIDs,
			ADRDigestSHA256:   adrDigest,
			MissingADRIDs:     missing,
			ConflictingADRIDs: conflicts,
		}
		return writeJSONOutput(out, *outputPath, stdout, stderr, code)
	}

	if subcmd == "validate-arch-approval" {
		if *issueNum <= 0 {
			fmt.Fprintln(stderr, "factory-control: --issue N is required for validate-arch-approval")
			return 2
		}
		iss, ok := findIssue(snap, *issueNum)
		if !ok {
			fmt.Fprintf(stderr, "factory-control: issue #%d not found in snapshot\n", *issueNum)
			return 1
		}
		opts := factorycontrol.ArchApprovalOptions{
			ADRRootDir:              *rootDir,
			SpecAuthorIdentity:      *specAuthor,
			ExpectedReviewerGroup:   *expectedReviewerGroup,
			AllowHumanOwnerOverride: *allowHumanOwnerOverride,
			MaxArchReviewAttempts:   *maxArchReviewAttempts,
			OpenPR:                  factorycontrol.HasOpenTrustedPRForIssue(snap, iss.Number),
			HasMaterializedChildren: factorycontrol.HasMaterializedChildrenForIssue(snap, iss.Number),
		}
		res := factorycontrol.ValidateArchApproval(iss, opts)
		code := 0
		if res.GateRequired && !res.Approved {
			code = 2
		}
		return writeJSONOutput(res, *outputPath, stdout, stderr, code)
	}

	if subcmd == "validate-decomposition" {
		if *issueNum <= 0 {
			fmt.Fprintln(stderr, "factory-control: --issue N is required for validate-decomposition")
			return 2
		}
		parent, ok := findIssue(snap, *issueNum)
		if !ok {
			fmt.Fprintf(stderr, "factory-control: issue #%d not found in snapshot\n", *issueNum)
			return 1
		}
		var plan factorycontrol.DecompositionPlan
		if *planPath != "" {
			raw, err := os.ReadFile(*planPath)
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: read plan: %v\n", err)
				return 1
			}
			if err := json.Unmarshal(raw, &plan); err != nil {
				fmt.Fprintf(stderr, "factory-control: parse plan JSON: %v\n", err)
				return 1
			}
		} else if embedded := factorycontrol.ResolveDecompositionPlan(parent); embedded != nil {
			plan = *embedded
		} else {
			fmt.Fprintln(stderr, "factory-control: --plan FILE is required when issue has no embedded decomposition plan")
			return 2
		}
		opts := factorycontrol.ArchApprovalOptions{
			ADRRootDir:              *rootDir,
			SpecAuthorIdentity:      *specAuthor,
			ExpectedReviewerGroup:   *expectedReviewerGroup,
			AllowHumanOwnerOverride: *allowHumanOwnerOverride,
			MaxArchReviewAttempts:   *maxArchReviewAttempts,
			OpenPR:                  factorycontrol.HasOpenTrustedPRForIssue(snap, parent.Number),
			HasMaterializedChildren: factorycontrol.HasMaterializedChildrenForIssue(snap, parent.Number),
		}
		res := factorycontrol.ValidateDecompositionWithOptions(parent, plan, opts)
		code := 0
		if !res.Valid {
			code = 2
		}
		return writeJSONOutput(res, *outputPath, stdout, stderr, code)
	}

	if subcmd == "validate-completeness" {
		if *issueNum <= 0 {
			fmt.Fprintln(stderr, "factory-control: --issue N is required for validate-completeness")
			return 2
		}
		parent, ok := findIssue(snap, *issueNum)
		if !ok {
			fmt.Fprintf(stderr, "factory-control: issue #%d not found in snapshot\n", *issueNum)
			return 1
		}
		var report factorycontrol.CompletenessReport
		if *reportPath != "" {
			raw, err := os.ReadFile(*reportPath)
			if err != nil {
				fmt.Fprintf(stderr, "factory-control: read report: %v\n", err)
				return 1
			}
			if err := json.Unmarshal(raw, &report); err != nil {
				fmt.Fprintf(stderr, "factory-control: parse report JSON: %v\n", err)
				return 1
			}
		} else if reports := factorycontrol.ResolveCompletenessReports(parent); len(reports) > 0 {
			report = reports[len(reports)-1]
		} else {
			fmt.Fprintln(stderr, "factory-control: --report FILE is required when issue has no embedded completeness report")
			return 2
		}
		var expectedADRIDs []string
		if strings.TrimSpace(*adrIDsCSV) != "" {
			expectedADRIDs = strings.Split(*adrIDsCSV, ",")
		}
		res := factorycontrol.ValidateCompletenessReportWithOptions(parent, report, *headSHA, factorycontrol.CompletenessValidationOptions{
			ADRRootDir:                 *rootDir,
			ADRDir:                     *adrDir,
			ExpectedADRIDs:             expectedADRIDs,
			ExpectedADRDigest:          *expectedADRDigest,
			RequireArchitecturalChecks: *requireArchChecks,
		})
		code := 0
		if !res.Valid {
			code = 2
		}
		return writeJSONOutput(res, *outputPath, stdout, stderr, code)
	}

	cfg := factorycontrol.DefaultConfig()
	if *maxAttempts > 0 {
		cfg.MaxAttempts = *maxAttempts
	}
	cfg.EnableCapabilities = *enableCapabilities
	if *maxVerificationAttempts > 0 {
		cfg.MaxVerificationAttempts = *maxVerificationAttempts
	}
	if *maxFollowUpSlices > 0 {
		cfg.MaxFollowUpSlices = *maxFollowUpSlices
	}
	if *maxCapabilityExecutions > 0 {
		cfg.MaxCapabilityExecutions = *maxCapabilityExecutions
	}
	if *maxArchReviewAttempts > 0 {
		cfg.MaxArchReviewAttempts = *maxArchReviewAttempts
	}
	if strings.TrimSpace(*rootDir) != "" {
		cfg.ADRRootDir = *rootDir
	}

	decision, err := factorycontrol.Evaluate(snap, cfg)
	if err != nil {
		fmt.Fprintf(stderr, "factory-control: %v\n", err)
		return 1
	}

	var rendered string
	if *prometheus {
		rendered = factorycontrol.FormatPrometheus(decision.Metrics)
	} else {
		raw, err := json.MarshalIndent(decision, "", "  ")
		if err != nil {
			fmt.Fprintf(stderr, "factory-control: marshal decision: %v\n", err)
			return 1
		}
		rendered = string(raw) + "\n"
	}

	if *outputPath != "" {
		if err := os.WriteFile(*outputPath, []byte(rendered), 0o600); err != nil {
			fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
			return 1
		}
	}
	if _, err := io.WriteString(stdout, rendered); err != nil {
		fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
		return 1
	}

	if subcmd == "drill" {
		if decision.CircuitBreaker != "open" || decision.Action != "incident_triage" {
			fmt.Fprintf(stderr, "factory-control: circuit-breaker drill failed: breaker=%s action=%s\n",
				decision.CircuitBreaker, decision.Action)
			return 1
		}
		return 0
	}

	if *failOnOpen && decision.CircuitBreaker == "open" {
		return 2
	}
	return 0
}

func loadSnapshot(ctx context.Context, fixturePath, repo, apiURL string) (factorycontrol.Snapshot, error) {
	return loadSnapshotWithFetch(ctx, fixturePath, repo, apiURL, func(client *factorycontrol.GitHubClient) (factorycontrol.Snapshot, error) {
		return client.FetchSnapshot(ctx, repo)
	})
}

func loadRolloutSnapshot(ctx context.Context, fixturePath, repo, apiURL string, policy factorycontrol.RolloutPolicy) (factorycontrol.Snapshot, error) {
	return loadSnapshotWithFetch(ctx, fixturePath, repo, apiURL, func(client *factorycontrol.GitHubClient) (factorycontrol.Snapshot, error) {
		return client.FetchRolloutSnapshot(ctx, repo, policy)
	})
}

func loadSnapshotWithFetch(ctx context.Context, fixturePath, repo, apiURL string, fetch func(*factorycontrol.GitHubClient) (factorycontrol.Snapshot, error)) (factorycontrol.Snapshot, error) {
	if fixturePath != "" && repo != "" {
		return factorycontrol.Snapshot{}, errors.New("specify either --fixture or --repo, not both")
	}
	if fixturePath != "" {
		raw, err := os.ReadFile(fixturePath)
		if err != nil {
			return factorycontrol.Snapshot{}, fmt.Errorf("read fixture: %w", err)
		}
		var snap factorycontrol.Snapshot
		if err := json.Unmarshal(raw, &snap); err != nil {
			return factorycontrol.Snapshot{}, fmt.Errorf("parse fixture JSON: %w", err)
		}
		return snap, nil
	}
	if repo == "" {
		return factorycontrol.Snapshot{}, errors.New("one of --fixture or --repo is required")
	}
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(os.Getenv("GH_TOKEN"))
	}
	if token == "" && apiURL == "" {
		if out, err := exec.CommandContext(ctx, "gh", "auth", "token").Output(); err == nil {
			token = strings.TrimSpace(string(out))
		}
	}
	client := &factorycontrol.GitHubClient{
		BaseURL: apiURL,
		Token:   token,
	}
	return fetch(client)
}

func builtInCircuitBreakerDrill() factorycontrol.Snapshot {
	return factorycontrol.Snapshot{
		Repository: "synthetic/planfi-drill",
		MainRuns: []factorycontrol.WorkflowRun{
			{
				ID:         9001,
				Name:       "Contributor checks",
				Status:     "completed",
				Conclusion: "failure",
				HeadSHA:    "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
			},
		},
		Issues: []factorycontrol.Issue{
			{
				Number: 101,
				Title:  "Synthetic feature blocked during circuit-breaker drill",
				State:  "open",
				Labels: []string{"stage:ready", "mix:feature"},
			},
		},
	}
}

func findIssue(snap factorycontrol.Snapshot, number int) (factorycontrol.Issue, bool) {
	for _, iss := range snap.Issues {
		if iss.Number == number {
			return iss, true
		}
	}
	return factorycontrol.Issue{}, false
}

func writeJSONOutput(v any, outputPath string, stdout, stderr io.Writer, exitCode int) int {
	raw, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintf(stderr, "factory-control: marshal output: %v\n", err)
		return 1
	}
	rendered := string(raw) + "\n"
	if outputPath != "" {
		if err := os.WriteFile(outputPath, []byte(rendered), 0o600); err != nil {
			fmt.Fprintf(stderr, "factory-control: write output: %v\n", err)
			return 1
		}
	}
	if _, err := io.WriteString(stdout, rendered); err != nil {
		fmt.Fprintf(stderr, "factory-control: write stdout: %v\n", err)
		return 1
	}
	return exitCode
}

func parseIssueCSV(raw string) ([]int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	parts := strings.Split(trimmed, ",")
	out := make([]int, 0, len(parts))
	for _, p := range parts {
		tok := strings.TrimSpace(p)
		if tok == "" {
			continue
		}
		n, err := strconv.Atoi(tok)
		if err != nil || n <= 0 {
			return nil, fmt.Errorf("invalid issue number %q (expected positive integer)", tok)
		}
		out = append(out, n)
	}
	return out, nil
}

func printUsage(w io.Writer) {
	fmt.Fprintln(w, `Usage: factory-control <status|plan|drill|brief|validate-arch-approval|spec-digest|validate-decomposition|validate-completeness|migrate|repo-map|rollout-audit|evaluate-escalation|evaluate-retries|evaluate-capability-graph|arch-metrics> [flags]

Deterministic repo-local validators and offline diagnostics for the PlanFi software factory.
Live scheduling, dispatch, concurrency, and pool management are owned by the external orchestrator.

Commands:
  status                  Evaluate current circuit-breaker, work-mix, WIP, capability and telemetry state
  plan                    Select the next eligible factory action (incident_triage, resume_pr, merge_pr, review_pr, fix_pr, verify_capability, arch_review, revise_spec, review_decomposition, materialize_children, decompose_capability, dispatch_issue)
  drill                   Run the offline circuit-breaker drill proving red main blocks feature dispatch
  brief                   Generate a bounded failure-attempt handoff summary for a retry dispatch
  validate-arch-approval  Deterministically validate independent, digest-bound architecture approval for an issue
  spec-digest             Compute canonical SHA-256 spec and ADR digests for an issue
  validate-decomposition  Deterministically validate a capability decomposition plan against parent criteria and architecture approval
  validate-completeness   Deterministically validate a capability completeness report against parent criteria, approved ADR invariants, ADR digest, and head SHA
  migrate                 Run dry-run migration analysis for existing backlog issues
  repo-map                Generate a deterministic operation, handler, migration, and learnings map
  rollout-audit           Run a read-only, policy-driven architecture-gate rollout readiness and conflict audit
  evaluate-escalation     Run a read-only, evidence-bound review/CI escalation and P0 deadlock evaluation
  evaluate-retries        Run a read-only, bounded work-item retry, exempt-hold, quarantine, and P0 preemption evaluation
  evaluate-capability-graph  Replay a capability-graph/v1 fixture offline with zero network calls and deterministic JSON/Markdown output
  arch-metrics            Run a read-only architectural rework, contract churn, duplicate-primitive, and gate-latency evaluation

Flags:
  --fixture FILE                  Evaluate an offline JSON snapshot fixture (no network)
  --repo OWNER/REPO               Fetch live repository state via the GitHub REST API
  --api-url URL                   Override the GitHub REST API base URL
  --prometheus                    Output Prometheus text exposition format instead of JSON
  --max-attempts N                Maximum autonomous attempts before escalating (default 3)
  --enable-capabilities           Enable capability decomposition, dependency scheduling, and completeness verification
  --max-verification-attempts N   Maximum capability verification attempts before escalating (default 3)
  --max-follow-up-slices N        Maximum corrective follow-up slices per capability (default 5)
  --max-capability-executions N   Maximum cumulative worker executions per capability (default 25)
  --max-arch-review-attempts N    Maximum REVISE architecture review cycles before escalating (default 3)
  --spec-author ID                Spec author identity for independent reviewer validation
  --expected-reviewer-group GRP   Controller-asserted expected reviewer independence group
  --allow-human-owner-override    Allow OWNER human:<login> review to satisfy --expected-reviewer-group
  --adr-ids CSV                   Comma-separated ADR IDs for spec-digest or validate-completeness (e.g. ADR-0000,ADR-0003)
  --adr-dir DIR                   Explicit ADR directory override for validate-completeness (overrides <--root>/docs/adr)
  --expected-adr-digest SHA256    Optional expected planfi-adr-digest/v1 SHA-256 for validate-completeness
  --require-arch-checks           Require architectural verification checks even when zero ADRs are attached
  --policy FILE                   Path to a JSON policy file for rollout-audit, evaluate-escalation, or evaluate-retries
  --self-issue N                  Issue number excluded from rollout prerequisite checks (rollout-audit)
  --phase0-prereqs CSV            Comma-separated prerequisite issue numbers for phase0_prereqs (rollout-audit)
  --phase2-prereqs CSV            Comma-separated prerequisite issue numbers for phase2_enforce (rollout-audit)
  --checklist-doc FILE            Optional Markdown checklist document path for rollout-audit
  --controller-flags-deployed     Attest that external controller rollout flags are deployed (rollout-audit)
  --shadow-soak-verified          Attest that shadow-mode soak completed with zero false positives (rollout-audit)
  --fail-on-conflicts             Exit 2 when blocking rollout conflicts exist (rollout-audit)
  --epochs FILE                   Path to a JSON ControllerObservationExport file for evaluate-escalation or evaluate-retries
  --target KEY                    Optional target_key filter (e.g. issue-1016) for evaluate-retries
  --include-p0                    Include priority:p0 gate diagnostics in evaluate-escalation or evaluate-retries output
  --fail-on-deadlock              Exit 2 when evaluate-escalation confirms a priority:p0 deadlock
  --fail-on-quarantine            Exit 2 when evaluate-retries reports >= 1 quarantined work item
  --root DIR                      Repository root directory (default ".")
  --output FILE                   Write rendered output to FILE in addition to stdout
  --fail-on-open                  Exit 2 when the circuit breaker is open
  --issue N                       Target issue number for brief, validation, or evaluate-escalation subcommands
  --plan FILE                     Decomposition plan JSON file for validate-decomposition
  --report FILE                   Completeness report JSON file for validate-completeness
  --head-sha SHA                  Expected repository head commit SHA for validate-completeness
  --format FMT                    Output format for brief/repo-map/rollout-audit/evaluate-escalation/evaluate-retries: json or markdown (default json)
  --max-bytes N                   Maximum byte budget for brief Markdown (default 4096)`)
}
