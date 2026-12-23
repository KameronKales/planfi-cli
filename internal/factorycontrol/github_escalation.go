package factorycontrol

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Default read-only pagination and observation settings for
// GitHubClient.FetchEscalationSnapshot.
const (
	DefaultEscalationObservationSource = "github_api_readonly"
	DefaultEscalationPerPage           = 100
	DefaultMaxEscalationPages          = 20
	DefaultMaxEscalationCommentPages   = 50
)

var actionsRunURLRe = regexp.MustCompile(`/actions/runs/([1-9][0-9]*)(?:/|$|\?)`)

// EscalationSnapshotOptions configures strictly read-only paginated GitHub
// collection for GitHubClient.FetchEscalationSnapshot. Zero values use safe
// defaults.
type EscalationSnapshotOptions struct {
	// TargetIssues scopes issue-level hydration (comments, timeline/events, and
	// individual lookup for closed/older target issues) and closed-PR relevance.
	// When empty, all fetched issues are hydrated.
	TargetIssues []int

	// ControllerExport attaches an externally supplied trusted controller export
	// to the returned Snapshot without modifying it.
	ControllerExport *ControllerObservationExport

	// ObservedAt overrides the snapshot observation timestamp. Defaults to
	// time.Now().UTC().
	ObservedAt *time.Time

	// ObservationSource overrides Snapshot.ObservationSource. Defaults to
	// DefaultEscalationObservationSource.
	ObservationSource string

	// IncludeClosedIssues enables paginated fetching of closed issues in
	// addition to open issues and explicit TargetIssues lookups.
	IncludeClosedIssues bool

	// HydrateAllClosedPRs forces timeline/closing-ref, review, and check-run
	// hydration for every closed PR, even when not matched to TargetIssues.
	HydrateAllClosedPRs bool

	// PerPage sets GitHub's per_page parameter (1..100, default 100).
	PerPage int

	// MaxPages sets a fallback page cap for all collections whose specific cap
	// is <= 0. Defaults to DefaultMaxEscalationPages (20).
	MaxPages int

	// Per-collection page caps (override MaxPages when > 0).
	MaxIssuePages       int
	MaxOpenPRPages      int
	MaxClosedPRPages    int
	MaxReviewPages      int
	MaxCheckRunPages    int
	MaxWorkflowRunPages int
	MaxCommentPages     int
	MaxTimelinePages    int
}

type ghEscalationPRPayload struct {
	Number            int        `json:"number"`
	Title             string     `json:"title"`
	Body              string     `json:"body"`
	State             string     `json:"state"`
	Draft             *bool      `json:"draft"`
	HTMLURL           string     `json:"html_url"`
	AuthorAssociation string     `json:"author_association"`
	CreatedAt         time.Time  `json:"created_at"`
	UpdatedAt         time.Time  `json:"updated_at"`
	MergedAt          *time.Time `json:"merged_at"`
	ClosedAt          *time.Time `json:"closed_at"`
	User              *struct {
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

type ghEscalationReviewPayload struct {
	ID                int64      `json:"id"`
	State             string     `json:"state"`
	CommitID          string     `json:"commit_id"`
	Body              string     `json:"body"`
	AuthorAssociation string     `json:"author_association"`
	SubmittedAt       *time.Time `json:"submitted_at"`
	User              *struct {
		Login string `json:"login"`
	} `json:"user"`
}

type ghEscalationTimelineEventPayload struct {
	ID                int64     `json:"id"`
	Event             string    `json:"event"`
	CreatedAt         time.Time `json:"created_at"`
	ActorAssociation  string    `json:"actor_association"`
	AuthorAssociation string    `json:"author_association"`
	Label             *struct {
		Name string `json:"name"`
	} `json:"label"`
	Actor *struct {
		Login string `json:"login"`
	} `json:"actor"`
	Issue   *ghTimelineLinkedItem `json:"issue"`
	Subject *ghTimelineLinkedItem `json:"subject"`
	Source  *struct {
		Type  string                `json:"type"`
		Issue *ghTimelineLinkedItem `json:"issue"`
	} `json:"source"`
}

type ghTimelineLinkedItem struct {
	Number        int    `json:"number"`
	RepositoryURL string `json:"repository_url"`
	PullRequest   *struct {
		URL string `json:"url"`
	} `json:"pull_request"`
	Repository *struct {
		FullName string `json:"full_name"`
	} `json:"repository"`
}

type ghEscalationCheckRunsResponse struct {
	TotalCount *int `json:"total_count"`
	CheckRuns  []struct {
		ID            int64      `json:"id"`
		WorkflowRunID int64      `json:"workflow_run_id"`
		RunAttempt    int        `json:"run_attempt"`
		Name          string     `json:"name"`
		Status        string     `json:"status"`
		Conclusion    string     `json:"conclusion"`
		HeadSHA       string     `json:"head_sha"`
		CompletedAt   *time.Time `json:"completed_at"`
		DetailsURL    string     `json:"details_url"`
		HTMLURL       string     `json:"html_url"`
		Output        struct {
			Title   string `json:"title"`
			Summary string `json:"summary"`
		} `json:"output"`
	} `json:"check_runs"`
}

type ghEscalationWorkflowRunsResponse struct {
	TotalCount   *int `json:"total_count"`
	WorkflowRuns []struct {
		ID         int64      `json:"id"`
		RunAttempt int        `json:"run_attempt"`
		Name       string     `json:"name"`
		HeadSHA    string     `json:"head_sha"`
		Status     string     `json:"status"`
		Conclusion string     `json:"conclusion"`
		UpdatedAt  *time.Time `json:"updated_at"`
	} `json:"workflow_runs"`
}

// FetchEscalationSnapshot performs strictly read-only HTTP GET requests with
// same-origin Link pagination across issues, open and closed PRs, issue
// comments/timeline events, PR closing issue links, PR reviews, and PR check
// runs / workflow run attempts.
//
// Partial fetch failures, page-cap truncations, and invalid or cross-origin
// pagination links are recorded explicitly in ObservationCompleteness and
// per-target Observation fields rather than swallowed as empty slices.
func (c *GitHubClient) FetchEscalationSnapshot(ctx context.Context, repo string, opts EscalationSnapshotOptions) (Snapshot, error) {
	repo = strings.TrimSpace(repo)
	parts := strings.Split(repo, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return Snapshot{}, fmt.Errorf("invalid repository %q: expected OWNER/REPO", repo)
	}
	base := strings.TrimRight(strings.TrimSpace(c.BaseURL), "/")
	if base == "" {
		base = DefaultGitHubAPIBase
	}
	baseParsed, err := url.Parse(base)
	if err != nil || !baseParsed.IsAbs() || (baseParsed.Scheme != "http" && baseParsed.Scheme != "https") {
		return Snapshot{}, fmt.Errorf("invalid GitHub API base URL %q", base)
	}

	httpClient := c.sameOriginHTTPClient(baseParsed)

	perPage := opts.PerPage
	if perPage <= 0 || perPage > 100 {
		perPage = DefaultEscalationPerPage
	}
	maxIssuePages := resolveEscalationPageCap(opts.MaxIssuePages, opts.MaxPages, DefaultMaxEscalationPages)
	maxOpenPRPages := resolveEscalationPageCap(opts.MaxOpenPRPages, opts.MaxPages, DefaultMaxEscalationPages)
	maxClosedPRPages := resolveEscalationPageCap(opts.MaxClosedPRPages, opts.MaxPages, DefaultMaxEscalationPages)
	maxReviewPages := resolveEscalationPageCap(opts.MaxReviewPages, opts.MaxPages, DefaultMaxEscalationPages)
	maxCheckRunPages := resolveEscalationPageCap(opts.MaxCheckRunPages, opts.MaxPages, DefaultMaxEscalationPages)
	maxWorkflowRunPages := resolveEscalationPageCap(opts.MaxWorkflowRunPages, opts.MaxPages, DefaultMaxEscalationPages)
	maxCommentPages := resolveEscalationPageCap(opts.MaxCommentPages, opts.MaxPages, DefaultMaxEscalationCommentPages)
	maxTimelinePages := resolveEscalationPageCap(opts.MaxTimelinePages, opts.MaxPages, DefaultMaxEscalationPages)

	observedAt := time.Now().UTC()
	if opts.ObservedAt != nil && !opts.ObservedAt.IsZero() {
		observedAt = opts.ObservedAt.UTC()
	}
	source := strings.TrimSpace(opts.ObservationSource)
	if source == "" {
		source = DefaultEscalationObservationSource
	}

	snap := Snapshot{
		Repository:              repo,
		GeneratedAt:             observedAt,
		ObservationSource:       source,
		ObservedAt:              &observedAt,
		ObservationCompleteness: &SnapshotObservationCompleteness{},
		ControllerExport:        opts.ControllerExport,
		Issues:                  []Issue{},
		PullRequests:            []PullRequest{},
	}

	topLevelSuccessPages := 0

	// 1. Fetch open issues (paginated to completion), optionally closed issues,
	// and individually hydrate any missing TargetIssues by number.
	issuesByNum := make(map[int]Issue)
	commentCounts := make(map[int]*int)

	openIssuesURL := fmt.Sprintf("%s/repos/%s/issues?state=open&per_page=%d&sort=updated&direction=desc", base, repo, perPage)
	issuesComp, openIssuePages, err := c.fetchEscalationIssuesCollection(ctx, httpClient, baseParsed, openIssuesURL, repo, maxIssuePages, "open_issues", issuesByNum, commentCounts)
	if err != nil {
		return Snapshot{}, err
	}
	topLevelSuccessPages += openIssuePages

	if opts.IncludeClosedIssues {
		closedIssuesURL := fmt.Sprintf("%s/repos/%s/issues?state=closed&per_page=%d&sort=updated&direction=desc", base, repo, perPage)
		closedIssuesComp, closedIssuePages, err := c.fetchEscalationIssuesCollection(ctx, httpClient, baseParsed, closedIssuesURL, repo, maxIssuePages, "closed_issues", issuesByNum, commentCounts)
		if err != nil {
			return Snapshot{}, err
		}
		topLevelSuccessPages += closedIssuePages
		issuesComp = combineCollectionCompleteness(issuesComp, closedIssuesComp, len(issuesByNum))
	} else if collectionObservationComplete(issuesComp) {
		issuesComp.TotalCount = intPtr(len(issuesByNum))
	}

	targetIssues := uniqueSortedPositiveInts(opts.TargetIssues)
	for _, num := range targetIssues {
		if _, ok := issuesByNum[num]; ok {
			continue
		}
		iss, commentCount, found, err := c.fetchEscalationIssueByNumber(ctx, httpClient, base, repo, num)
		if err != nil {
			if ctx.Err() != nil {
				return Snapshot{}, ctx.Err()
			}
			markCollectionFailure(issuesComp, fmt.Sprintf("issue#%d:fetch_failed", num), sanitizeGitHubFetchError(err, 1))
			continue
		}
		topLevelSuccessPages++
		if found {
			issuesByNum[num] = iss
			commentCounts[num] = commentCount
		}
	}
	if collectionObservationComplete(issuesComp) {
		issuesComp.TotalCount = intPtr(len(issuesByNum))
	}
	snap.ObservationCompleteness.Issues = issuesComp

	// 2. Fetch open and closed pull requests separately with full pagination.
	prsByNum := make(map[int]PullRequest)

	openPRsURL := fmt.Sprintf("%s/repos/%s/pulls?state=open&per_page=%d&sort=updated&direction=desc", base, repo, perPage)
	openPRComp, openPRPages, err := c.fetchEscalationPRsCollection(ctx, httpClient, baseParsed, openPRsURL, repo, maxOpenPRPages, "open_pull_requests", prsByNum)
	if err != nil {
		return Snapshot{}, err
	}
	topLevelSuccessPages += openPRPages

	closedPRsURL := fmt.Sprintf("%s/repos/%s/pulls?state=closed&per_page=%d&sort=updated&direction=desc", base, repo, perPage)
	closedPRComp, closedPRPages, err := c.fetchEscalationPRsCollection(ctx, httpClient, baseParsed, closedPRsURL, repo, maxClosedPRPages, "closed_pull_requests", prsByNum)
	if err != nil {
		return Snapshot{}, err
	}
	topLevelSuccessPages += closedPRPages

	snap.ObservationCompleteness.OpenPullRequests = openPRComp
	snap.ObservationCompleteness.ClosedPullRequests = closedPRComp
	snap.ObservationCompleteness.PullRequests = combineCollectionCompleteness(openPRComp, closedPRComp, len(prsByNum))

	if topLevelSuccessPages == 0 {
		return snap, fmt.Errorf("total GitHub escalation fetch failure for %s: issues=%q open_prs=%q closed_prs=%q",
			repo, issuesComp.Error, openPRComp.Error, closedPRComp.Error)
	}

	// 3. Hydrate relevant issues (comments + timeline events) and discover any
	// closed PR numbers linked from issue timelines.
	relevantIssueSet := make(map[int]bool)
	var hydrateIssueNums []int
	if len(targetIssues) > 0 {
		for _, num := range targetIssues {
			relevantIssueSet[num] = true
			if _, ok := issuesByNum[num]; ok {
				hydrateIssueNums = append(hydrateIssueNums, num)
			}
		}
	} else {
		for num := range issuesByNum {
			relevantIssueSet[num] = true
			hydrateIssueNums = append(hydrateIssueNums, num)
		}
		sort.Ints(hydrateIssueNums)
	}

	timelineLinkedPRs := make(map[int]bool)
	for _, num := range hydrateIssueNums {
		iss := issuesByNum[num]

		var commentsComp *CollectionObservationCompleteness
		if cnt := commentCounts[num]; cnt != nil && *cnt == 0 {
			iss.Comments = []Comment{}
			commentsComp = &CollectionObservationCompleteness{
				Complete:   escalationBoolPtr(true),
				Truncated:  escalationBoolPtr(false),
				PageCount:  0,
				TotalCount: intPtr(0),
			}
		} else {
			comments, comp, err := c.fetchEscalationIssueComments(ctx, httpClient, baseParsed, base, repo, num, perPage, maxCommentPages)
			if err != nil {
				return Snapshot{}, err
			}
			iss.Comments = comments
			commentsComp = comp
		}

		events, linkedPRs, timelineComp, err := c.fetchEscalationIssueTimeline(ctx, httpClient, baseParsed, base, repo, num, perPage, maxTimelinePages)
		if err != nil {
			return Snapshot{}, err
		}
		iss.Events = events
		for _, prNum := range linkedPRs {
			timelineLinkedPRs[prNum] = true
		}

		obsComplete := collectionObservationComplete(commentsComp) && collectionObservationComplete(timelineComp)
		iss.Observation = &TargetObservationCompleteness{
			Complete: escalationBoolPtr(obsComplete),
			Comments: commentsComp,
			Timeline: timelineComp,
		}
		issuesByNum[num] = iss
	}

	// 4. Hydrate every open PR and every relevant closed PR (closing refs,
	// reviews, check runs + workflow run attempts).
	prNums := make([]int, 0, len(prsByNum))
	for num := range prsByNum {
		prNums = append(prNums, num)
	}
	sort.Ints(prNums)

	for _, prNum := range prNums {
		pr := prsByNum[prNum]
		if isKnownCrossRepoOrForkPR(pr, repo) {
			continue
		}
		openPR := isOpen(pr.State)
		if !openPR && strings.TrimSpace(pr.State) != "" && !opts.HydrateAllClosedPRs && !isRelevantClosedPR(pr, repo, relevantIssueSet, timelineLinkedPRs) {
			continue
		}

		closingRefs, prTimelineComp, closingRefsComp, err := c.fetchEscalationPRClosingRefs(ctx, httpClient, baseParsed, base, repo, pr, perPage, maxTimelinePages)
		if err != nil {
			return Snapshot{}, err
		}
		pr.ClosingRefs = closingRefs

		reviews, reviewsComp, err := c.fetchEscalationPRReviews(ctx, httpClient, baseParsed, base, repo, pr.Number, perPage, maxReviewPages)
		if err != nil {
			return Snapshot{}, err
		}
		pr.Reviews = reviews

		checkRuns, checkRunsComp, err := c.fetchEscalationPRChecks(ctx, httpClient, baseParsed, base, repo, pr.Number, pr.HeadSHA, perPage, maxCheckRunPages, maxWorkflowRunPages)
		if err != nil {
			return Snapshot{}, err
		}
		pr.CheckRuns = checkRuns

		obsComplete := collectionObservationComplete(closingRefsComp) &&
			collectionObservationComplete(reviewsComp) &&
			collectionObservationComplete(checkRunsComp)
		pr.Observation = &TargetObservationCompleteness{
			Complete:    escalationBoolPtr(obsComplete),
			Timeline:    prTimelineComp,
			ClosingRefs: closingRefsComp,
			Reviews:     reviewsComp,
			CheckRuns:   checkRunsComp,
		}

		// If a relevant closed PR has incomplete closing-ref history, propagate
		// the gap to closed_pull_requests so closed-PR history is never treated
		// as complete when a linked closed PR could not be verified.
		if !openPR && !collectionObservationComplete(closingRefsComp) {
			for _, ms := range closingRefsComp.MissingSources {
				markCollectionFailure(snap.ObservationCompleteness.ClosedPullRequests, ms, closingRefsComp.Error)
			}
			snap.ObservationCompleteness.PullRequests = combineCollectionCompleteness(
				snap.ObservationCompleteness.OpenPullRequests,
				snap.ObservationCompleteness.ClosedPullRequests,
				len(prsByNum),
			)
		}

		prsByNum[prNum] = pr
	}

	// 5. Materialize deterministic sorted slices.
	issueNums := make([]int, 0, len(issuesByNum))
	for num := range issuesByNum {
		issueNums = append(issueNums, num)
	}
	sort.Ints(issueNums)
	for _, num := range issueNums {
		snap.Issues = append(snap.Issues, issuesByNum[num])
	}
	for _, num := range prNums {
		snap.PullRequests = append(snap.PullRequests, prsByNum[num])
	}

	return snap, nil
}

func (c *GitHubClient) fetchEscalationIssuesCollection(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	startURL, repo string,
	maxPages int,
	sourcePrefix string,
	issuesByNum map[int]Issue,
	commentCounts map[int]*int,
) (*CollectionObservationCompleteness, int, error) {
	comp, pages, err := c.fetchPaginated(ctx, hc, baseParsed, startURL, maxPages, sourcePrefix, func(body []byte) (int, *int, error) {
		var batch []ghIssuePayload
		if err := json.Unmarshal(body, &batch); err != nil {
			return 0, nil, err
		}
		for _, gi := range batch {
			if gi.PullRequest != nil || gi.Number <= 0 {
				continue
			}
			if _, exists := issuesByNum[gi.Number]; exists {
				continue
			}
			iss := gi.toIssue()
			iss.Repository = repo
			issuesByNum[gi.Number] = iss
			commentCounts[gi.Number] = gi.Comments
		}
		return len(batch), nil, nil
	})
	return comp, pages, err
}

func (c *GitHubClient) fetchEscalationIssueByNumber(
	ctx context.Context,
	hc *http.Client,
	base, repo string,
	number int,
) (Issue, *int, bool, error) {
	reqURL := fmt.Sprintf("%s/repos/%s/issues/%d", base, repo, number)
	body, _, err := c.getBytesWithLinkHeader(ctx, hc, reqURL)
	if err != nil {
		var statusErr *githubStatusError
		if errors.As(err, &statusErr) && (statusErr.StatusCode == http.StatusNotFound || statusErr.StatusCode == http.StatusGone) {
			return Issue{}, nil, false, nil
		}
		return Issue{}, nil, false, err
	}
	var gi ghIssuePayload
	if err := json.Unmarshal(body, &gi); err != nil {
		return Issue{}, nil, false, fmt.Errorf("decode issue #%d: %w", number, err)
	}
	if gi.PullRequest != nil || gi.Number <= 0 {
		return Issue{}, nil, false, nil
	}
	iss := gi.toIssue()
	iss.Repository = repo
	return iss, gi.Comments, true, nil
}

func (c *GitHubClient) fetchEscalationPRsCollection(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	startURL, repo string,
	maxPages int,
	sourcePrefix string,
	prsByNum map[int]PullRequest,
) (*CollectionObservationCompleteness, int, error) {
	seenInState := make(map[int]bool)
	comp, pages, err := c.fetchPaginated(ctx, hc, baseParsed, startURL, maxPages, sourcePrefix, func(body []byte) (int, *int, error) {
		var batch []ghEscalationPRPayload
		if err := json.Unmarshal(body, &batch); err != nil {
			return 0, nil, err
		}
		for _, gp := range batch {
			if gp.Number <= 0 {
				continue
			}
			seenInState[gp.Number] = true
			if _, exists := prsByNum[gp.Number]; exists {
				continue
			}
			prsByNum[gp.Number] = gp.toPullRequest(repo)
		}
		return len(batch), nil, nil
	})
	if err != nil {
		return nil, pages, err
	}
	if collectionObservationComplete(comp) {
		comp.TotalCount = intPtr(len(seenInState))
	}
	return comp, pages, nil
}

func (gp ghEscalationPRPayload) toPullRequest(repo string) PullRequest {
	author := ""
	if gp.User != nil {
		author = gp.User.Login
	}
	headRepo := ""
	if gp.Head.Repo != nil {
		headRepo = gp.Head.Repo.FullName
	}
	baseRepo := ""
	if gp.Base.Repo != nil {
		baseRepo = gp.Base.Repo.FullName
	}
	var draft *bool
	if gp.Draft != nil {
		v := *gp.Draft
		draft = &v
	}
	return PullRequest{
		Number:            gp.Number,
		Repository:        repo,
		Title:             gp.Title,
		Body:              gp.Body,
		State:             gp.State,
		Draft:             draft,
		Merged:            gp.MergedAt != nil,
		Author:            author,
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
}

func (c *GitHubClient) fetchEscalationIssueComments(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	base, repo string,
	issueNum, perPage, maxPages int,
) ([]Comment, *CollectionObservationCompleteness, error) {
	type ghComment struct {
		ID                int64     `json:"id"`
		Body              string    `json:"body"`
		AuthorAssociation string    `json:"author_association"`
		CreatedAt         time.Time `json:"created_at"`
		User              *struct {
			Login string `json:"login"`
		} `json:"user"`
	}
	out := make([]Comment, 0)
	seen := make(map[int64]bool)
	startURL := fmt.Sprintf("%s/repos/%s/issues/%d/comments?per_page=%d", base, repo, issueNum, perPage)
	source := fmt.Sprintf("issue#%d:comments", issueNum)
	comp, _, err := c.fetchPaginated(ctx, hc, baseParsed, startURL, maxPages, source, func(body []byte) (int, *int, error) {
		var raw []ghComment
		if err := json.Unmarshal(body, &raw); err != nil {
			return 0, nil, err
		}
		for _, item := range raw {
			if item.ID > 0 {
				if seen[item.ID] {
					continue
				}
				seen[item.ID] = true
			}
			author := ""
			if item.User != nil {
				author = item.User.Login
			}
			out = append(out, Comment{
				ID:                item.ID,
				Author:            author,
				AuthorAssociation: item.AuthorAssociation,
				Body:              item.Body,
				CreatedAt:         item.CreatedAt,
			})
		}
		return len(raw), nil, nil
	})
	if err != nil {
		return nil, nil, err
	}
	if collectionObservationComplete(comp) {
		comp.TotalCount = intPtr(len(out))
	}
	return out, comp, nil
}

func (c *GitHubClient) fetchEscalationIssueTimeline(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	base, repo string,
	issueNum, perPage, maxPages int,
) ([]IssueEvent, []int, *CollectionObservationCompleteness, error) {
	out := make([]IssueEvent, 0)
	seenIDs := make(map[int64]bool)
	var linkedPRs []int
	startURL := fmt.Sprintf("%s/repos/%s/issues/%d/timeline?per_page=%d", base, repo, issueNum, perPage)
	source := fmt.Sprintf("issue#%d:timeline", issueNum)
	comp, _, err := c.fetchPaginated(ctx, hc, baseParsed, startURL, maxPages, source, func(body []byte) (int, *int, error) {
		var raw []ghEscalationTimelineEventPayload
		if err := json.Unmarshal(body, &raw); err != nil {
			return 0, nil, err
		}
		for _, item := range raw {
			evName := strings.TrimSpace(item.Event)
			if evName == "" {
				continue
			}
			if prNum := extractTimelineLinkedPRNumber(item, repo); prNum > 0 {
				linkedPRs = appendUniqueInt(linkedPRs, prNum)
			}
			if strings.EqualFold(evName, "commented") {
				continue
			}
			if item.ID > 0 {
				if seenIDs[item.ID] {
					continue
				}
				seenIDs[item.ID] = true
			}
			label := ""
			if item.Label != nil {
				label = item.Label.Name
			}
			actor := ""
			if item.Actor != nil {
				actor = item.Actor.Login
			}
			assoc := strings.TrimSpace(item.ActorAssociation)
			if assoc == "" {
				assoc = strings.TrimSpace(item.AuthorAssociation)
			}
			out = append(out, IssueEvent{
				ID:               item.ID,
				Event:            evName,
				Label:            label,
				Actor:            actor,
				ActorAssociation: assoc,
				CreatedAt:        item.CreatedAt,
			})
		}
		return len(raw), nil, nil
	})
	if err != nil {
		return nil, nil, nil, err
	}
	sort.Ints(linkedPRs)
	if collectionObservationComplete(comp) {
		comp.TotalCount = intPtr(len(out))
	}
	return out, linkedPRs, comp, nil
}

func (c *GitHubClient) fetchEscalationPRClosingRefs(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	base, repo string,
	pr PullRequest,
	perPage, maxPages int,
) ([]ClosingIssueRef, *CollectionObservationCompleteness, *CollectionObservationCompleteness, error) {
	connected := make(map[string]ClosingIssueRef)
	disconnected := make(map[string]bool)
	eventCount := 0
	startURL := fmt.Sprintf("%s/repos/%s/issues/%d/timeline?per_page=%d", base, repo, pr.Number, perPage)
	source := fmt.Sprintf("pr#%d:closing_refs", pr.Number)
	timelineComp, _, err := c.fetchPaginated(ctx, hc, baseParsed, startURL, maxPages, source, func(body []byte) (int, *int, error) {
		var raw []ghEscalationTimelineEventPayload
		if err := json.Unmarshal(body, &raw); err != nil {
			return 0, nil, err
		}
		for _, item := range raw {
			evName := strings.ToLower(strings.TrimSpace(item.Event))
			if evName != "" {
				eventCount++
			}
			if evName != "connected" && evName != "disconnected" {
				continue
			}
			ref, ok := extractTimelineConnectedIssueRef(item, repo, pr)
			if !ok {
				continue
			}
			key := fmt.Sprintf("%s#%d", strings.ToLower(ref.Repository), ref.Issue)
			if evName == "connected" {
				connected[key] = ref
				delete(disconnected, key)
			} else {
				delete(connected, key)
				disconnected[key] = true
			}
		}
		return len(raw), nil, nil
	})
	if err != nil {
		return nil, nil, nil, err
	}

	if !collectionObservationComplete(timelineComp) {
		closingComp := cloneCollectionCompleteness(timelineComp)
		return nil, timelineComp, closingComp, nil
	}

	// Combine canonical body closing refs (excluding explicitly disconnected
	// links) with timeline-connected same-repo refs.
	refsByKey := make(map[string]ClosingIssueRef, len(connected))
	for k, ref := range connected {
		refsByKey[k] = ref
	}
	for _, issueNum := range extractSameRepoClosingRefs(pr.Body, repo) {
		key := fmt.Sprintf("%s#%d", strings.ToLower(repo), issueNum)
		if disconnected[key] {
			continue
		}
		refsByKey[key] = ClosingIssueRef{
			Repository: repo,
			Issue:      issueNum,
		}
	}

	refs := make([]ClosingIssueRef, 0, len(refsByKey))
	for _, ref := range refsByKey {
		refs = append(refs, ref)
	}
	sort.Slice(refs, func(i, j int) bool {
		if !strings.EqualFold(refs[i].Repository, refs[j].Repository) {
			return strings.ToLower(refs[i].Repository) < strings.ToLower(refs[j].Repository)
		}
		return refs[i].Issue < refs[j].Issue
	})

	timelineComp.TotalCount = intPtr(eventCount)
	closingComp := &CollectionObservationCompleteness{
		Complete:   escalationBoolPtr(true),
		Truncated:  escalationBoolPtr(false),
		PageCount:  timelineComp.PageCount,
		TotalCount: intPtr(len(refs)),
	}
	return refs, timelineComp, closingComp, nil
}

func (c *GitHubClient) fetchEscalationPRReviews(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	base, repo string,
	prNum, perPage, maxPages int,
) ([]ReviewComment, *CollectionObservationCompleteness, error) {
	out := make([]ReviewComment, 0)
	seenByID := make(map[int64]ReviewComment)
	startURL := fmt.Sprintf("%s/repos/%s/pulls/%d/reviews?per_page=%d", base, repo, prNum, perPage)
	source := fmt.Sprintf("pr#%d:reviews", prNum)
	comp, _, err := c.fetchPaginated(ctx, hc, baseParsed, startURL, maxPages, source, func(body []byte) (int, *int, error) {
		var raw []ghEscalationReviewPayload
		if err := json.Unmarshal(body, &raw); err != nil {
			return 0, nil, err
		}
		for _, r := range raw {
			author := ""
			if r.User != nil {
				author = r.User.Login
			}
			var submittedAt *time.Time
			var createdAt time.Time
			if r.SubmittedAt != nil && !r.SubmittedAt.IsZero() {
				ts := r.SubmittedAt.UTC()
				submittedAt = &ts
				createdAt = ts
			}
			// Preserve exact upstream review ID (never synthesize) and exact
			// upstream commit_id (never abbreviate or substitute pr.HeadSHA).
			rc := ReviewComment{
				ID:                r.ID,
				Author:            author,
				AuthorAssociation: r.AuthorAssociation,
				State:             r.State,
				CommitID:          r.CommitID,
				HeadSHA:           r.CommitID,
				Body:              r.Body,
				SubmittedAt:       submittedAt,
				CreatedAt:         createdAt,
			}
			if rc.ID > 0 {
				if prev, exists := seenByID[rc.ID]; exists {
					// Skip only exact pagination duplicates; preserve conflicting
					// records with the same ID so the evaluator flags them.
					if prev.State == rc.State && prev.CommitID == rc.CommitID &&
						strings.EqualFold(prev.Author, rc.Author) && prev.Body == rc.Body {
						continue
					}
				} else {
					seenByID[rc.ID] = rc
				}
			}
			out = append(out, rc)
		}
		return len(raw), nil, nil
	})
	if err != nil {
		return nil, nil, err
	}
	if collectionObservationComplete(comp) {
		comp.TotalCount = intPtr(len(out))
	}
	return out, comp, nil
}

func (c *GitHubClient) fetchEscalationPRChecks(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	base, repo string,
	prNum int,
	headSHA string,
	perPage, maxCheckRunPages, maxWorkflowRunPages int,
) ([]CheckRun, *CollectionObservationCompleteness, error) {
	headSHA = strings.TrimSpace(headSHA)
	if headSHA == "" {
		return []CheckRun{}, &CollectionObservationCompleteness{
			Complete:       escalationBoolPtr(false),
			Truncated:      escalationBoolPtr(false),
			PageCount:      0,
			Error:          fmt.Sprintf("pr#%d missing head_sha for check runs lookup", prNum),
			MissingSources: []string{fmt.Sprintf("pr#%d:check_runs:head_sha_missing", prNum)},
		}, nil
	}

	checks := make([]CheckRun, 0)
	seenCheckIDs := make(map[int64]bool)
	checkURL := fmt.Sprintf("%s/repos/%s/commits/%s/check-runs?per_page=%d", base, repo, url.PathEscape(headSHA), perPage)
	checkSource := fmt.Sprintf("pr#%d:check_runs", prNum)
	checksComp, _, err := c.fetchPaginated(ctx, hc, baseParsed, checkURL, maxCheckRunPages, checkSource, func(body []byte) (int, *int, error) {
		var raw ghEscalationCheckRunsResponse
		if err := json.Unmarshal(body, &raw); err != nil {
			return 0, nil, err
		}
		for _, cr := range raw.CheckRuns {
			if cr.ID > 0 {
				if seenCheckIDs[cr.ID] {
					continue
				}
				seenCheckIDs[cr.ID] = true
			}
			wfRunID := cr.WorkflowRunID
			if wfRunID <= 0 {
				wfRunID = extractWorkflowRunIDFromURL(cr.DetailsURL)
			}
			if wfRunID <= 0 {
				wfRunID = extractWorkflowRunIDFromURL(cr.HTMLURL)
			}
			var errLines []string
			if strings.TrimSpace(cr.Output.Title) != "" {
				errLines = append(errLines, cr.Output.Title)
			}
			var completedAt *time.Time
			if cr.CompletedAt != nil && !cr.CompletedAt.IsZero() {
				ts := cr.CompletedAt.UTC()
				completedAt = &ts
			}
			checks = append(checks, CheckRun{
				ID:            cr.ID,
				WorkflowRunID: wfRunID,
				RunAttempt:    cr.RunAttempt,
				Name:          cr.Name,
				Status:        cr.Status,
				Conclusion:    cr.Conclusion,
				HeadSHA:       cr.HeadSHA,
				CompletedAt:   completedAt,
				ErrorLines:    errLines,
				RawLog:        cr.Output.Summary,
			})
		}
		return len(raw.CheckRuns), raw.TotalCount, nil
	})
	if err != nil {
		return nil, nil, err
	}

	type wfRunInfo struct {
		id          int64
		runAttempt  int
		name        string
		headSHA     string
		status      string
		conclusion  string
		completedAt *time.Time
	}
	type wfRunKey struct {
		id      int64
		attempt int
	}
	wfRuns := make([]wfRunInfo, 0)
	seenWFKeys := make(map[wfRunKey]bool)
	latestAttemptByRunID := make(map[int64]int)
	wfURL := fmt.Sprintf("%s/repos/%s/actions/runs?head_sha=%s&per_page=%d", base, repo, url.QueryEscape(headSHA), perPage)
	wfSource := fmt.Sprintf("pr#%d:workflow_runs", prNum)
	wfComp, _, err := c.fetchPaginated(ctx, hc, baseParsed, wfURL, maxWorkflowRunPages, wfSource, func(body []byte) (int, *int, error) {
		var raw ghEscalationWorkflowRunsResponse
		if err := json.Unmarshal(body, &raw); err != nil {
			return 0, nil, err
		}
		for _, r := range raw.WorkflowRuns {
			key := wfRunKey{id: r.ID, attempt: r.RunAttempt}
			if r.ID > 0 {
				if seenWFKeys[key] {
					continue
				}
				seenWFKeys[key] = true
				if r.RunAttempt > latestAttemptByRunID[r.ID] {
					latestAttemptByRunID[r.ID] = r.RunAttempt
				}
			}
			var completedAt *time.Time
			if r.UpdatedAt != nil && !r.UpdatedAt.IsZero() {
				ts := r.UpdatedAt.UTC()
				completedAt = &ts
			}
			wfRuns = append(wfRuns, wfRunInfo{
				id:          r.ID,
				runAttempt:  r.RunAttempt,
				name:        r.Name,
				headSHA:     r.HeadSHA,
				status:      r.Status,
				conclusion:  r.Conclusion,
				completedAt: completedAt,
			})
		}
		return len(raw.WorkflowRuns), raw.TotalCount, nil
	})
	if err != nil {
		return nil, nil, err
	}

	referencedRunAttempts := make(map[wfRunKey]bool)
	for i := range checks {
		if checks[i].WorkflowRunID > 0 {
			if checks[i].RunAttempt <= 0 {
				if attempt, ok := latestAttemptByRunID[checks[i].WorkflowRunID]; ok && attempt > 0 {
					checks[i].RunAttempt = attempt
				}
			}
			referencedRunAttempts[wfRunKey{id: checks[i].WorkflowRunID, attempt: checks[i].RunAttempt}] = true
		}
	}
	for _, info := range wfRuns {
		if info.id > 0 && referencedRunAttempts[wfRunKey{id: info.id, attempt: info.runAttempt}] {
			continue
		}
		checks = append(checks, CheckRun{
			WorkflowRunID: info.id,
			RunAttempt:    info.runAttempt,
			Name:          info.name,
			Status:        info.status,
			Conclusion:    info.conclusion,
			HeadSHA:       info.headSHA,
			CompletedAt:   info.completedAt,
		})
	}

	combined := combineCollectionCompleteness(checksComp, wfComp, len(checks))
	return checks, combined, nil
}

func (c *GitHubClient) fetchPaginated(
	ctx context.Context,
	hc *http.Client,
	baseParsed *url.URL,
	startURL string,
	maxPages int,
	sourcePrefix string,
	decodePage func(body []byte) (int, *int, error),
) (*CollectionObservationCompleteness, int, error) {
	visited := make(map[string]bool)
	nextURL := startURL
	pagesFetched := 0
	totalItems := 0
	hasReportedTotal := false
	maxReportedTotal := 0

	for page := 1; nextURL != ""; page++ {
		if ctx.Err() != nil {
			return nil, pagesFetched, ctx.Err()
		}
		if page > maxPages {
			return &CollectionObservationCompleteness{
				Complete:       escalationBoolPtr(false),
				Truncated:      escalationBoolPtr(true),
				PageCount:      pagesFetched,
				Error:          fmt.Sprintf("%s reached page cap (%d) before pagination completed", sourcePrefix, maxPages),
				MissingSources: []string{sourcePrefix + ":page_cap_reached"},
			}, pagesFetched, nil
		}
		if visited[nextURL] {
			return &CollectionObservationCompleteness{
				Complete:       escalationBoolPtr(false),
				Truncated:      escalationBoolPtr(true),
				PageCount:      pagesFetched,
				Error:          fmt.Sprintf("%s detected pagination cycle on page %d", sourcePrefix, page),
				MissingSources: []string{sourcePrefix + ":pagination_cycle"},
			}, pagesFetched, nil
		}
		visited[nextURL] = true

		body, linkHeader, err := c.getBytesWithLinkHeader(ctx, hc, nextURL)
		if err != nil {
			if ctx.Err() != nil {
				return nil, pagesFetched, ctx.Err()
			}
			return &CollectionObservationCompleteness{
				Complete:       escalationBoolPtr(false),
				Truncated:      escalationBoolPtr(true),
				PageCount:      pagesFetched,
				Error:          sanitizeGitHubFetchError(err, page),
				MissingSources: []string{fmt.Sprintf("%s:page_%d_fetch_failed", sourcePrefix, page)},
			}, pagesFetched, nil
		}
		pagesFetched++

		n, reportedTotal, err := decodePage(body)
		if err != nil {
			return &CollectionObservationCompleteness{
				Complete:       escalationBoolPtr(false),
				Truncated:      escalationBoolPtr(true),
				PageCount:      pagesFetched,
				Error:          sanitizeLogLine(fmt.Sprintf("decode page %d: %v", page, err)),
				MissingSources: []string{fmt.Sprintf("%s:page_%d_decode_failed", sourcePrefix, page)},
			}, pagesFetched, nil
		}
		totalItems += n
		if reportedTotal != nil && *reportedTotal > maxReportedTotal {
			maxReportedTotal = *reportedTotal
			hasReportedTotal = true
		}

		candidateNext, linkErr := parseNextLinkStrict(linkHeader)
		if linkErr != nil {
			return &CollectionObservationCompleteness{
				Complete:       escalationBoolPtr(false),
				Truncated:      escalationBoolPtr(true),
				PageCount:      pagesFetched,
				Error:          sanitizeLogLine(linkErr.Error()),
				MissingSources: []string{sourcePrefix + ":invalid_next_link"},
			}, pagesFetched, nil
		}
		if candidateNext != "" {
			if err := validateSameOriginNextURL(baseParsed, candidateNext); err != nil {
				return &CollectionObservationCompleteness{
					Complete:       escalationBoolPtr(false),
					Truncated:      escalationBoolPtr(true),
					PageCount:      pagesFetched,
					Error:          sanitizeLogLine(err.Error()),
					MissingSources: []string{sourcePrefix + ":cross_origin_next_link"},
				}, pagesFetched, nil
			}
		}
		nextURL = candidateNext
	}

	if hasReportedTotal && maxReportedTotal > totalItems {
		return &CollectionObservationCompleteness{
			Complete:       escalationBoolPtr(false),
			Truncated:      escalationBoolPtr(true),
			PageCount:      pagesFetched,
			Error:          fmt.Sprintf("%s returned %d of %d reported items without rel=\"next\" link", sourcePrefix, totalItems, maxReportedTotal),
			MissingSources: []string{sourcePrefix + ":missing_next_page"},
		}, pagesFetched, nil
	}

	return &CollectionObservationCompleteness{
		Complete:   escalationBoolPtr(true),
		Truncated:  escalationBoolPtr(false),
		PageCount:  pagesFetched,
		TotalCount: intPtr(totalItems),
	}, pagesFetched, nil
}

func (c *GitHubClient) getBytesWithLinkHeader(ctx context.Context, hc *http.Client, targetURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "planfi-factory-control")
	if c.Token != "" {
		req.Header.Set("Authorization", "Bearer "+c.Token)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, "", err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", &githubStatusError{URL: targetURL, StatusCode: resp.StatusCode}
	}
	return body, resp.Header.Get("Link"), nil
}

func (c *GitHubClient) sameOriginHTTPClient(baseParsed *url.URL) *http.Client {
	var hcCopy http.Client
	if c.HTTPClient != nil {
		hcCopy = *c.HTTPClient
	} else {
		hcCopy = http.Client{Timeout: 30 * time.Second}
	}
	prevCheck := hcCopy.CheckRedirect
	hcCopy.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if req.Method != http.MethodGet {
			return fmt.Errorf("blocked non-GET redirect method %q", req.Method)
		}
		if err := validateSameOriginNextURL(baseParsed, req.URL.String()); err != nil {
			return fmt.Errorf("blocked cross-origin redirect: %w", err)
		}
		if prevCheck != nil {
			return prevCheck(req, via)
		}
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		return nil
	}
	return &hcCopy
}

func resolveEscalationPageCap(specific, global, fallback int) int {
	if specific > 0 {
		return specific
	}
	if global > 0 {
		return global
	}
	return fallback
}

// parseNextLinkStrict parses an RFC 8288 Link header for rel="next". Unlike
// parseNextLink, malformed, empty, or conflicting rel="next" entries return an
// explicit error so pagination gaps cannot be silently treated as completion.
func parseNextLinkStrict(header string) (string, error) {
	if strings.TrimSpace(header) == "" {
		return "", nil
	}
	entries := splitLinkEntries(header)
	var nextURL string
	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		segs := splitLinkParams(entry)
		if len(segs) < 2 {
			continue
		}
		isNext := false
		for _, param := range segs[1:] {
			if linkParamHasRelNext(param) {
				isNext = true
				break
			}
		}
		if !isNext {
			continue
		}
		target := strings.TrimSpace(segs[0])
		if !strings.HasPrefix(target, "<") || !strings.HasSuffix(target, ">") {
			return "", errors.New(`malformed rel="next" Link target`)
		}
		inner := strings.TrimSpace(target[1 : len(target)-1])
		if inner == "" {
			return "", errors.New(`empty rel="next" Link target`)
		}
		if nextURL != "" && nextURL != inner {
			return "", errors.New(`conflicting rel="next" Link headers`)
		}
		nextURL = inner
	}
	return nextURL, nil
}

func splitLinkEntries(header string) []string {
	var out []string
	inAngle := false
	inQuote := false
	start := 0
	for i := 0; i < len(header); i++ {
		switch header[i] {
		case '<':
			if !inQuote {
				inAngle = true
			}
		case '>':
			if !inQuote {
				inAngle = false
			}
		case '"':
			if !inAngle {
				inQuote = !inQuote
			}
		case ',':
			if !inAngle && !inQuote {
				out = append(out, header[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, header[start:])
	return out
}

func splitLinkParams(entry string) []string {
	var out []string
	inAngle := false
	inQuote := false
	start := 0
	for i := 0; i < len(entry); i++ {
		switch entry[i] {
		case '<':
			if !inQuote {
				inAngle = true
			}
		case '>':
			if !inQuote {
				inAngle = false
			}
		case '"':
			if !inAngle {
				inQuote = !inQuote
			}
		case ';':
			if !inAngle && !inQuote {
				out = append(out, entry[start:i])
				start = i + 1
			}
		}
	}
	out = append(out, entry[start:])
	return out
}

func linkParamHasRelNext(param string) bool {
	eq := strings.IndexByte(param, '=')
	if eq <= 0 {
		return false
	}
	key := strings.TrimSpace(param[:eq])
	if !strings.EqualFold(key, "rel") {
		return false
	}
	val := strings.TrimSpace(param[eq+1:])
	if len(val) >= 2 && strings.HasPrefix(val, `"`) && strings.HasSuffix(val, `"`) {
		val = val[1 : len(val)-1]
	}
	for _, tok := range strings.Fields(val) {
		if strings.EqualFold(tok, "next") {
			return true
		}
	}
	return false
}

func validateSameOriginNextURL(baseParsed *url.URL, nextRaw string) error {
	nextParsed, err := url.Parse(strings.TrimSpace(nextRaw))
	if err != nil {
		return fmt.Errorf("invalid next Link URL: %v", err)
	}
	if !nextParsed.IsAbs() {
		return errors.New("non-absolute next Link URL rejected")
	}
	if nextParsed.User != nil {
		return errors.New("next Link URL with embedded credentials rejected")
	}
	if !strings.EqualFold(nextParsed.Scheme, baseParsed.Scheme) {
		return fmt.Errorf("cross-scheme next Link URL rejected (%s != %s)", nextParsed.Scheme, baseParsed.Scheme)
	}
	if canonicalHostPort(nextParsed) != canonicalHostPort(baseParsed) {
		return fmt.Errorf("cross-origin next Link URL rejected (%s != %s)", nextParsed.Host, baseParsed.Host)
	}
	escapedPath := strings.ToLower(nextParsed.EscapedPath())
	if strings.Contains("/"+nextParsed.Path+"/", "/../") || strings.Contains(escapedPath, "%2e%2e") {
		return errors.New("next Link URL with path traversal rejected")
	}
	basePrefix := strings.TrimRight(baseParsed.Path, "/")
	if basePrefix != "" {
		if nextParsed.Path != basePrefix && !strings.HasPrefix(nextParsed.Path, basePrefix+"/") {
			return errors.New("next Link URL escapes API base path")
		}
	}
	return nil
}

func canonicalHostPort(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if port == "" {
		switch strings.ToLower(u.Scheme) {
		case "https":
			port = "443"
		case "http":
			port = "80"
		}
	}
	return net.JoinHostPort(host, port)
}

func sanitizeGitHubFetchError(err error, page int) string {
	var statusErr *githubStatusError
	if errors.As(err, &statusErr) {
		return fmt.Sprintf("page %d returned HTTP %d", page, statusErr.StatusCode)
	}
	return sanitizeLogLine(fmt.Sprintf("page %d fetch failed: %v", page, err))
}

func combineCollectionCompleteness(a, b *CollectionObservationCompleteness, totalCount int) *CollectionObservationCompleteness {
	complete := collectionObservationComplete(a) && collectionObservationComplete(b)
	truncated := (a != nil && a.Truncated != nil && *a.Truncated) || (b != nil && b.Truncated != nil && *b.Truncated)
	pages := 0
	var errs []string
	var missing []string
	for _, c := range []*CollectionObservationCompleteness{a, b} {
		if c == nil {
			continue
		}
		pages += c.PageCount
		if strings.TrimSpace(c.Error) != "" {
			errs = append(errs, strings.TrimSpace(c.Error))
		}
		missing = append(missing, c.MissingSources...)
	}
	out := &CollectionObservationCompleteness{
		Complete:       escalationBoolPtr(complete),
		Truncated:      escalationBoolPtr(truncated),
		PageCount:      pages,
		Error:          strings.Join(errs, "; "),
		MissingSources: dedupeSortedStrings(missing),
	}
	if complete {
		out.TotalCount = intPtr(totalCount)
	}
	return out
}

func cloneCollectionCompleteness(c *CollectionObservationCompleteness) *CollectionObservationCompleteness {
	if c == nil {
		return nil
	}
	cp := *c
	if c.Complete != nil {
		v := *c.Complete
		cp.Complete = &v
	}
	if c.Truncated != nil {
		v := *c.Truncated
		cp.Truncated = &v
	}
	if c.TotalCount != nil {
		v := *c.TotalCount
		cp.TotalCount = &v
	}
	if len(c.MissingSources) > 0 {
		cp.MissingSources = append([]string(nil), c.MissingSources...)
	}
	return &cp
}

func markCollectionFailure(c *CollectionObservationCompleteness, missingSource, errMsg string) {
	if c == nil {
		return
	}
	c.Complete = escalationBoolPtr(false)
	c.Truncated = escalationBoolPtr(true)
	c.TotalCount = nil
	if strings.TrimSpace(missingSource) != "" {
		c.MissingSources = dedupeSortedStrings(append(c.MissingSources, missingSource))
	}
	if strings.TrimSpace(errMsg) != "" {
		if strings.TrimSpace(c.Error) == "" {
			c.Error = strings.TrimSpace(errMsg)
		} else if !strings.Contains(c.Error, errMsg) {
			c.Error = c.Error + "; " + strings.TrimSpace(errMsg)
		}
	}
}

func isKnownCrossRepoOrForkPR(pr PullRequest, repo string) bool {
	headRepo := strings.TrimSpace(pr.HeadRepoFullName)
	baseRepo := strings.TrimSpace(pr.BaseRepoFullName)
	if repo != "" {
		if baseRepo != "" && !strings.EqualFold(baseRepo, repo) {
			return true
		}
		if headRepo != "" && !strings.EqualFold(headRepo, repo) {
			return true
		}
	}
	if headRepo != "" && baseRepo != "" && !strings.EqualFold(headRepo, baseRepo) {
		return true
	}
	return false
}

func isRelevantClosedPR(pr PullRequest, repo string, relevantIssues map[int]bool, timelineLinkedPRs map[int]bool) bool {
	if timelineLinkedPRs[pr.Number] {
		return true
	}
	for _, n := range extractSameRepoClosingRefs(pr.Body, repo) {
		if relevantIssues[n] {
			return true
		}
	}
	for _, n := range extractOwnershipBranchIssues(pr.HeadRef) {
		if relevantIssues[n] {
			return true
		}
	}
	return false
}

func extractTimelineLinkedPRNumber(ev ghEscalationTimelineEventPayload, repo string) int {
	var item *ghTimelineLinkedItem
	switch strings.ToLower(strings.TrimSpace(ev.Event)) {
	case "cross-referenced":
		if ev.Source != nil && ev.Source.Issue != nil && ev.Source.Issue.PullRequest != nil {
			item = ev.Source.Issue
		}
	case "connected":
		if ev.Source != nil && ev.Source.Issue != nil && ev.Source.Issue.PullRequest != nil {
			item = ev.Source.Issue
		} else if ev.Issue != nil && ev.Issue.PullRequest != nil {
			item = ev.Issue
		} else if ev.Subject != nil && ev.Subject.PullRequest != nil {
			item = ev.Subject
		}
	default:
		return 0
	}
	if item == nil || item.Number <= 0 {
		return 0
	}
	itemRepo := timelineItemRepo(item)
	if itemRepo != "" && repo != "" && !strings.EqualFold(itemRepo, repo) {
		return 0
	}
	return item.Number
}

func extractTimelineConnectedIssueRef(ev ghEscalationTimelineEventPayload, repo string, pr PullRequest) (ClosingIssueRef, bool) {
	var item *ghTimelineLinkedItem
	switch {
	case ev.Issue != nil && ev.Issue.Number > 0:
		item = ev.Issue
	case ev.Subject != nil && ev.Subject.Number > 0:
		item = ev.Subject
	case ev.Source != nil && ev.Source.Issue != nil && ev.Source.Issue.Number > 0:
		item = ev.Source.Issue
	default:
		return ClosingIssueRef{}, false
	}
	if item.PullRequest != nil {
		return ClosingIssueRef{}, false
	}
	itemRepo := timelineItemRepo(item)
	if itemRepo != "" {
		if repo != "" && !strings.EqualFold(itemRepo, repo) {
			return ClosingIssueRef{}, false
		}
		return ClosingIssueRef{Repository: itemRepo, Issue: item.Number}, true
	}
	if repo != "" && (strings.EqualFold(strings.TrimSpace(pr.BaseRepoFullName), repo) || strings.EqualFold(strings.TrimSpace(pr.Repository), repo)) {
		return ClosingIssueRef{Repository: repo, Issue: item.Number}, true
	}
	return ClosingIssueRef{}, false
}

func timelineItemRepo(item *ghTimelineLinkedItem) string {
	if item == nil {
		return ""
	}
	if item.Repository != nil && strings.TrimSpace(item.Repository.FullName) != "" {
		return strings.TrimSpace(item.Repository.FullName)
	}
	if strings.TrimSpace(item.RepositoryURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(item.RepositoryURL)); err == nil {
			segs := strings.Split(strings.Trim(u.Path, "/"), "/")
			for i := 0; i+2 < len(segs); i++ {
				if segs[i] == "repos" && segs[i+1] != "" && segs[i+2] != "" {
					return segs[i+1] + "/" + segs[i+2]
				}
			}
		}
	}
	return ""
}

func extractWorkflowRunIDFromURL(rawURL string) int64 {
	if strings.TrimSpace(rawURL) == "" {
		return 0
	}
	m := actionsRunURLRe.FindStringSubmatch(rawURL)
	if len(m) != 2 {
		return 0
	}
	id, err := strconv.ParseInt(m[1], 10, 64)
	if err != nil || id <= 0 {
		return 0
	}
	return id
}

func escalationBoolPtr(v bool) *bool {
	return &v
}
