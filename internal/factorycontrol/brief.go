package factorycontrol

import (
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// DefaultMaxBriefAttempts bounds how many recent attempts appear in a retry brief.
	DefaultMaxBriefAttempts = 3
	// DefaultMaxBriefBytes bounds the rendered failure-attempt handoff summary (~4 KB).
	DefaultMaxBriefBytes = 4096
)

var (
	ansiRe         = regexp.MustCompile(`\x1b\[[0-9;?]*[a-zA-Z]`)
	secretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`\b(?:ghp_[A-Za-z0-9_]{8,}|gho_[A-Za-z0-9_]{8,}|ghu_[A-Za-z0-9_]{8,}|ghs_[A-Za-z0-9_]{8,}|ghr_[A-Za-z0-9_]{8,}|github_pat_[A-Za-z0-9_]{8,}|sk-[A-Za-z0-9_-]{16,}|AKIA[0-9A-Z]{16})\b`),
		regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._\-+/=]{12,}`),
		regexp.MustCompile(`(?i)\b([A-Za-z0-9_]*?(?:api[_-]?key|token|secret|password)[A-Za-z0-9_]*\s*[:=]\s*)["']?[A-Za-z0-9._\-+/=]{8,}["']?`),
	}
	findingLineRe = regexp.MustCompile("(?i)(?:^|[\\s`])([A-Za-z0-9_./-]+\\.[A-Za-z0-9]+):([0-9]+)\\b")
	boilerplateRe = regexp.MustCompile(`^(?:\s*$|\s*=== RUN\b|\s*--- PASS\b|\s*\?   \t|\s*ok  \t|\s*downloading\b|\s*go: downloading\b|\s*##\[(?:group|endgroup)\])`)
)

// BriefOptions configures BuildFailureBrief.
type BriefOptions struct {
	MaxAttempts int
	MaxBytes    int
}

// BuildFailureBrief builds a deterministic, redacted, size-bounded handoff
// summary of prior failed attempts for issueNumber.
func BuildFailureBrief(snap Snapshot, issueNumber int, opts BriefOptions) FailureBrief {
	if opts.MaxAttempts <= 0 {
		opts.MaxAttempts = DefaultMaxBriefAttempts
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = DefaultMaxBriefBytes
	}

	linked := linkedPRsForIssue(snap.PullRequests, issueNumber)
	sort.Slice(linked, func(i, j int) bool {
		if !linked[i].CreatedAt.Equal(linked[j].CreatedAt) {
			return linked[i].CreatedAt.Before(linked[j].CreatedAt)
		}
		return linked[i].Number < linked[j].Number
	})

	allAttempts := make([]AttemptSummary, 0, len(linked))
	for i, pr := range linked {
		allAttempts = append(allAttempts, summarizeAttempt(i+1, pr))
	}

	repeated := detectRepeatedFailureClasses(allAttempts)

	kept := allAttempts
	if len(kept) > opts.MaxAttempts {
		kept = kept[len(kept)-opts.MaxAttempts:]
	}

	brief := FailureBrief{
		IssueNumber:            issueNumber,
		AttemptCount:           len(allAttempts),
		RepeatedFailureClasses: repeated,
		PriorAttempts:          kept,
	}

	md := renderBriefMarkdown(brief, opts.MaxBytes)
	brief.Markdown = md
	brief.BriefBytes = len(md)
	return brief
}

// CountRetryRepeatFailures counts how many consecutive-attempt repeat failure
// classes occurred across all issues in snap for Prometheus telemetry.
func CountRetryRepeatFailures(snap Snapshot) int {
	issueNums := map[int]bool{}
	for _, iss := range snap.Issues {
		if iss.Number > 0 {
			issueNums[iss.Number] = true
		}
	}
	for _, pr := range snap.PullRequests {
		for _, n := range prLinkedIssues(pr) {
			issueNums[n] = true
		}
	}
	total := 0
	for num := range issueNums {
		linked := linkedPRsForIssue(snap.PullRequests, num)
		if len(linked) < 2 {
			continue
		}
		sort.Slice(linked, func(i, j int) bool {
			if !linked[i].CreatedAt.Equal(linked[j].CreatedAt) {
				return linked[i].CreatedAt.Before(linked[j].CreatedAt)
			}
			return linked[i].Number < linked[j].Number
		})
		attempts := make([]AttemptSummary, 0, len(linked))
		for i, pr := range linked {
			attempts = append(attempts, summarizeAttempt(i+1, pr))
		}
		total += len(detectRepeatedFailureClasses(attempts))
	}
	return total
}

func linkedPRsForIssue(prs []PullRequest, issueNumber int) []PullRequest {
	var out []PullRequest
	for _, pr := range prs {
		for _, n := range prLinkedIssues(pr) {
			if n == issueNumber {
				out = append(out, pr)
				break
			}
		}
	}
	return out
}

func prLinkedIssues(pr PullRequest) []int {
	linked := append([]int(nil), pr.LinkedIssues...)
	for _, m := range issueRefRe.FindAllStringSubmatch(pr.Body, -1) {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			linked = appendUniqueInt(linked, n)
		}
	}
	if len(linked) == 0 && pr.HeadRef != "" {
		if m := branchNumRe.FindStringSubmatch(pr.HeadRef); len(m) == 2 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				linked = appendUniqueInt(linked, n)
			}
		}
	}
	return linked
}

func summarizeAttempt(attempt int, pr PullRequest) AttemptSummary {
	summary := AttemptSummary{
		Attempt:  attempt,
		PRNumber: pr.Number,
		HeadSHA:  pr.HeadSHA,
		Branch:   pr.HeadRef,
	}

	seenJob := map[string]bool{}
	seenLine := map[string]bool{}
	addLine := func(line string) {
		clean := sanitizeLogLine(line)
		if clean == "" || boilerplateRe.MatchString(clean) {
			return
		}
		if len(clean) > 200 {
			clean = truncateUTF8(clean, 197) + "..."
		}
		if seenLine[clean] {
			return
		}
		seenLine[clean] = true
		if len(summary.ErrorLines) < 8 {
			summary.ErrorLines = append(summary.ErrorLines, clean)
		}
	}

	for _, cr := range pr.CheckRuns {
		conc := strings.ToLower(strings.TrimSpace(cr.Conclusion))
		if conc == "" || conc == "success" || conc == "skipped" || conc == "neutral" {
			continue
		}
		jobName := strings.TrimSpace(cr.Name)
		if cr.Step != "" {
			jobName = jobName + "/" + strings.TrimSpace(cr.Step)
		}
		if jobName != "" && !seenJob[jobName] {
			seenJob[jobName] = true
			summary.FailedJobs = append(summary.FailedJobs, jobName)
		}
		for _, line := range cr.ErrorLines {
			addLine(line)
		}
		if cr.RawLog != "" {
			for _, line := range strings.Split(cr.RawLog, "\n") {
				addLine(line)
			}
		}
	}
	sort.Strings(summary.FailedJobs)

	if pr.FailureCause != "" && len(summary.FailedJobs) == 0 {
		summary.FailedJobs = []string{strings.TrimSpace(pr.FailureCause)}
	}

	// Parse structured reviewer REQUEST_CHANGES comments.
	reviews := append([]ReviewComment(nil), pr.Reviews...)
	sort.Slice(reviews, func(i, j int) bool {
		if !reviews[i].CreatedAt.Equal(reviews[j].CreatedAt) {
			return reviews[i].CreatedAt.After(reviews[j].CreatedAt)
		}
		return reviews[i].ID > reviews[j].ID
	})
	for _, rev := range reviews {
		verdictInput := rev.Verdict
		if strings.TrimSpace(verdictInput) == "" {
			verdictInput = rev.State
		}
		verdict := normalizeVerdict(verdictInput, rev.Body)
		if verdict == "" {
			continue
		}
		if summary.ReviewerVerdict == "" {
			summary.ReviewerVerdict = verdict
		}
		if verdict != "REQUEST_CHANGES" {
			continue
		}
		if len(rev.Findings) > 0 {
			for _, f := range rev.Findings {
				summary.BlockingFindings = append(summary.BlockingFindings, BlockingFinding{
					File:        RedactSecrets(f.File),
					Line:        f.Line,
					FailureMode: RedactSecrets(strings.TrimSpace(f.FailureMode)),
					MinimalFix:  RedactSecrets(strings.TrimSpace(f.MinimalFix)),
				})
			}
		} else if rev.Body != "" {
			summary.BlockingFindings = append(summary.BlockingFindings, parseFindingsFromBody(rev.Body)...)
		}
	}

	return summary
}

func normalizeVerdict(verdict, body string) string {
	switch strings.ToUpper(strings.TrimSpace(verdict)) {
	case "REQUEST_CHANGES", "CHANGES_REQUESTED":
		return "REQUEST_CHANGES"
	case "APPROVE", "APPROVED":
		return "APPROVE"
	case "PENDING", "DISMISSED":
		return ""
	}
	meta := ParseOpeningReviewMetadata(body)
	if meta.VerdictCount == 1 {
		return meta.Verdict
	}
	return ""
}

func parseFindingsFromBody(body string) []BlockingFinding {
	var out []BlockingFinding
	for _, raw := range strings.Split(body, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if !strings.HasPrefix(line, "- ") && !strings.HasPrefix(line, "* ") && !(len(line) > 2 && line[0] >= '1' && line[0] <= '9' && line[1] == '.') {
			continue
		}
		clean := RedactSecrets(strings.TrimSpace(strings.TrimLeft(line, "-*0123456789. ")))
		if clean == "" {
			continue
		}
		finding := BlockingFinding{FailureMode: clean}
		if m := findingLineRe.FindStringSubmatch(clean); len(m) == 3 {
			finding.File = m[1]
			if ln, err := strconv.Atoi(m[2]); err == nil {
				finding.Line = ln
			}
		}
		out = append(out, finding)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func detectRepeatedFailureClasses(attempts []AttemptSummary) []string {
	if len(attempts) < 2 {
		return nil
	}
	seen := map[string]bool{}
	var repeated []string
	for i := 1; i < len(attempts); i++ {
		prev := attemptFailureClasses(attempts[i-1])
		curr := attemptFailureClasses(attempts[i])
		for cls := range curr {
			if prev[cls] && !seen[cls] {
				seen[cls] = true
				repeated = append(repeated, cls)
			}
		}
	}
	sort.Strings(repeated)
	return repeated
}

func attemptFailureClasses(a AttemptSummary) map[string]bool {
	classes := map[string]bool{}
	for _, job := range a.FailedJobs {
		if j := strings.ToLower(strings.TrimSpace(job)); j != "" {
			classes["ci:"+j] = true
		}
	}
	for _, f := range a.BlockingFindings {
		if fm := strings.ToLower(strings.TrimSpace(f.FailureMode)); fm != "" {
			classes["review:"+fm] = true
		}
	}
	return classes
}

func sanitizeLogLine(line string) string {
	s := ansiRe.ReplaceAllString(line, "")
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	return RedactSecrets(s)
}

// RedactSecrets masks obvious credential/token patterns before emission.
func RedactSecrets(s string) string {
	out := s
	for _, pat := range secretPatterns {
		out = pat.ReplaceAllStringFunc(out, func(match string) string {
			sub := pat.FindStringSubmatch(match)
			if len(sub) > 1 && sub[1] != "" {
				return sub[1] + "[REDACTED]"
			}
			return "[REDACTED]"
		})
	}
	return out
}

func renderBriefMarkdown(brief FailureBrief, maxBytes int) string {
	var b strings.Builder
	b.WriteString("## Prior Attempts & Blocking Findings\n\n")
	if len(brief.PriorAttempts) == 0 {
		b.WriteString("No prior failed attempts recorded.\n")
		return truncateBytes(b.String(), maxBytes)
	}
	fmt.Fprintf(&b, "- Issue: #%d | Total attempts: %d\n", brief.IssueNumber, brief.AttemptCount)
	if len(brief.RepeatedFailureClasses) > 0 {
		fmt.Fprintf(&b, "- Repeated failure classes: %s\n", strings.Join(brief.RepeatedFailureClasses, ", "))
	}
	b.WriteString("\n")

	// Render newest attempts first if trimming is required, preserving the most recent attempts.
	sections := make([]string, len(brief.PriorAttempts))
	for i, att := range brief.PriorAttempts {
		var s strings.Builder
		fmt.Fprintf(&s, "### Attempt %d — PR #%d (`%s` @ `%s`)\n", att.Attempt, att.PRNumber, att.Branch, shortSHA(att.HeadSHA))
		if len(att.FailedJobs) > 0 {
			fmt.Fprintf(&s, "- Failed CI jobs: %s\n", strings.Join(att.FailedJobs, ", "))
		}
		if len(att.ErrorLines) > 0 {
			s.WriteString("- Condensed CI errors:\n")
			for _, line := range att.ErrorLines {
				fmt.Fprintf(&s, "  - `%s`\n", line)
			}
		}
		if att.ReviewerVerdict != "" {
			fmt.Fprintf(&s, "- Reviewer verdict: `%s`\n", att.ReviewerVerdict)
		}
		if len(att.BlockingFindings) > 0 {
			s.WriteString("- Blocking findings:\n")
			for _, f := range att.BlockingFindings {
				loc := f.File
				if loc != "" && f.Line > 0 {
					loc = fmt.Sprintf("%s:%d", loc, f.Line)
				}
				if loc != "" {
					fmt.Fprintf(&s, "  - `%s` — %s", loc, f.FailureMode)
				} else {
					fmt.Fprintf(&s, "  - %s", f.FailureMode)
				}
				if f.MinimalFix != "" {
					fmt.Fprintf(&s, " (fix: %s)", f.MinimalFix)
				}
				s.WriteString("\n")
			}
		}
		s.WriteString("\n")
		sections[i] = s.String()
	}

	header := b.String()
	// Include as many most-recent attempts as fit within maxBytes.
	var included []string
	used := len(header)
	for i := len(sections) - 1; i >= 0; i-- {
		if used+len(sections[i]) <= maxBytes {
			included = append([]string{sections[i]}, included...)
			used += len(sections[i])
		} else if len(included) == 0 {
			// Always keep at least a truncated version of the most recent attempt.
			remaining := maxBytes - used
			if remaining > 0 {
				included = append(included, truncateBytes(sections[i], remaining))
			}
			break
		} else {
			break
		}
	}

	return truncateBytes(header+strings.Join(included, ""), maxBytes)
}

func truncateBytes(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	suffix := "\n...[truncated]\n"
	if maxBytes <= len(suffix) {
		return truncateUTF8(s, maxBytes)
	}
	return truncateUTF8(s, maxBytes-len(suffix)) + suffix
}

func truncateUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

func shortSHA(sha string) string {
	if len(sha) > 12 {
		return sha[:12]
	}
	if sha == "" {
		return "unknown"
	}
	return sha
}
