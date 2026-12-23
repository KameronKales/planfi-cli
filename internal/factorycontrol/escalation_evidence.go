package factorycontrol

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	// closingRefRe matches GitHub closing keywords referencing either a shorthand
	// #N issue or an explicit owner/repo#N issue. Digit boundaries are verified
	// explicitly so numeric prefixes (e.g. #104 vs #1040) never collide.
	closingRefRe = regexp.MustCompile(`(?i)\b(?:close|closes|closed|fix|fixes|fixed|resolve|resolves|resolved):?\s+(?:([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+))?#([1-9][0-9]*)(?:[^0-9]|$)`)

	reviewMetaMarkerRe = regexp.MustCompile(`(?s)<!--\s*planfi-review-meta\s*:\s*(\{.*?\})\s*-->`)
	htmlCommentRe      = regexp.MustCompile(`(?s)<!--.*?-->`)
	htmlCodeBlockRe    = regexp.MustCompile(`(?is)<(?:code|pre)\b[^>]*>.*?</(?:code|pre)>`)

	branchAttemptQualifiers = map[string]bool{
		"try":     true,
		"attempt": true,
		"retry":   true,
		"v":       true,
		"rc":      true,
		"phase":   true,
		"wave":    true,
		"part":    true,
		"step":    true,
		"rev":     true,
		"run":     true,
		"round":   true,
		"pass":    true,
		"pr":      true,
		"slice":   true,
		"epoch":   true,
	}

	branchIssuePrefixes = map[string]bool{
		"issue":  true,
		"gh":     true,
		"ticket": true,
	}
)

// PROwnershipResolution captures the canonical PR-to-issue attribution result
// for a single pull request.
type PROwnershipResolution struct {
	PRNumber              int
	Issues                []int
	Source                string
	Conflicting           bool
	ConflictIssues        []int
	ConflictReason        string
	UnverifiedLegacy      []int
	CrossRepo             bool
	Fork                  bool
	RepoIdentityKnown     bool
	ClosingRefsObserved   bool
	ClosingRefsIncomplete bool
	ClosingRefRepoUnknown bool
}

// OpeningReviewMetadata holds strictly parsed opening metadata lines from a
// review body (stopping at prose, blank lines, quotes, or code fences).
type OpeningReviewMetadata struct {
	Verdict             string
	VerdictCount        int
	IndependentReviewer string
	HeadSHA             string
	HeadSHAConflict     bool
	FailureClass        string
	MetaLinesParsed     int
}

// ResolvePROwnership determines canonical PR-to-issue ownership using:
//  1. Verified same-repository closing references (`Closes/Fixes/Resolves #N`
//     or `Closes owner/repo#N` matching snapshotRepo), ignoring fenced code
//     blocks, blockquotes, cross-repo refs, sibling mentions, and numeric prefixes.
//  2. Delimiter-bounded ownership branch tokens ONLY when closing refs are absent.
//
// Conflicting ownership facts (multiple closing refs, closing ref vs branch
// disagreement, multiple branch issue IDs, or explicit LinkedIssues disagreeing
// with closing ref/branch) are flagged with Conflicting=true so the evaluator
// holds affected issues for clarification.
func ResolvePROwnership(pr PullRequest, snapshotRepo string) PROwnershipResolution {
	res := PROwnershipResolution{PRNumber: pr.Number}
	repo := strings.TrimSpace(snapshotRepo)
	prRepo := strings.TrimSpace(pr.Repository)
	baseRepo := strings.TrimSpace(pr.BaseRepoFullName)
	headRepo := strings.TrimSpace(pr.HeadRepoFullName)

	// Verify repository / fork status.
	if repo != "" {
		if prRepo != "" && !strings.EqualFold(prRepo, repo) {
			res.CrossRepo = true
			return res
		}
		if baseRepo != "" && !strings.EqualFold(baseRepo, repo) {
			res.CrossRepo = true
			return res
		}
		if headRepo != "" && !strings.EqualFold(headRepo, repo) {
			res.Fork = true
			return res
		}
	}
	if headRepo != "" && baseRepo != "" && !strings.EqualFold(headRepo, baseRepo) {
		res.Fork = true
		return res
	}
	if repo != "" && headRepo != "" && baseRepo != "" &&
		strings.EqualFold(headRepo, repo) && strings.EqualFold(baseRepo, repo) {
		res.RepoIdentityKnown = true
	}

	var closingRefs []int
	hasObservedClosingRefsChannel := pr.ClosingRefs != nil || (pr.Observation != nil && pr.Observation.ClosingRefs != nil)
	if pr.Observation != nil && pr.Observation.ClosingRefs != nil {
		if collectionObservationComplete(pr.Observation.ClosingRefs) {
			res.ClosingRefsObserved = true
		} else {
			res.ClosingRefsIncomplete = true
		}
	}

	if hasObservedClosingRefsChannel {
		for _, ref := range pr.ClosingRefs {
			if ref.Issue <= 0 {
				continue
			}
			refRepo := strings.TrimSpace(ref.Repository)
			if refRepo != "" {
				if repo == "" || !strings.EqualFold(refRepo, repo) {
					continue
				}
				closingRefs = appendUniqueInt(closingRefs, ref.Issue)
				continue
			}
			if repo != "" && (strings.EqualFold(baseRepo, repo) || strings.EqualFold(prRepo, repo)) {
				closingRefs = appendUniqueInt(closingRefs, ref.Issue)
			} else {
				res.ClosingRefRepoUnknown = true
			}
		}
		sort.Ints(closingRefs)
	} else {
		closingRefs = extractSameRepoClosingRefs(pr.Body, repo)
	}
	branchRefs := extractOwnershipBranchIssues(pr.HeadRef)
	explicitRefs := uniqueSortedPositiveInts(pr.LinkedIssues)

	if len(closingRefs) > 1 {
		res.Conflicting = true
		res.Source = PROwnershipSourceConflicting
		res.ConflictIssues = unionSortedInts(closingRefs, branchRefs, explicitRefs)
		res.ConflictReason = "multiple_closing_refs"
		return res
	}

	if len(closingRefs) == 1 {
		owner := closingRefs[0]
		if len(branchRefs) > 0 && (len(branchRefs) > 1 || branchRefs[0] != owner) {
			res.Conflicting = true
			res.Source = PROwnershipSourceConflicting
			res.ConflictIssues = unionSortedInts(closingRefs, branchRefs, explicitRefs)
			res.ConflictReason = "closing_ref_branch_conflict"
			return res
		}
		if len(explicitRefs) > 0 && (len(explicitRefs) > 1 || explicitRefs[0] != owner) {
			res.Conflicting = true
			res.Source = PROwnershipSourceConflicting
			res.ConflictIssues = unionSortedInts(closingRefs, explicitRefs)
			res.ConflictReason = "closing_ref_linked_issues_conflict"
			return res
		}
		res.Issues = []int{owner}
		res.Source = PROwnershipSourceClosingRef
		return res
	}

	// Closing refs absent: fall back to delimiter-bounded ownership branch.
	if len(branchRefs) > 1 {
		res.Conflicting = true
		res.Source = PROwnershipSourceConflicting
		res.ConflictIssues = unionSortedInts(branchRefs, explicitRefs)
		res.ConflictReason = "multiple_branch_issue_refs"
		return res
	}
	if len(branchRefs) == 1 {
		owner := branchRefs[0]
		if len(explicitRefs) > 0 && (len(explicitRefs) > 1 || explicitRefs[0] != owner) {
			res.Conflicting = true
			res.Source = PROwnershipSourceConflicting
			res.ConflictIssues = unionSortedInts(branchRefs, explicitRefs)
			res.ConflictReason = "branch_linked_issues_conflict"
			return res
		}
		res.Issues = []int{owner}
		res.Source = PROwnershipSourceBranch
		return res
	}

	// Neither closing ref nor ownership branch found. Preserve any legacy
	// LinkedIssues only as an unverified potential-match signal for the new
	// evaluator so missing ownership evidence is never silently dropped.
	if len(explicitRefs) > 0 {
		res.UnverifiedLegacy = explicitRefs
	}
	return res
}

// extractSameRepoClosingRefs parses GitHub closing references from a PR body,
// ignoring fenced code blocks, quoted lines, cross-repo references, free-text
// sibling mentions, and numeric prefixes.
func extractSameRepoClosingRefs(body, snapshotRepo string) []int {
	if strings.TrimSpace(body) == "" {
		return nil
	}
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	var activeLines []string
	inFence := false
	fenceChar := byte(0)
	for _, raw := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			ch := trimmed[0]
			if !inFence {
				inFence = true
				fenceChar = ch
			} else if ch == fenceChar {
				inFence = false
				fenceChar = 0
			}
			continue
		}
		if inFence || strings.HasPrefix(trimmed, ">") {
			continue
		}
		activeLines = append(activeLines, raw)
	}

	cleaned := strings.Join(activeLines, "\n")
	cleaned = htmlCommentRe.ReplaceAllString(cleaned, " ")
	cleaned = htmlCodeBlockRe.ReplaceAllString(cleaned, " ")
	cleaned = stripInlineCodeSpans(cleaned)
	repo := strings.TrimSpace(snapshotRepo)
	var out []int
	for _, m := range closingRefRe.FindAllStringSubmatch(cleaned, -1) {
		if len(m) < 3 {
			continue
		}
		refRepo := strings.TrimSpace(m[1])
		if refRepo != "" {
			if repo == "" || !strings.EqualFold(refRepo, repo) {
				continue
			}
		}
		n, err := strconv.Atoi(m[2])
		if err != nil || n <= 0 {
			continue
		}
		out = appendUniqueInt(out, n)
	}
	sort.Ints(out)
	return out
}

// stripInlineCodeSpans removes CommonMark inline backtick code spans (single
// or multi-backtick) so documentation examples like `Closes #1040` are never
// mistaken for closing references.
func stripInlineCodeSpans(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	n := len(s)
	for i := 0; i < n; {
		if s[i] != '`' {
			b.WriteByte(s[i])
			i++
			continue
		}
		ticks := 0
		for i+ticks < n && s[i+ticks] == '`' {
			ticks++
		}
		// Find matching closing run of exact length `ticks`.
		j := i + ticks
		found := -1
		for j < n {
			if s[j] != '`' {
				j++
				continue
			}
			closeTicks := 0
			for j+closeTicks < n && s[j+closeTicks] == '`' {
				closeTicks++
			}
			if closeTicks == ticks {
				found = j
				break
			}
			j += closeTicks
		}
		if found >= 0 {
			b.WriteByte(' ')
			i = found + ticks
		} else {
			b.WriteString(s[i : i+ticks])
			i += ticks
		}
	}
	return b.String()
}

// extractOwnershipBranchIssues extracts positive issue numbers from a
// delimiter-bounded branch name (e.g. `refactor/issue-1040-foo`,
// `feat/escalation-1055`, `fix/1040-bug`, `feat/408-try-1`). Numeric prefixes
// and embedded digits (e.g. `c10`, `v2`, `issue1040`) are never matched.
func extractOwnershipBranchIssues(headRef string) []int {
	ref := strings.TrimSpace(headRef)
	if ref == "" {
		return nil
	}
	segments := strings.Split(ref, "/")

	// Pass 1: explicit issue-prefixed delimiter-bounded tokens (`issue-1040`,
	// `gh_1040`, `issue/1040`, `ticket-1040`).
	var explicit []int
	for segIdx, seg := range segments {
		toks := splitBranchTokens(seg)
		for i := 0; i < len(toks); i++ {
			low := strings.ToLower(toks[i])
			if !branchIssuePrefixes[low] {
				continue
			}
			if i+1 < len(toks) {
				if n, ok := parsePositiveIntToken(toks[i+1]); ok {
					explicit = appendUniqueInt(explicit, n)
					i++
				}
			} else if i == len(toks)-1 && segIdx+1 < len(segments) {
				nextToks := splitBranchTokens(segments[segIdx+1])
				if len(nextToks) > 0 {
					if n, ok := parsePositiveIntToken(nextToks[0]); ok {
						explicit = appendUniqueInt(explicit, n)
					}
				}
			}
		}
	}
	if len(explicit) > 0 {
		sort.Ints(explicit)
		return explicit
	}

	// Pass 2: positional delimiter-bounded issue tokens (whole numeric segment,
	// leading numeric token of a segment, or trailing numeric token of the last
	// segment not preceded by an attempt/version qualifier such as `try-1`).
	var positional []int
	for segIdx, seg := range segments {
		toks := splitBranchTokens(seg)
		if len(toks) == 0 {
			continue
		}
		if len(toks) == 1 {
			if n, ok := parsePositiveIntToken(toks[0]); ok {
				positional = appendUniqueInt(positional, n)
			}
			continue
		}
		if n, ok := parsePositiveIntToken(toks[0]); ok {
			positional = appendUniqueInt(positional, n)
			// Also detect adjacent leading numeric conflict like `1040-1041-fix`.
			if len(toks) > 1 {
				if n2, ok2 := parsePositiveIntToken(toks[1]); ok2 {
					positional = appendUniqueInt(positional, n2)
				}
			}
		}
		if segIdx == len(segments)-1 {
			lastIdx := len(toks) - 1
			if n, ok := parsePositiveIntToken(toks[lastIdx]); ok {
				prev := strings.ToLower(toks[lastIdx-1])
				if !branchAttemptQualifiers[prev] {
					positional = appendUniqueInt(positional, n)
				}
			}
		}
	}
	sort.Ints(positional)
	return positional
}

func splitBranchTokens(seg string) []string {
	return strings.FieldsFunc(seg, func(r rune) bool {
		return r == '-' || r == '_'
	})
}

func parsePositiveIntToken(tok string) (int, bool) {
	if tok == "" || tok[0] < '1' || tok[0] > '9' {
		return 0, false
	}
	for i := 0; i < len(tok); i++ {
		if tok[i] < '0' || tok[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(tok)
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}

// ParseOpeningReviewMetadata parses structured reviewer metadata exclusively
// from the opening metadata block of a review body. Parsing stops immediately
// at the first blank line, blockquote (`>`), code fence (``` / ~~~), or prose
// line so quoted/fenced/prose mentions of REQUEST_CHANGES or APPROVE are
// never misclassified as verdicts.
func ParseOpeningReviewMetadata(body string) OpeningReviewMetadata {
	var meta OpeningReviewMetadata
	if body == "" {
		return meta
	}
	normalized := strings.ReplaceAll(body, "\r\n", "\n")
	normalized = strings.ReplaceAll(normalized, "\r", "\n")

	for _, raw := range strings.Split(normalized, "\n") {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			break
		}
		if strings.HasPrefix(trimmed, ">") || strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~") {
			break
		}

		// Strip optional markdown bullet prefix (`- ` or `* `).
		line := trimmed
		if strings.HasPrefix(line, "- ") || strings.HasPrefix(line, "* ") {
			line = strings.TrimSpace(line[2:])
		}

		colonIdx := strings.IndexByte(line, ':')
		if colonIdx <= 0 {
			break
		}
		rawKey := strings.TrimSpace(line[:colonIdx])
		rawVal := strings.TrimSpace(line[colonIdx+1:])

		// Handle bold markers wrapping either `**Key**:` or `**Key:**`.
		hadBoldKey := strings.HasPrefix(rawKey, "**")
		key := strings.Trim(rawKey, "*` \t")
		if hadBoldKey && strings.HasPrefix(rawVal, "**") {
			rawVal = strings.TrimSpace(strings.TrimPrefix(rawVal, "**"))
		}
		val := stripWrappingCodeOrBold(rawVal)

		switch strings.ToLower(key) {
		case "verdict":
			upper := strings.ToUpper(strings.TrimSpace(val))
			if upper != "REQUEST_CHANGES" && upper != "APPROVE" {
				return meta
			}
			meta.VerdictCount++
			meta.Verdict = upper
			meta.MetaLinesParsed++
		case "independent-reviewer", "independent reviewer":
			if val == "" {
				return meta
			}
			meta.IndependentReviewer = val
			meta.MetaLinesParsed++
		case "reviewed commit", "reviewed-commit", "head", "head-sha", "head commit", "head-commit":
			if val == "" {
				return meta
			}
			if meta.HeadSHA != "" && !strings.EqualFold(meta.HeadSHA, val) {
				meta.HeadSHAConflict = true
			} else {
				meta.HeadSHA = val
			}
			meta.MetaLinesParsed++
		case "escalation-class", "failure-class":
			if val == "" {
				return meta
			}
			meta.FailureClass = strings.ToLower(strings.TrimSpace(val))
			meta.MetaLinesParsed++
		default:
			return meta
		}
	}
	return meta
}

func stripWrappingCodeOrBold(s string) string {
	v := strings.TrimSpace(s)
	for {
		if len(v) >= 2 && strings.HasPrefix(v, "`") && strings.HasSuffix(v, "`") {
			v = strings.TrimSpace(v[1 : len(v)-1])
			continue
		}
		if len(v) >= 4 && strings.HasPrefix(v, "**") && strings.HasSuffix(v, "**") {
			v = strings.TrimSpace(v[2 : len(v)-2])
			continue
		}
		break
	}
	return v
}

// EvaluateEscalationEvidence runs canonical PR-to-issue attribution and strict
// review verification against snap using policy, returning a deterministic
// factory-escalation/v1 report. Unknown decision counts are emitted as JSON
// null while verified counts may be reported separately as lower bounds.
func EvaluateEscalationEvidence(snap Snapshot, policy EscalationPolicy, targetIssues []int) (EscalationEvaluationReport, error) {
	if err := ValidateEscalationPolicy(policy); err != nil {
		return EscalationEvaluationReport{}, err
	}
	if snap.ControllerExport != nil && strings.TrimSpace(snap.ControllerExport.Schema) != "" &&
		snap.ControllerExport.Schema != ControllerObservationExportSchemaV1 {
		return EscalationEvaluationReport{}, fmt.Errorf("%w: unsupported controller export schema %q", ErrInvalidEscalationRecord, snap.ControllerExport.Schema)
	}

	repo := strings.TrimSpace(snap.Repository)
	snapMissing := collectSnapshotMissingEvidence(snap)

	issueByNum := make(map[int]Issue, len(snap.Issues))
	issueNums := make([]int, 0, len(snap.Issues))
	if len(targetIssues) > 0 {
		issueNums = uniqueSortedPositiveInts(targetIssues)
		for _, iss := range snap.Issues {
			if iss.Number > 0 {
				issueByNum[iss.Number] = iss
			}
		}
	} else {
		for _, iss := range snap.Issues {
			if iss.Number > 0 {
				issueByNum[iss.Number] = iss
				issueNums = appendUniqueInt(issueNums, iss.Number)
			}
		}
		sort.Ints(issueNums)
	}

	type attributedPR struct {
		pr         PullRequest
		resolution PROwnershipResolution
	}
	prsByIssue := make(map[int][]attributedPR)
	conflictsByIssue := make(map[int][]string)
	unverifiedLegacyByIssue := make(map[int][]int)

	sortedPRs := append([]PullRequest(nil), snap.PullRequests...)
	sort.Slice(sortedPRs, func(i, j int) bool {
		return sortedPRs[i].Number < sortedPRs[j].Number
	})

	for _, pr := range sortedPRs {
		res := ResolvePROwnership(pr, repo)
		if res.CrossRepo || res.Fork {
			continue
		}
		if res.Conflicting {
			if !isExplicitlyClosedOrMergedPR(pr) && !(pr.Draft != nil && *pr.Draft) &&
				!(strings.TrimSpace(pr.AuthorAssociation) != "" && !isExplicitlyTrustedAssociation(pr.AuthorAssociation)) {
				for _, num := range res.ConflictIssues {
					conflictsByIssue[num] = appendUniqueString(conflictsByIssue[num], fmt.Sprintf("pr_ownership_conflict:pr#%d:%s", pr.Number, res.ConflictReason))
					prsByIssue[num] = append(prsByIssue[num], attributedPR{pr: pr, resolution: res})
				}
			}
			continue
		}
		if len(res.Issues) == 1 {
			owner := res.Issues[0]
			prsByIssue[owner] = append(prsByIssue[owner], attributedPR{pr: pr, resolution: res})
			continue
		}
		if !res.ClosingRefsObserved && !isExplicitlyClosedOrMergedPR(pr) && !(pr.Draft != nil && *pr.Draft) &&
			!(strings.TrimSpace(pr.AuthorAssociation) != "" && !isExplicitlyTrustedAssociation(pr.AuthorAssociation)) {
			snapMissing = appendUniqueString(snapMissing, fmt.Sprintf("pr_closing_refs_incomplete:pr#%d", pr.Number))
		}
		for _, num := range res.UnverifiedLegacy {
			unverifiedLegacyByIssue[num] = appendUniqueInt(unverifiedLegacyByIssue[num], pr.Number)
		}
	}

	rows := make([]EscalationIssueRow, 0, len(issueNums))
	for _, issueNum := range issueNums {
		iss, issueObserved := issueByNum[issueNum]
		issueMissing := append([]string(nil), snapMissing...)
		if !issueObserved {
			issueMissing = append(issueMissing, "issue_observation_missing")
		}
		issueMissing = append(issueMissing, collectTargetMissingEvidence(iss.Observation, "issue")...)
		if iss.Repository != "" && repo != "" && !strings.EqualFold(strings.TrimSpace(iss.Repository), repo) {
			issueMissing = append(issueMissing, "issue_repository_mismatch")
		}
		for _, c := range conflictsByIssue[issueNum] {
			issueMissing = append(issueMissing, c)
		}
		for _, prNum := range unverifiedLegacyByIssue[issueNum] {
			issueMissing = append(issueMissing, fmt.Sprintf("pr_ownership_unverified:pr#%d", prNum))
		}

		row := EscalationIssueRow{
			Issue:             issueNum,
			Title:             iss.Title,
			Stage:             issueStageLabel(iss.Labels),
			Risk:              issueRiskLabel(iss.Labels),
			LinkedPRs:         []int{},
			LinkedOpenPRs:     []int{},
			CurrentHeadStatus: HeadStatusNone,
			RoutingAction:     EscalationActionNone,
			ReasonCode:        "no_active_pr",
			ReviewWaived:      false,
			PRs:               []EscalationPREvidenceRow{},
		}

		attrList := prsByIssue[issueNum]
		activeRows := make([]EscalationPREvidenceRow, 0)
		for _, item := range attrList {
			prRow, isActiveEligible := evaluatePREvidenceRow(item.pr, item.resolution, repo, issueNum, snap.ControllerExport, policy)
			row.LinkedPRs = appendUniqueInt(row.LinkedPRs, item.pr.Number)
			row.PRs = append(row.PRs, prRow)
			row.IgnoredUntrustedReviews += prRow.IgnoredUntrustedReviews

			if prRow.LifecycleStatus == PRLifecycleSuperseded {
				row.SupersededPRs = appendUniqueInt(row.SupersededPRs, item.pr.Number)
			}
			if prRow.LifecycleStatus == PRLifecycleUnknown {
				issueMissing = append(issueMissing, prRow.MissingEvidence...)
			}
			if isActiveEligible {
				row.LinkedOpenPRs = appendUniqueInt(row.LinkedOpenPRs, item.pr.Number)
				activeRows = append(activeRows, prRow)
			}
		}
		issueMissing = dedupeSortedStrings(issueMissing)
		sort.Ints(row.LinkedPRs)
		sort.Ints(row.LinkedOpenPRs)
		sort.Ints(row.SupersededPRs)

		hasConflict := len(conflictsByIssue[issueNum]) > 0
		switch {
		case hasConflict:
			row.EvidenceStatus = EvidenceStatusIndeterminate
			row.MissingEvidence = issueMissing
			row.CurrentHeadStatus = HeadStatusIndeterminate
			row.BounceCount = nil
			row.RoutingAction = EscalationActionHoldIncomplete
			row.ReasonCode = "conflicting_pr_ownership"

		case len(activeRows) == 0:
			epochObs := findControllerEpoch(snap.ControllerExport, repo, issueNum, nil)
			if epochObs != nil && epochObs.Epoch >= 0 {
				row.Epoch = intPtr(epochObs.Epoch)
				if epochObs.CorrectiveRetriesUsed >= 0 {
					row.CorrectiveRetriesUsed = intPtr(epochObs.CorrectiveRetriesUsed)
				}
			} else if epochObs == nil && controllerConfirmsInitialEpoch(snap.ControllerExport, repo) {
				row.Epoch = intPtr(0)
				row.CorrectiveRetriesUsed = intPtr(0)
			}
			if row.Epoch == nil {
				issueMissing = dedupeSortedStrings(append(issueMissing, "controller_epoch_unknown"))
			}
			if len(issueMissing) > 0 {
				row.EvidenceStatus = EvidenceStatusIndeterminate
				row.MissingEvidence = issueMissing
				row.CurrentHeadStatus = HeadStatusIndeterminate
				row.BounceCount = nil
				row.RoutingAction = EscalationActionHoldIncomplete
				row.ReasonCode = "missing_or_indeterminate_evidence"
			} else {
				row.EvidenceStatus = EvidenceStatusComplete
				row.CurrentHeadStatus = HeadStatusNone
				row.BounceCount = intPtr(0)
				row.RoutingAction = EscalationActionNone
				row.ReasonCode = "no_active_pr"
			}

		case len(activeRows) == 1:
			active := activeRows[0]
			combinedMissing := dedupeSortedStrings(append(append([]string(nil), issueMissing...), active.MissingEvidence...))
			row.ActivePR = intPtr(active.PRNumber)
			row.HeadSHA = active.HeadSHA
			row.Epoch = active.Epoch
			row.CorrectiveRetriesUsed = active.CorrectiveRetriesUsed
			row.FailureClass = active.FailureClass
			row.Warnings = append([]string(nil), active.Warnings...)

			if len(combinedMissing) > 0 {
				row.EvidenceStatus = EvidenceStatusIndeterminate
				row.MissingEvidence = combinedMissing
				row.CurrentHeadStatus = HeadStatusIndeterminate
				row.BounceCount = nil
				row.VerifiedBounceLowerBound = active.VerifiedRejectedHeadsLowerBound
				row.RoutingAction = EscalationActionHoldIncomplete
				row.ReasonCode = "missing_or_indeterminate_evidence"
			} else {
				row.EvidenceStatus = EvidenceStatusComplete
				row.CurrentHeadStatus = active.CurrentHeadStatus
				row.BounceCount = active.BounceCount
				row.RoutingAction = active.RoutingAction
				row.ReasonCode = active.ReasonCode
				if active.CurrentHeadStatus == HeadStatusChangesRequested && len(active.VerifiedReviewIDs) > 0 && active.Epoch != nil {
					attempt := 1
					if active.CorrectiveRetriesUsed != nil && *active.CorrectiveRetriesUsed >= 0 {
						attempt = *active.CorrectiveRetriesUsed + 1
					}
					actionKey := BuildEscalationActionKey(repo, issueNum, intPtr(active.PRNumber), *active.Epoch, attempt, active.HeadSHA, active.RoutingAction)
					row.ActionKey = actionKey
					prov := &EscalationProvenance{
						Schema:             FactoryEscalationSchemaV1,
						Repository:         repo,
						Issue:              issueNum,
						PR:                 intPtr(active.PRNumber),
						PRNumbers:          []int{active.PRNumber},
						HeadSHA:            active.HeadSHA,
						Epoch:              active.Epoch,
						PolicyVersion:      policy.PolicyVersion,
						FailureClass:       active.FailureClass,
						RoutingAction:      active.RoutingAction,
						ReasonCode:         active.ReasonCode,
						ActionKey:          actionKey,
						ReviewIDs:          append([]int64(nil), active.VerifiedReviewIDs...),
						CIAttempts:         append([]CIAttemptEvidence(nil), active.CIAttempts...),
						ActionableFindings: SanitizeActionableFindings(active.ActionableFindings, DefaultMaxProvenanceFindings, DefaultMaxProvenanceFindingBytes),
						ReviewWaived:       false,
					}
					if prov.ReviewIDs == nil {
						prov.ReviewIDs = []int64{}
					}
					if prov.CIAttempts == nil {
						prov.CIAttempts = []CIAttemptEvidence{}
					}
					row.Provenance = prov
				}
			}

		default:
			// Two or more simultaneously active PRs: tracked as separate PR rows,
			// requiring an explicit target before dispatch.
			combinedMissing := append([]string(nil), issueMissing...)
			combinedMissing = append(combinedMissing, "explicit_pr_target_required")
			row.ActivePR = nil
			row.RequiresExplicitTarget = true
			row.EvidenceStatus = EvidenceStatusIndeterminate
			row.MissingEvidence = dedupeSortedStrings(combinedMissing)
			row.CurrentHeadStatus = HeadStatusIndeterminate
			row.BounceCount = nil
			row.RoutingAction = EscalationActionHoldIncomplete
			row.ReasonCode = "ambiguous_active_pr_target"
			row.Warnings = appendUniqueString(row.Warnings, "multiple_active_prs")
		}

		rows = append(rows, row)
	}

	return EscalationEvaluationReport{
		Schema:        FactoryEscalationSchemaV1,
		DryRun:        true,
		Repository:    repo,
		PolicyVersion: policy.PolicyVersion,
		Policy:        policy,
		Issues:        rows,
	}, nil
}

func evaluatePREvidenceRow(
	pr PullRequest,
	ownership PROwnershipResolution,
	repo string,
	issueNum int,
	export *ControllerObservationExport,
	policy EscalationPolicy,
) (EscalationPREvidenceRow, bool) {
	rawState := strings.ToLower(strings.TrimSpace(pr.State))
	state := ""
	lifecycle := PRLifecycleUnknown
	switch {
	case rawState == "open" && pr.Merged:
		// Contradictory open + merged state cannot establish lifecycle.
		state = rawState
		lifecycle = PRLifecycleUnknown
	case rawState == "merged" || (pr.Merged && (rawState == "" || rawState == "closed")):
		state = "merged"
		lifecycle = PRLifecycleMerged
	case rawState == "closed":
		state = "closed"
		lifecycle = PRLifecycleSuperseded
	case rawState == "open":
		state = "open"
		lifecycle = PRLifecycleActive
	default:
		state = rawState
		lifecycle = PRLifecycleUnknown
	}

	prNumCopy := pr.Number
	epochObs := findControllerEpoch(export, repo, issueNum, &prNumCopy)
	if state == "open" && epochObs != nil && epochObs.Reopened {
		lifecycle = PRLifecycleReopened
	}

	row := EscalationPREvidenceRow{
		PRNumber:             pr.Number,
		State:                state,
		Merged:               pr.Merged || state == "merged",
		Draft:                pr.Draft,
		HeadRef:              pr.HeadRef,
		HeadSHA:              strings.ToLower(strings.TrimSpace(pr.HeadSHA)),
		OwnershipSource:      ownership.Source,
		LifecycleStatus:      lifecycle,
		EvidenceStatus:       EvidenceStatusComplete,
		CurrentHeadStatus:    HeadStatusNone,
		CurrentHeadReviewIDs: []int64{},
		VerifiedReviewIDs:    []int64{},
		CIAttempts:           []CIAttemptEvidence{},
	}

	if epochObs != nil && epochObs.Epoch >= 0 {
		row.Epoch = intPtr(epochObs.Epoch)
		if epochObs.CorrectiveRetriesUsed >= 0 {
			row.CorrectiveRetriesUsed = intPtr(epochObs.CorrectiveRetriesUsed)
		}
	} else if epochObs == nil && controllerConfirmsInitialEpoch(export, repo) {
		row.Epoch = intPtr(0)
		row.CorrectiveRetriesUsed = intPtr(0)
	}

	// Unobserved or contradictory PR lifecycle state cannot be assumed closed.
	if lifecycle == PRLifecycleUnknown {
		row.EvidenceStatus = EvidenceStatusIndeterminate
		row.MissingEvidence = []string{"pr_state_unknown"}
		row.CurrentHeadStatus = HeadStatusIndeterminate
		row.BounceCount = nil
		row.RoutingAction = EscalationActionHoldIncomplete
		row.ReasonCode = "missing_or_indeterminate_evidence"
		return row, false
	}

	// Closed or merged PRs are preserved strictly as history.
	if state != "open" {
		row.BounceCount = intPtr(0)
		row.RoutingAction = EscalationActionNone
		row.ReasonCode = "pr_history_" + state
		return row, false
	}

	// Draft PRs (explicitly observed draft=true) are ignored.
	if pr.Draft != nil && *pr.Draft {
		row.BounceCount = intPtr(0)
		row.RoutingAction = EscalationActionNone
		row.ReasonCode = "draft_pr_ignored"
		row.Warnings = appendUniqueString(row.Warnings, "draft_pr_ignored")
		return row, false
	}

	// Explicitly untrusted PR author is ignored.
	if strings.TrimSpace(pr.AuthorAssociation) != "" && !isExplicitlyTrustedAssociation(pr.AuthorAssociation) {
		row.BounceCount = intPtr(0)
		row.RoutingAction = EscalationActionNone
		row.ReasonCode = "untrusted_pr_author_ignored"
		row.Warnings = appendUniqueString(row.Warnings, "untrusted_pr_author_ignored")
		return row, false
	}

	var missing []string
	if ownership.Conflicting {
		missing = append(missing, "pr_ownership_conflict:"+ownership.ConflictReason)
	}
	if !ownership.RepoIdentityKnown {
		missing = append(missing, "pr_repo_identity_unknown")
	}
	if ownership.ClosingRefRepoUnknown {
		missing = append(missing, "pr_closing_ref_repo_unknown")
	}
	if pr.Observation == nil || pr.Observation.ClosingRefs == nil {
		missing = append(missing, "pr_closing_refs_incomplete")
	}
	if pr.Draft == nil {
		missing = append(missing, "pr_draft_status_unknown")
	}
	if strings.TrimSpace(pr.Author) == "" {
		missing = append(missing, "pr_author_unknown")
	}
	if strings.TrimSpace(pr.AuthorAssociation) == "" {
		missing = append(missing, "pr_author_trust_unknown")
	}
	if !isFullCommitSHA(pr.HeadSHA) {
		missing = append(missing, "pr_head_sha_invalid")
	}
	if pr.Observation == nil || pr.Observation.Reviews == nil {
		missing = append(missing, "pr_reviews_incomplete")
	}
	missing = append(missing, collectTargetMissingEvidence(pr.Observation, "pr")...)
	if row.Epoch == nil {
		missing = append(missing, "controller_epoch_unknown")
	}

	// Establish PR eligibility before promoting any reviews to verified IDs or
	// lower bounds: an unobserved draft flag, unverified repo/ownership, or
	// unknown PR author trust could resolve to an ignored PR with true count 0.
	prEligible := !ownership.Conflicting &&
		ownership.RepoIdentityKnown &&
		!ownership.ClosingRefRepoUnknown &&
		ownership.ClosingRefsObserved &&
		!ownership.ClosingRefsIncomplete &&
		pr.Draft != nil && !*pr.Draft &&
		strings.TrimSpace(pr.Author) != "" &&
		isExplicitlyTrustedAssociation(pr.AuthorAssociation) &&
		isFullCommitSHA(pr.HeadSHA)

	ackReviewIDs := map[int64]bool{}
	if epochObs != nil {
		for _, id := range epochObs.AcknowledgedReviewIDs {
			ackReviewIDs[id] = true
		}
	}

	type verifiedReview struct {
		id           int64
		author       string
		commitSHA    string
		verdict      string
		failureClass string
		findings     []string
		timestamp    time.Time
	}

	seenByID := map[int64]verifiedReview{}
	verifiedList := make([]verifiedReview, 0, len(pr.Reviews))

	for _, rev := range pr.Reviews {
		rawState := strings.ToUpper(strings.TrimSpace(rev.State))
		if rawState == "" {
			upperVerdict := strings.ToUpper(strings.TrimSpace(rev.Verdict))
			if upperVerdict == "PENDING" || upperVerdict == "DISMISSED" {
				rawState = upperVerdict
			}
		}

		// Ignore pending and dismissed reviews.
		if rawState == "PENDING" {
			row.IgnoredReviews = append(row.IgnoredReviews, IgnoredReviewRecord{
				ReviewID:          rev.ID,
				Author:            rev.Author,
				AuthorAssociation: rev.AuthorAssociation,
				State:             rawState,
				Reason:            "pending_review",
			})
			continue
		}
		if rawState == "DISMISSED" {
			row.IgnoredReviews = append(row.IgnoredReviews, IgnoredReviewRecord{
				ReviewID:          rev.ID,
				Author:            rev.Author,
				AuthorAssociation: rev.AuthorAssociation,
				State:             rawState,
				Reason:            "dismissed_review",
			})
			continue
		}

		if rawState == "" || (rawState != "APPROVED" && rawState != "CHANGES_REQUESTED" && rawState != "COMMENTED") {
			missing = append(missing, "review_state_unknown")
			continue
		}

		// Parse opening metadata block before actor/trust checks so an ordinary
		// verdictless COMMENTED observation is cleanly ignored without
		// suppressing a verified decision.
		meta := ParseOpeningReviewMetadata(rev.Body)
		if rawState == "COMMENTED" && meta.VerdictCount == 0 {
			row.IgnoredReviews = append(row.IgnoredReviews, IgnoredReviewRecord{
				ReviewID:          rev.ID,
				Author:            rev.Author,
				AuthorAssociation: rev.AuthorAssociation,
				State:             rawState,
				Reason:            "comment_without_verdict",
			})
			continue
		}

		// From this point on the review is a potential verdict: ignore known
		// untrusted accounts and require authenticated actor + trust otherwise.
		if strings.TrimSpace(rev.AuthorAssociation) != "" && !isExplicitlyTrustedAssociation(rev.AuthorAssociation) {
			row.IgnoredUntrustedReviews++
			row.IgnoredReviews = append(row.IgnoredReviews, IgnoredReviewRecord{
				ReviewID:          rev.ID,
				Author:            rev.Author,
				AuthorAssociation: rev.AuthorAssociation,
				State:             rawState,
				Reason:            "untrusted_reviewer",
			})
			continue
		}
		if strings.TrimSpace(rev.Author) == "" {
			missing = append(missing, "review_actor_unknown")
			continue
		}
		if strings.TrimSpace(rev.AuthorAssociation) == "" {
			missing = append(missing, "review_trust_unknown")
			continue
		}

		if rev.ID <= 0 {
			missing = append(missing, "review_id_missing")
			continue
		}

		apiSHA, shaErr := resolveReviewAPICommitSHA(rev)
		if shaErr != "" {
			missing = append(missing, shaErr)
			continue
		}

		if meta.VerdictCount > 1 {
			missing = append(missing, "multiple_verdict_headers")
			continue
		}
		if meta.HeadSHAConflict {
			missing = append(missing, "review_head_header_mismatch")
			continue
		}
		if meta.HeadSHA != "" && (!isFullCommitSHA(meta.HeadSHA) || !strings.EqualFold(meta.HeadSHA, apiSHA)) {
			missing = append(missing, "review_head_header_mismatch")
			continue
		}

		resolvedVerdict := ""
		switch rawState {
		case "CHANGES_REQUESTED":
			if meta.Verdict == "APPROVE" {
				missing = append(missing, "contradictory_review_verdict")
				continue
			}
			resolvedVerdict = "REQUEST_CHANGES"
		case "APPROVED":
			if meta.Verdict == "REQUEST_CHANGES" {
				missing = append(missing, "contradictory_review_verdict")
				continue
			}
			resolvedVerdict = "APPROVE"
		case "COMMENTED":
			resolvedVerdict = meta.Verdict
		}
		if resolvedVerdict == "" {
			continue
		}

		// Deduplicate by upstream review ID.
		ts := rev.CreatedAt
		if rev.SubmittedAt != nil && !rev.SubmittedAt.IsZero() {
			ts = *rev.SubmittedAt
		}
		fc := resolveReviewFailureClass(rev, meta)
		findings := extractReviewFindings(rev)

		vr := verifiedReview{
			id:           rev.ID,
			author:       strings.TrimSpace(rev.Author),
			commitSHA:    apiSHA,
			verdict:      resolvedVerdict,
			failureClass: fc,
			findings:     findings,
			timestamp:    ts,
		}

		if prev, exists := seenByID[rev.ID]; exists {
			if prev.verdict != vr.verdict || prev.commitSHA != vr.commitSHA || !strings.EqualFold(prev.author, vr.author) {
				missing = append(missing, fmt.Sprintf("conflicting_duplicate_review_id:%d", rev.ID))
			}
			continue
		}
		seenByID[rev.ID] = vr
		verifiedList = append(verifiedList, vr)
	}

	sort.Slice(verifiedList, func(i, j int) bool {
		if !verifiedList[i].timestamp.Equal(verifiedList[j].timestamp) {
			return verifiedList[i].timestamp.Before(verifiedList[j].timestamp)
		}
		return verifiedList[i].id < verifiedList[j].id
	})

	prHeadLower := strings.ToLower(strings.TrimSpace(pr.HeadSHA))
	rejectedHeadsSet := map[string]bool{}
	var rejectedHeads []string
	var currentHeadReviewIDs []int64
	var staleHeadReviewIDs []int64
	var allBlockingReviewIDs []int64
	var currentHeadFindings []string
	currentHeadFailureClass := ""
	currentHeadLatestVerdict := ""

	for _, vr := range verifiedList {
		if ackReviewIDs[vr.id] {
			continue
		}
		if epochObs != nil && epochObs.EpochStartedAt != nil && !vr.timestamp.IsZero() && !vr.timestamp.After(*epochObs.EpochStartedAt) {
			continue
		}

		isCurrentHead := prHeadLower != "" && vr.commitSHA == prHeadLower
		if isCurrentHead {
			currentHeadLatestVerdict = vr.verdict
			currentHeadReviewIDs = appendUniqueInt64(currentHeadReviewIDs, vr.id)
		}

		if vr.verdict == "REQUEST_CHANGES" {
			allBlockingReviewIDs = appendUniqueInt64(allBlockingReviewIDs, vr.id)
			if !rejectedHeadsSet[vr.commitSHA] {
				rejectedHeadsSet[vr.commitSHA] = true
				rejectedHeads = append(rejectedHeads, vr.commitSHA)
			}
			if isCurrentHead {
				currentHeadFindings = append(currentHeadFindings, vr.findings...)
				currentHeadFailureClass = mergeFailureClass(currentHeadFailureClass, vr.failureClass)
			} else {
				staleHeadReviewIDs = appendUniqueInt64(staleHeadReviewIDs, vr.id)
			}
		}
	}

	sort.Strings(rejectedHeads)
	sortInt64s(currentHeadReviewIDs)
	sortInt64s(staleHeadReviewIDs)
	sortInt64s(allBlockingReviewIDs)

	distinctRejectedHeads := 0
	if prEligible {
		if currentHeadReviewIDs != nil {
			row.CurrentHeadReviewIDs = currentHeadReviewIDs
		}
		if allBlockingReviewIDs != nil {
			row.VerifiedReviewIDs = allBlockingReviewIDs
		}
		row.RejectedHeadSHAs = rejectedHeads
		row.StaleHeadReviewIDs = staleHeadReviewIDs
		row.ActionableFindings = SanitizeActionableFindings(currentHeadFindings, DefaultMaxProvenanceFindings, DefaultMaxProvenanceFindingBytes)
		distinctRejectedHeads = len(rejectedHeads)
	}

	missing = dedupeSortedStrings(missing)

	if len(missing) > 0 {
		row.EvidenceStatus = EvidenceStatusIndeterminate
		row.MissingEvidence = missing
		row.CurrentHeadStatus = HeadStatusIndeterminate
		row.BounceCount = nil
		if prEligible {
			row.VerifiedRejectedHeadsLowerBound = distinctRejectedHeads
		}
		row.RoutingAction = EscalationActionHoldIncomplete
		row.ReasonCode = "missing_or_indeterminate_evidence"
		return row, true
	}

	row.EvidenceStatus = EvidenceStatusComplete
	row.BounceCount = intPtr(distinctRejectedHeads)

	switch currentHeadLatestVerdict {
	case "APPROVE":
		row.CurrentHeadStatus = HeadStatusApproved
		row.RoutingAction = EscalationActionNone
		row.ReasonCode = "current_head_approved"
	case "REQUEST_CHANGES":
		row.CurrentHeadStatus = HeadStatusChangesRequested
		if currentHeadFailureClass == "" {
			currentHeadFailureClass = FailureClassImplementationDefect
		}
		row.FailureClass = currentHeadFailureClass
		row.RoutingAction, row.ReasonCode = routeVerifiedReviewRejection(currentHeadFailureClass, distinctRejectedHeads, policy)
	default:
		// Current head has no verdict yet: even if a prior head was rejected,
		// a stale prior-head rejection NEVER triggers a fresh retry on a
		// pending new head.
		row.CurrentHeadStatus = HeadStatusPendingReview
		row.RoutingAction = EscalationActionAwaitReview
		row.ReasonCode = "awaiting_current_head_review"
	}

	return row, true
}

func routeVerifiedReviewRejection(failureClass string, distinctRejectedHeads int, policy EscalationPolicy) (string, string) {
	switch failureClass {
	case FailureClassProductOrFinancialAmbiguity:
		return EscalationActionEscalateNeedsHuman, "product_or_financial_ambiguity_human_gate"
	case FailureClassSecurityOrIrreversibleGate:
		return EscalationActionEscalateNeedsHuman, "security_or_irreversible_human_gate"
	case FailureClassInfraOrQuotaTransient:
		return EscalationActionRetryTransient, "infra_or_quota_transient_retry"
	}
	if distinctRejectedHeads <= policy.MaxCorrectiveRetries {
		return EscalationActionCorrectiveRetry, "bounded_corrective_retry"
	}
	if distinctRejectedHeads <= policy.MaxCorrectiveRetries+policy.MaxAdjudicationCycles {
		return EscalationActionRouteAdjudicator, "adjudicator_review_required"
	}
	return EscalationActionEscalateNeedsHuman, "retry_and_adjudication_budget_exhausted"
}

func resolveReviewAPICommitSHA(rev ReviewComment) (string, string) {
	cID := strings.TrimSpace(rev.CommitID)
	hSHA := strings.TrimSpace(rev.HeadSHA)
	if cID != "" && hSHA != "" && !strings.EqualFold(cID, hSHA) {
		return "", "review_commit_sha_conflict"
	}
	sha := cID
	if sha == "" {
		sha = hSHA
	}
	if !isFullCommitSHA(sha) {
		return "", "review_commit_sha_invalid"
	}
	return strings.ToLower(sha), ""
}

func resolveReviewFailureClass(rev ReviewComment, meta OpeningReviewMetadata) string {
	if fc := strings.ToLower(strings.TrimSpace(rev.FailureClass)); fc != "" && IsValidFailureClass(fc) {
		return fc
	}
	if fc := strings.ToLower(strings.TrimSpace(meta.FailureClass)); fc != "" && IsValidFailureClass(fc) {
		return fc
	}
	if m := reviewMetaMarkerRe.FindStringSubmatch(rev.Body); len(m) == 2 {
		var payload struct {
			FailureClass string `json:"failure_class"`
		}
		if err := json.Unmarshal([]byte(m[1]), &payload); err == nil {
			fc := strings.ToLower(strings.TrimSpace(payload.FailureClass))
			if fc != "" && IsValidFailureClass(fc) {
				return fc
			}
		}
	}
	return FailureClassImplementationDefect
}

func mergeFailureClass(existing, incoming string) string {
	rank := func(fc string) int {
		switch fc {
		case FailureClassSecurityOrIrreversibleGate:
			return 5
		case FailureClassProductOrFinancialAmbiguity:
			return 4
		case FailureClassImplementationDefect:
			return 3
		case FailureClassCIOrTestDefect:
			return 2
		case FailureClassInfraOrQuotaTransient:
			return 1
		default:
			return 0
		}
	}
	if rank(incoming) >= rank(existing) {
		return incoming
	}
	return existing
}

func extractReviewFindings(rev ReviewComment) []string {
	var out []string
	for _, f := range rev.Findings {
		loc := strings.TrimSpace(f.File)
		if loc != "" && f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", loc, f.Line)
		}
		msg := strings.TrimSpace(f.FailureMode)
		if loc != "" && msg != "" {
			out = append(out, loc+" — "+msg)
		} else if msg != "" {
			out = append(out, msg)
		}
	}
	if len(out) == 0 && strings.TrimSpace(rev.Body) != "" {
		for _, f := range parseFindingsFromBody(rev.Body) {
			if strings.TrimSpace(f.FailureMode) != "" {
				out = append(out, f.FailureMode)
			}
		}
	}
	return out
}

// CompareLegacyVsCanonicalAttribution reproduces the legacy substring PR
// attribution (`strings.Contains(pr.Body, "#N") || strings.Contains(pr.Title, "#N")`)
// alongside canonical EvaluateEscalationEvidence for issueNumbers and identifies
// the first divergent issue/PR association.
func CompareLegacyVsCanonicalAttribution(snap Snapshot, policy EscalationPolicy, issueNumbers []int) (AttributionComparison, EscalationEvaluationReport, error) {
	report, err := EvaluateEscalationEvidence(snap, policy, issueNumbers)
	if err != nil {
		return AttributionComparison{}, EscalationEvaluationReport{}, err
	}

	rowByIssue := make(map[int]EscalationIssueRow, len(report.Issues))
	for _, r := range report.Issues {
		rowByIssue[r.Issue] = r
	}

	openPRs := make([]PullRequest, 0, len(snap.PullRequests))
	for _, pr := range snap.PullRequests {
		if isOpen(pr.State) {
			openPRs = append(openPRs, pr)
		}
	}
	sort.Slice(openPRs, func(i, j int) bool {
		return openPRs[i].Number < openPRs[j].Number
	})

	repo := strings.TrimSpace(snap.Repository)
	comp := AttributionComparison{
		Issues:          append([]int(nil), issueNumbers...),
		LegacyCounts:    make([]int, len(issueNumbers)),
		CanonicalCounts: make([]*int, len(issueNumbers)),
	}

	for idx, issueNum := range issueNumbers {
		// Legacy substring counter: matches any open PR whose body or title
		// contains "#<issueNum>" (reproducing RC-1 cross-PR sibling and numeric
		// prefix contamination) and counts distinct blocked commits across all
		// matched open PRs.
		needle := fmt.Sprintf("#%d", issueNum)
		legacyBlockedCommits := map[string]bool{}
		for _, pr := range openPRs {
			legacyMatch := strings.Contains(pr.Body, needle) || strings.Contains(pr.Title, needle)
			own := ResolvePROwnership(pr, repo)
			canonicalMatch := len(own.Issues) == 1 && own.Issues[0] == issueNum && !own.CrossRepo && !own.Fork

			if legacyMatch != canonicalMatch && comp.FirstDivergence == nil {
				var canonicalOwner *int
				if len(own.Issues) == 1 {
					canonicalOwner = intPtr(own.Issues[0])
				}
				reason := "legacy_substring_match_without_canonical_ownership"
				if canonicalMatch && !legacyMatch {
					reason = "canonical_ownership_missed_by_legacy_substring"
				}
				comp.FirstDivergence = &AttributionDivergence{
					Issue:               issueNum,
					PR:                  pr.Number,
					LegacyMatched:       legacyMatch,
					CanonicalMatched:    canonicalMatch,
					CanonicalOwnerIssue: canonicalOwner,
					Reason:              reason,
				}
			}

			if !legacyMatch {
				continue
			}
			for _, rev := range pr.Reviews {
				upperState := strings.ToUpper(strings.TrimSpace(rev.State))
				upperVerdict := strings.ToUpper(strings.TrimSpace(rev.Verdict))
				upperBody := strings.ToUpper(rev.Body)
				if upperState == "CHANGES_REQUESTED" ||
					upperVerdict == "REQUEST_CHANGES" || upperVerdict == "CHANGES_REQUESTED" ||
					strings.Contains(upperBody, "REQUEST_CHANGES") || strings.Contains(upperBody, "REQUEST CHANGES") {
					commitKey := rev.CommitID
					if commitKey == "" {
						commitKey = rev.HeadSHA
					}
					if commitKey == "" {
						commitKey = pr.HeadSHA
					}
					legacyBlockedCommits[fmt.Sprintf("pr#%d:%s", pr.Number, strings.ToLower(strings.TrimSpace(commitKey)))] = true
				}
			}
		}
		comp.LegacyCounts[idx] = len(legacyBlockedCommits)
		if r, ok := rowByIssue[issueNum]; ok {
			comp.CanonicalCounts[idx] = r.BounceCount
		}
	}

	return comp, report, nil
}

func collectSnapshotMissingEvidence(snap Snapshot) []string {
	var missing []string
	repo := strings.TrimSpace(snap.Repository)
	if repo == "" {
		missing = append(missing, "snapshot_repository_missing")
	}
	if snap.ObservationCompleteness == nil {
		missing = append(missing, "pull_requests_incomplete")
	} else {
		oc := snap.ObservationCompleteness
		missing = append(missing, checkCollectionCompleteness(oc.Issues, "issues")...)
		missing = append(missing, checkCollectionCompleteness(oc.PullRequests, "pull_requests")...)
		missing = append(missing, checkCollectionCompleteness(oc.OpenPullRequests, "open_pull_requests")...)
		missing = append(missing, checkCollectionCompleteness(oc.ClosedPullRequests, "closed_pull_requests")...)
		missing = append(missing, checkCollectionCompleteness(oc.ControllerExport, "controller_export")...)
		if oc.PullRequests == nil {
			switch {
			case oc.OpenPullRequests == nil && oc.ClosedPullRequests == nil:
				missing = append(missing, "pull_requests_incomplete")
			case oc.OpenPullRequests == nil:
				missing = append(missing, "open_pull_requests_incomplete")
			case oc.ClosedPullRequests == nil:
				missing = append(missing, "closed_pull_requests_incomplete")
			}
		}
		missing = append(missing, oc.MissingSources...)
	}
	if snap.ControllerExport != nil {
		exp := snap.ControllerExport
		if strings.TrimSpace(exp.Repository) == "" || (repo != "" && !strings.EqualFold(strings.TrimSpace(exp.Repository), repo)) {
			missing = append(missing, "controller_export_repository_mismatch")
		}
		if exp.Complete == nil || !*exp.Complete {
			missing = append(missing, "controller_export_incomplete")
		}
		if exp.ReceiptHistoryComplete == nil || !*exp.ReceiptHistoryComplete {
			missing = append(missing, "controller_receipt_history_incomplete")
		}
		missing = append(missing, exp.MissingSources...)
	}
	return dedupeSortedStrings(missing)
}

func collectTargetMissingEvidence(obs *TargetObservationCompleteness, prefix string) []string {
	if obs == nil {
		return nil
	}
	var missing []string
	if obs.Complete != nil && !*obs.Complete {
		missing = append(missing, prefix+"_observation_incomplete")
	}
	missing = append(missing, checkCollectionCompleteness(obs.Timeline, prefix+"_timeline")...)
	missing = append(missing, checkCollectionCompleteness(obs.Comments, prefix+"_comments")...)
	missing = append(missing, checkCollectionCompleteness(obs.Reviews, prefix+"_reviews")...)
	missing = append(missing, checkCollectionCompleteness(obs.CheckRuns, prefix+"_check_runs")...)
	missing = append(missing, checkCollectionCompleteness(obs.ClosingRefs, prefix+"_closing_refs")...)
	missing = append(missing, obs.MissingSources...)
	return dedupeSortedStrings(missing)
}

func collectionObservationComplete(c *CollectionObservationCompleteness) bool {
	if c == nil || c.Complete == nil || !*c.Complete {
		return false
	}
	if c.Truncated != nil && *c.Truncated {
		return false
	}
	if strings.TrimSpace(c.Error) != "" {
		return false
	}
	return len(c.MissingSources) == 0
}

func isExplicitlyClosedOrMergedPR(pr PullRequest) bool {
	state := strings.ToLower(strings.TrimSpace(pr.State))
	if state == "open" && pr.Merged {
		return false
	}
	return state == "closed" || state == "merged" || (pr.Merged && state == "")
}

func checkCollectionCompleteness(c *CollectionObservationCompleteness, name string) []string {
	if c == nil {
		return nil
	}
	var missing []string
	if c.Complete == nil || !*c.Complete {
		missing = append(missing, name+"_incomplete")
	}
	if c.Truncated != nil && *c.Truncated {
		missing = append(missing, name+"_truncated")
	}
	if strings.TrimSpace(c.Error) != "" {
		missing = append(missing, name+"_fetch_error")
	}
	missing = append(missing, c.MissingSources...)
	return missing
}

func controllerExportMatchesRepo(export *ControllerObservationExport, repo string) bool {
	if export == nil {
		return false
	}
	r := strings.TrimSpace(repo)
	expRepo := strings.TrimSpace(export.Repository)
	return r != "" && expRepo != "" && strings.EqualFold(expRepo, r)
}

func findControllerEpoch(export *ControllerObservationExport, repo string, issue int, pr *int) *ControllerEpochObservation {
	if !controllerExportMatchesRepo(export, repo) {
		return nil
	}
	for i := range export.Epochs {
		e := &export.Epochs[i]
		if e.Issue != issue {
			continue
		}
		if e.Repository != "" && repo != "" && !strings.EqualFold(strings.TrimSpace(e.Repository), repo) {
			continue
		}
		if pr == nil && e.PR == nil {
			return e
		}
		if pr != nil && e.PR != nil && *pr == *e.PR {
			return e
		}
	}
	return nil
}

func controllerConfirmsInitialEpoch(export *ControllerObservationExport, repo string) bool {
	if !controllerExportMatchesRepo(export, repo) {
		return false
	}
	if export.Complete == nil || !*export.Complete {
		return false
	}
	if export.ReceiptHistoryComplete == nil || !*export.ReceiptHistoryComplete {
		return false
	}
	return len(export.MissingSources) == 0
}

func issueStageLabel(labels []string) string {
	for _, l := range labels {
		if strings.HasPrefix(l, "stage:") {
			return strings.TrimPrefix(l, "stage:")
		}
	}
	return ""
}

func issueRiskLabel(labels []string) string {
	for _, l := range labels {
		if strings.HasPrefix(l, "risk:") {
			return strings.TrimPrefix(l, "risk:")
		}
	}
	return ""
}

func uniqueSortedPositiveInts(in []int) []int {
	var out []int
	for _, n := range in {
		if n > 0 {
			out = appendUniqueInt(out, n)
		}
	}
	sort.Ints(out)
	return out
}

func unionSortedInts(slices ...[]int) []int {
	var out []int
	for _, s := range slices {
		for _, n := range s {
			if n > 0 {
				out = appendUniqueInt(out, n)
			}
		}
	}
	sort.Ints(out)
	return out
}

func appendUniqueInt64(in []int64, v int64) []int64 {
	for _, cur := range in {
		if cur == v {
			return in
		}
	}
	return append(in, v)
}

func sortInt64s(in []int64) {
	sort.Slice(in, func(i, j int) bool { return in[i] < in[j] })
}

func dedupeSortedStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(in))
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if s == "" || seen[s] {
			continue
		}
		seen[s] = true
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
