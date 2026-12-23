package factorycontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"time"
)

type githubStatusError struct {
	URL        string
	StatusCode int
}

func (e *githubStatusError) Error() string {
	return fmt.Sprintf("GitHub API %s returned HTTP %d", e.URL, e.StatusCode)
}

type ghIssuePayload struct {
	Number            int    `json:"number"`
	Title             string `json:"title"`
	Body              string `json:"body"`
	State             string `json:"state"`
	AuthorAssociation string `json:"author_association"`
	User              struct {
		Login string `json:"login"`
	} `json:"user"`
	Comments    *int       `json:"comments"`
	PullRequest *struct{}  `json:"pull_request"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
	ClosedAt    *time.Time `json:"closed_at"`
	Labels      []struct {
		Name string `json:"name"`
	} `json:"labels"`
}

func (gi ghIssuePayload) toIssue() Issue {
	labels := make([]string, 0, len(gi.Labels))
	for _, l := range gi.Labels {
		labels = append(labels, l.Name)
	}
	return Issue{
		Number:            gi.Number,
		Title:             gi.Title,
		Body:              gi.Body,
		State:             gi.State,
		Author:            gi.User.Login,
		AuthorAssociation: gi.AuthorAssociation,
		Labels:            labels,
		CreatedAt:         gi.CreatedAt,
		UpdatedAt:         gi.UpdatedAt,
		ClosedAt:          gi.ClosedAt,
	}
}

// DefaultGitHubAPIBase is the GitHub REST API root URL.
const DefaultGitHubAPIBase = "https://api.github.com"

// GitHubClient fetches a live Snapshot using Go's stdlib net/http.
type GitHubClient struct {
	BaseURL    string
	Token      string
	HTTPClient *http.Client
}

// FetchSnapshot gathers main workflow runs, factory issues, and recent pull
// requests for repo ("owner/name").
func (c *GitHubClient) FetchSnapshot(ctx context.Context, repo string) (Snapshot, error) {
	parts := strings.Split(strings.TrimSpace(repo), "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Snapshot{}, fmt.Errorf("invalid repository %q: expected OWNER/REPO", repo)
	}
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultGitHubAPIBase
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}

	snap := Snapshot{
		Repository:  repo,
		GeneratedAt: time.Now().UTC(),
	}

	// 1. Latest main branch workflow runs per active workflow (excluding the
	// control plane's own workflow so frequent scheduled runs cannot crowd out
	// real main CI workflows).
	var wfResp struct {
		Workflows []struct {
			ID    int64  `json:"id"`
			Name  string `json:"name"`
			Path  string `json:"path"`
			State string `json:"state"`
		} `json:"workflows"`
	}
	if err := c.getJSON(ctx, httpClient, fmt.Sprintf("%s/repos/%s/actions/workflows?per_page=100", base, repo), &wfResp); err != nil {
		return Snapshot{}, fmt.Errorf("fetch workflows: %w", err)
	}
	for _, wf := range wfResp.Workflows {
		if wf.State != "" && !strings.EqualFold(wf.State, "active") {
			continue
		}
		if isControlPlaneWorkflow(wf.Name, wf.Path) {
			continue
		}
		var runsResp struct {
			WorkflowRuns []struct {
				ID         int64     `json:"id"`
				Name       string    `json:"name"`
				Path       string    `json:"path"`
				Status     string    `json:"status"`
				Conclusion string    `json:"conclusion"`
				HeadSHA    string    `json:"head_sha"`
				HTMLURL    string    `json:"html_url"`
				CreatedAt  time.Time `json:"created_at"`
			} `json:"workflow_runs"`
		}
		runURL := fmt.Sprintf("%s/repos/%s/actions/workflows/%d/runs?branch=main&status=completed&per_page=5", base, repo, wf.ID)
		if err := c.getJSON(ctx, httpClient, runURL, &runsResp); err != nil {
			return Snapshot{}, fmt.Errorf("fetch main workflow runs for %s: %w", wf.Name, err)
		}
		for _, r := range runsResp.WorkflowRuns {
			name := r.Name
			if name == "" {
				name = wf.Name
			}
			path := r.Path
			if path == "" {
				path = wf.Path
			}
			snap.MainRuns = append(snap.MainRuns, WorkflowRun{
				ID:         r.ID,
				Name:       name,
				Path:       path,
				Status:     r.Status,
				Conclusion: r.Conclusion,
				HeadSHA:    r.HeadSHA,
				HTMLURL:    r.HTMLURL,
				CreatedAt:  r.CreatedAt,
			})
		}
	}

	// 2. All open issues (paginated) plus recently closed issues (skipping PR items returned by /issues).
	const maxOpenIssuePages = 20
	var ghIssues []ghIssuePayload
	seenIssue := make(map[int]bool)
	openURL := fmt.Sprintf("%s/repos/%s/issues?state=open&per_page=100&sort=updated&direction=desc", base, repo)
	for page := 0; openURL != "" && page < maxOpenIssuePages; page++ {
		var batch []ghIssuePayload
		nextURL, err := c.getJSONWithLink(ctx, httpClient, openURL, &batch)
		if err != nil {
			return Snapshot{}, fmt.Errorf("fetch open issues (page %d): %w", page+1, err)
		}
		for _, gi := range batch {
			if seenIssue[gi.Number] {
				continue
			}
			seenIssue[gi.Number] = true
			ghIssues = append(ghIssues, gi)
		}
		if nextURL != "" && !strings.HasPrefix(nextURL, base) {
			break
		}
		openURL = nextURL
	}
	var closedIssues []ghIssuePayload
	closedURL := fmt.Sprintf("%s/repos/%s/issues?state=closed&per_page=50&sort=updated&direction=desc", base, repo)
	if err := c.getJSON(ctx, httpClient, closedURL, &closedIssues); err != nil {
		return Snapshot{}, fmt.Errorf("fetch closed issues: %w", err)
	}
	for _, gi := range closedIssues {
		if seenIssue[gi.Number] {
			continue
		}
		seenIssue[gi.Number] = true
		ghIssues = append(ghIssues, gi)
	}
	commentsFetched := make(map[int]bool, len(ghIssues))
	commentCountByIssue := make(map[int]*int, len(ghIssues))
	for _, gi := range ghIssues {
		if gi.PullRequest != nil {
			continue
		}
		iss := gi.toIssue()
		commentCountByIssue[iss.Number] = gi.Comments
		// Fetch comments & label events for open stage:ready, stage:spec, stage:arch-review,
		// capability, decompose, or verify issues so resume-in-place, architecture approval,
		// and capability metadata markers work live.
		if isOpen(gi.State) && (hasLabel(iss.Labels, "stage:ready") || hasLabel(iss.Labels, "stage:spec") || hasLabel(iss.Labels, LabelStageArchReview) || hasLabel(iss.Labels, LabelTypeCapability) || hasLabel(iss.Labels, LabelStageDecompose) || hasLabel(iss.Labels, LabelStageVerify)) {
			if gi.Comments == nil || *gi.Comments > 0 {
				comments, err := c.fetchIssueComments(ctx, httpClient, base, repo, gi.Number)
				if err != nil {
					return Snapshot{}, fmt.Errorf("fetch comments for issue #%d: %w", gi.Number, err)
				}
				iss.Comments = comments
				commentsFetched[iss.Number] = true
			}
			events, err := c.fetchIssueEvents(ctx, httpClient, base, repo, gi.Number)
			if err != nil {
				return Snapshot{}, fmt.Errorf("fetch events for issue #%d: %w", gi.Number, err)
			}
			iss.Events = events
		}
		snap.Issues = append(snap.Issues, iss)
	}

	// 3. Open and recently closed pull requests.
	var ghPRs []struct {
		Number            int        `json:"number"`
		Title             string     `json:"title"`
		Body              string     `json:"body"`
		State             string     `json:"state"`
		HTMLURL           string     `json:"html_url"`
		AuthorAssociation string     `json:"author_association"`
		CreatedAt         time.Time  `json:"created_at"`
		MergedAt          *time.Time `json:"merged_at"`
		ClosedAt          *time.Time `json:"closed_at"`
		User              struct {
			Login string `json:"login"`
		} `json:"user"`
		Head struct {
			Ref  string `json:"ref"`
			SHA  string `json:"sha"`
			Repo *struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"head"`
		Base struct {
			Ref  string `json:"ref"`
			Repo *struct {
				FullName string `json:"full_name"`
			} `json:"repo"`
		} `json:"base"`
	}
	if err := c.getJSON(ctx, httpClient, fmt.Sprintf("%s/repos/%s/pulls?state=all&per_page=25&sort=updated&direction=desc", base, repo), &ghPRs); err != nil {
		return Snapshot{}, fmt.Errorf("fetch pull requests: %w", err)
	}
	for _, gp := range ghPRs {
		headRepo := ""
		if gp.Head.Repo != nil {
			headRepo = gp.Head.Repo.FullName
		}
		baseRepo := ""
		if gp.Base.Repo != nil {
			baseRepo = gp.Base.Repo.FullName
		}
		pr := PullRequest{
			Number:            gp.Number,
			Title:             gp.Title,
			Body:              gp.Body,
			State:             gp.State,
			Merged:            gp.MergedAt != nil,
			Author:            gp.User.Login,
			AuthorAssociation: gp.AuthorAssociation,
			HeadRef:           gp.Head.Ref,
			HeadSHA:           gp.Head.SHA,
			HeadRepoFullName:  headRepo,
			BaseRef:           gp.Base.Ref,
			BaseRepoFullName:  baseRepo,
			HTMLURL:           gp.HTMLURL,
			CreatedAt:         gp.CreatedAt,
			MergedAt:          gp.MergedAt,
			ClosedAt:          gp.ClosedAt,
		}
		if isOpen(gp.State) {
			files, err := c.fetchPRFiles(ctx, httpClient, base, repo, gp.Number)
			if err != nil {
				return Snapshot{}, fmt.Errorf("fetch changed files for PR #%d: %w", gp.Number, err)
			}
			pr.ChangedFiles = files
		}
		if gp.Head.SHA != "" {
			if runs, err := c.fetchCheckRuns(ctx, httpClient, base, repo, gp.Head.SHA); err == nil {
				pr.CheckRuns = runs
			}
		}
		if reviews, err := c.fetchPRReviews(ctx, httpClient, base, repo, gp.Number); err == nil {
			pr.Reviews = reviews
		}
		snap.PullRequests = append(snap.PullRequests, pr)
	}

	// Ensure all audited in-flight candidates (including stage:review, type:slice,
	// and enrolled issues linked to an open PR) have all comment pages loaded so
	// structured declarations and retargets in later comments are never missed.
	openPRByIssue := mapOpenPRsByIssue(snap.PullRequests, snap.Repository)
	mergedPRByIssue := mapMergedPRsByIssue(snap.PullRequests)
	for i := range snap.Issues {
		iss := &snap.Issues[i]
		if commentsFetched[iss.Number] || !isOpen(iss.State) {
			continue
		}
		if !hasAnyRecognizedEnrollmentLabel(iss.Labels) {
			continue
		}
		st := issueStage(iss.Labels)
		if st == "spec" && !hasLabel(iss.Labels, "needs-human") {
			continue
		}
		if !isInFlightWorkCandidate(*iss, st, openPRByIssue, mergedPRByIssue) {
			continue
		}
		if cnt, ok := commentCountByIssue[iss.Number]; ok && cnt != nil && *cnt == 0 {
			continue
		}
		comments, err := c.fetchIssueComments(ctx, httpClient, base, repo, iss.Number)
		if err != nil {
			return Snapshot{}, fmt.Errorf("fetch comments for issue #%d: %w", iss.Number, err)
		}
		iss.Comments = comments
		commentsFetched[iss.Number] = true
	}

	return snap, nil
}

// FetchRolloutSnapshot fetches a live Snapshot and hydrates any configured
// prerequisite issues (from policy.Phase0PrereqIssues and policy.Phase2PrereqIssues,
// excluding policy.SelfIssue) that are absent from the recently-closed issues window.
func (c *GitHubClient) FetchRolloutSnapshot(ctx context.Context, repo string, policy RolloutPolicy) (Snapshot, error) {
	snap, err := c.FetchSnapshot(ctx, repo)
	if err != nil {
		return Snapshot{}, err
	}
	base := strings.TrimRight(c.BaseURL, "/")
	if base == "" {
		base = DefaultGitHubAPIBase
	}
	httpClient := c.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	present := make(map[int]bool, len(snap.Issues))
	for _, iss := range snap.Issues {
		present[iss.Number] = true
	}
	var missingPrereqs []int
	for _, list := range [][]int{policy.Phase0PrereqIssues, policy.Phase2PrereqIssues} {
		for _, n := range list {
			if n <= 0 || (policy.SelfIssue > 0 && n == policy.SelfIssue) || present[n] {
				continue
			}
			missingPrereqs = appendUniqueInt(missingPrereqs, n)
		}
	}
	sort.Ints(missingPrereqs)
	for _, n := range missingPrereqs {
		iss, found, err := c.fetchIssueByNumber(ctx, httpClient, base, repo, n)
		if err != nil {
			return Snapshot{}, fmt.Errorf("fetch prerequisite issue #%d: %w", n, err)
		}
		if found {
			snap.Issues = append(snap.Issues, iss)
			present[n] = true
		}
	}
	return snap, nil
}

func (c *GitHubClient) fetchIssueByNumber(ctx context.Context, hc *http.Client, base, repo string, number int) (Issue, bool, error) {
	var gi ghIssuePayload
	url := fmt.Sprintf("%s/repos/%s/issues/%d", base, repo, number)
	if err := c.getJSON(ctx, hc, url, &gi); err != nil {
		var statusErr *githubStatusError
		if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusGone) {
			return Issue{}, false, nil
		}
		return Issue{}, false, err
	}
	if gi.PullRequest != nil {
		return Issue{}, false, nil
	}
	return gi.toIssue(), true, nil
}

func (c *GitHubClient) fetchIssueComments(ctx context.Context, hc *http.Client, base, repo string, number int) ([]Comment, error) {
	const maxCommentPages = 50
	type ghComment struct {
		ID                int64     `json:"id"`
		Body              string    `json:"body"`
		AuthorAssociation string    `json:"author_association"`
		CreatedAt         time.Time `json:"created_at"`
		User              struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	var out []Comment
	seen := make(map[int64]bool)
	nextURL := fmt.Sprintf("%s/repos/%s/issues/%d/comments?per_page=100", base, repo, number)
	for page := 0; nextURL != "" && page < maxCommentPages; page++ {
		var raw []ghComment
		linkNext, err := c.getJSONWithLink(ctx, hc, nextURL, &raw)
		if err != nil {
			return nil, err
		}
		for _, item := range raw {
			if item.ID != 0 {
				if seen[item.ID] {
					continue
				}
				seen[item.ID] = true
			}
			out = append(out, Comment{
				ID:                item.ID,
				Author:            item.User.Login,
				AuthorAssociation: item.AuthorAssociation,
				Body:              item.Body,
				CreatedAt:         item.CreatedAt,
			})
		}
		if linkNext != "" && !strings.HasPrefix(linkNext, base) {
			break
		}
		nextURL = linkNext
	}
	return out, nil
}

func (c *GitHubClient) fetchIssueEvents(ctx context.Context, hc *http.Client, base, repo string, number int) ([]IssueEvent, error) {
	var raw []struct {
		Event     string    `json:"event"`
		CreatedAt time.Time `json:"created_at"`
		Label     *struct {
			Name string `json:"name"`
		} `json:"label"`
	}
	if err := c.getJSON(ctx, hc, fmt.Sprintf("%s/repos/%s/issues/%d/events?per_page=50", base, repo, number), &raw); err != nil {
		return nil, err
	}
	out := make([]IssueEvent, 0, len(raw))
	for _, item := range raw {
		label := ""
		if item.Label != nil {
			label = item.Label.Name
		}
		out = append(out, IssueEvent{
			Event:     item.Event,
			Label:     label,
			CreatedAt: item.CreatedAt,
		})
	}
	return out, nil
}

func (c *GitHubClient) fetchPRFiles(ctx context.Context, hc *http.Client, base, repo string, number int) ([]string, error) {
	var raw []struct {
		Filename string `json:"filename"`
	}
	if err := c.getJSON(ctx, hc, fmt.Sprintf("%s/repos/%s/pulls/%d/files?per_page=100", base, repo, number), &raw); err != nil {
		return nil, err
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		out = append(out, item.Filename)
	}
	return out, nil
}

func (c *GitHubClient) fetchCheckRuns(ctx context.Context, hc *http.Client, base, repo, sha string) ([]CheckRun, error) {
	var raw struct {
		CheckRuns []struct {
			Name       string `json:"name"`
			Conclusion string `json:"conclusion"`
			HeadSHA    string `json:"head_sha"`
			Output     struct {
				Title   string `json:"title"`
				Summary string `json:"summary"`
			} `json:"output"`
		} `json:"check_runs"`
	}
	if err := c.getJSON(ctx, hc, fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?per_page=50", base, repo, sha), &raw); err != nil {
		return nil, err
	}
	out := make([]CheckRun, 0, len(raw.CheckRuns))
	for _, cr := range raw.CheckRuns {
		var errLines []string
		if cr.Output.Title != "" {
			errLines = append(errLines, cr.Output.Title)
		}
		out = append(out, CheckRun{
			Name:       cr.Name,
			Conclusion: cr.Conclusion,
			HeadSHA:    cr.HeadSHA,
			ErrorLines: errLines,
			RawLog:     cr.Output.Summary,
		})
	}
	return out, nil
}

func (c *GitHubClient) fetchPRReviews(ctx context.Context, hc *http.Client, base, repo string, number int) ([]ReviewComment, error) {
	var raw []struct {
		ID                int64     `json:"id"`
		State             string    `json:"state"`
		CommitID          string    `json:"commit_id"`
		Body              string    `json:"body"`
		AuthorAssociation string    `json:"author_association"`
		SubmittedAt       time.Time `json:"submitted_at"`
		User              struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	if err := c.getJSON(ctx, hc, fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=30", base, repo, number), &raw); err != nil {
		return nil, err
	}
	out := make([]ReviewComment, 0, len(raw))
	for _, r := range raw {
		out = append(out, ReviewComment{
			ID:                r.ID,
			Author:            r.User.Login,
			AuthorAssociation: r.AuthorAssociation,
			Verdict:           r.State,
			HeadSHA:           r.CommitID,
			Body:              r.Body,
			CreatedAt:         r.SubmittedAt,
		})
	}
	return out, nil
}

func (c *GitHubClient) getJSON(ctx context.Context, hc *http.Client, url string, dst any) error {
	_, err := c.getJSONWithLink(ctx, hc, url, dst)
	return err
}

func (c *GitHubClient) getJSONWithLink(ctx context.Context, hc *http.Client, url string, dst any) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "planfi-factory-control")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		// Never echo request headers or tokens.
		return "", &githubStatusError{URL: url, StatusCode: resp.StatusCode}
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return "", fmt.Errorf("decode GitHub API %s: %w", url, err)
	}
	return parseNextLink(resp.Header.Get("Link")), nil
}

func parseNextLink(header string) string {
	for _, part := range strings.Split(header, ",") {
		segs := strings.Split(strings.TrimSpace(part), ";")
		if len(segs) < 2 {
			continue
		}
		target := strings.TrimSpace(segs[0])
		if !strings.HasPrefix(target, "<") || !strings.HasSuffix(target, ">") {
			continue
		}
		for _, param := range segs[1:] {
			if strings.EqualFold(strings.TrimSpace(param), `rel="next"`) {
				return target[1 : len(target)-1]
			}
		}
	}
	return ""
}
