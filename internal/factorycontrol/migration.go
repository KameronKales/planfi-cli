package factorycontrol

import (
	"fmt"
	"sort"
	"strings"
)

// MigrationCandidate describes the dry-run migration assessment of one issue.
type MigrationCandidate struct {
	Number          int      `json:"number"`
	Title           string   `json:"title"`
	State           string   `json:"state"`
	Stage           string   `json:"stage,omitempty"`
	Recommendation  string   `json:"recommendation"` // "migrate_to_capability", "keep_single_slice", "skip"
	SkipReason      string   `json:"skip_reason,omitempty"`
	Signals         []string `json:"signals,omitempty"`
	ActivePR        int      `json:"active_pr,omitempty"`
	AffectedDomains []string `json:"affected_domains,omitempty"`
}

// MigrationReport is the dry-run output for inspecting existing backlog tickets
// before enabling automatic capability decomposition.
type MigrationReport struct {
	Repository           string               `json:"repository"`
	DryRun               bool                 `json:"dry_run"`
	TotalInspected       int                  `json:"total_inspected"`
	RecommendedMigrate   int                  `json:"recommended_migrate"`
	RecommendedKeepSmall int                  `json:"recommended_keep_single_slice"`
	Skipped              int                  `json:"skipped"`
	Candidates           []MigrationCandidate `json:"candidates"`
}

// PlanMigration inspects open backlog issues in dry-run mode and identifies
// large multi-domain capabilities suitable for decomposition without disrupting
// active PRs, recreating merged work, or overriding needs-human decisions.
func PlanMigration(snap Snapshot, cfg Config) MigrationReport {
	cfg = normalizeConfig(cfg)
	openPRByIssue := mapOpenPRsByIssue(snap.PullRequests, snap.Repository)
	mergedPRByIssue := mapMergedPRsByIssue(snap.PullRequests)

	report := MigrationReport{
		Repository: snap.Repository,
		DryRun:     true,
	}

	issues := append([]Issue(nil), snap.Issues...)
	sort.Slice(issues, func(i, j int) bool { return issues[i].Number < issues[j].Number })

	for _, iss := range issues {
		report.TotalInspected++
		cand := MigrationCandidate{
			Number:          iss.Number,
			Title:           iss.Title,
			State:           iss.State,
			Stage:           issueStage(iss.Labels),
			AffectedDomains: issueDomains(iss, cfg.ContentionFiles),
		}

		if !isOpen(iss.State) {
			cand.Recommendation = "skip"
			cand.SkipReason = "issue is already closed"
			report.Skipped++
			report.Candidates = append(report.Candidates, cand)
			continue
		}
		if mergedPRByIssue[iss.Number] != nil {
			cand.Recommendation = "skip"
			cand.SkipReason = fmt.Sprintf("merged PR #%d already exists; do not recreate merged work", mergedPRByIssue[iss.Number].Number)
			report.Skipped++
			report.Candidates = append(report.Candidates, cand)
			continue
		}
		if openPR := openPRByIssue[iss.Number]; openPR != nil {
			cand.Recommendation = "skip"
			cand.ActivePR = openPR.Number
			cand.SkipReason = fmt.Sprintf("active in-flight PR #%d; do not disrupt active work", openPR.Number)
			report.Skipped++
			report.Candidates = append(report.Candidates, cand)
			continue
		}
		if hasLabel(iss.Labels, "needs-human") {
			cand.Recommendation = "skip"
			cand.SkipReason = "needs-human label active; do not override maintainer decision"
			report.Skipped++
			report.Candidates = append(report.Candidates, cand)
			continue
		}
		if hasLabel(iss.Labels, "incident") {
			cand.Recommendation = "skip"
			cand.SkipReason = "incident ticket"
			report.Skipped++
			report.Candidates = append(report.Candidates, cand)
			continue
		}
		if IsCapabilityIssue(iss) {
			cand.Recommendation = "skip"
			cand.SkipReason = "already tracked as a parent capability"
			report.Skipped++
			report.Candidates = append(report.Candidates, cand)
			continue
		}
		if sm := ResolveSliceMeta(iss); sm != nil && sm.ParentCapability > 0 {
			cand.Recommendation = "skip"
			cand.SkipReason = fmt.Sprintf("already a child slice of capability #%d", sm.ParentCapability)
			report.Skipped++
			report.Candidates = append(report.Candidates, cand)
			continue
		}

		// Evaluate structured scope assessment first if present.
		var signals []string
		if sa := ResolveScopeAssessment(iss); sa != nil {
			cls, reasons := AssessScope(*sa)
			if cls == ScopeMultiSliceCapability {
				signals = append(signals, reasons...)
			}
		}

		// Also inspect deterministic heuristic signals from issue text & domains.
		if len(cand.AffectedDomains) >= 3 {
			signals = append(signals, fmt.Sprintf("touches %d domains/contention files", len(cand.AffectedDomains)))
		}
		lower := strings.ToLower(iss.Title + "\n" + iss.Body)
		if strings.Contains(lower, "multi-year") && (strings.Contains(lower, "engine") || strings.Contains(lower, "drawdown")) {
			signals = append(signals, "multi-year financial engine scope")
		}
		if strings.Contains(lower, "state income tax") || strings.Contains(lower, "jurisdiction") {
			signals = append(signals, "jurisdiction-specific tax/regulatory rules")
		}
		if (strings.Contains(lower, "importer") || strings.Contains(lower, "importers")) &&
			(strings.Contains(lower, "brokerage") || strings.Contains(lower, "bank")) {
			signals = append(signals, "multiple external feed/institution importers")
		}
		if strings.Contains(lower, "equity compensation") && strings.Contains(lower, "real estate") {
			signals = append(signals, "multiple distinct household financial models")
		}

		if len(signals) > 0 {
			cand.Recommendation = "migrate_to_capability"
			cand.Signals = signals
			report.RecommendedMigrate++
		} else {
			cand.Recommendation = "keep_single_slice"
			report.RecommendedKeepSmall++
		}
		report.Candidates = append(report.Candidates, cand)
	}

	return report
}
