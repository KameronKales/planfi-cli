package factorycontrol

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeGitHubState struct {
	mu sync.Mutex

	repo           string
	nonGETMethods  []string
	requestedPaths []string

	openIssuePages   map[int][]map[string]any
	closedIssuePages map[int][]map[string]any
	issuesByNumber   map[int]map[string]any

	openPRPages   map[int][]map[string]any
	closedPRPages map[int][]map[string]any

	issueCommentPages  map[int]map[int][]map[string]any
	issueTimelinePages map[int]map[int][]map[string]any
	prReviewPages      map[int]map[int][]map[string]any
	checkRunPages      map[string]map[int]map[string]any
	workflowRunPages   map[string]map[int]map[string]any

	// Fault injection hooks keyed by "<path>?<state/head_sha>&page=<N>" or simple custom func.
	overrideHandler func(w http.ResponseWriter, r *http.Request, serverURL string) bool
}

func newFakeGitHubServer(t *testing.T, st *fakeGitHubState) *httptest.Server {
	t.Helper()
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st.mu.Lock()
		if r.Method != http.MethodGet {
			st.nonGETMethods = append(st.nonGETMethods, r.Method+" "+r.URL.Path)
		}
		st.requestedPaths = append(st.requestedPaths, r.URL.RequestURI())
		override := st.overrideHandler
		st.mu.Unlock()

		if override != nil && override(w, r, srv.URL) {
			return
		}

		w.Header().Set("Content-Type", "application/json")
		prefix := "/repos/" + st.repo
		if !strings.HasPrefix(r.URL.Path, prefix) {
			http.NotFound(w, r)
			return
		}
		rel := strings.TrimPrefix(r.URL.Path, prefix)
		page := 1
		if rawPage := r.URL.Query().Get("page"); rawPage != "" {
			if p, err := strconv.Atoi(rawPage); err == nil && p > 0 {
				page = p
			}
		}

		writePaginated := func(pages map[int][]map[string]any, baseQuery string) {
			items := pages[page]
			if items == nil {
				items = []map[string]any{}
			}
			if _, hasNext := pages[page+1]; hasNext {
				sep := "?"
				if baseQuery != "" {
					sep = "?" + baseQuery + "&"
				}
				w.Header().Set("Link", fmt.Sprintf(`<%s%s%spage=%d>; rel="next"`, srv.URL, r.URL.Path, sep, page+1))
			}
			_ = json.NewEncoder(w).Encode(items)
		}

		switch {
		case rel == "/issues":
			state := r.URL.Query().Get("state")
			if state == "closed" {
				writePaginated(st.closedIssuePages, "state=closed&per_page=100")
				return
			}
			writePaginated(st.openIssuePages, "state=open&per_page=100")
			return

		case rel == "/pulls":
			state := r.URL.Query().Get("state")
			if state == "closed" {
				writePaginated(st.closedPRPages, "state=closed&per_page=100")
				return
			}
			writePaginated(st.openPRPages, "state=open&per_page=100")
			return

		case rel == "/actions/runs":
			sha := r.URL.Query().Get("head_sha")
			pages := st.workflowRunPages[sha]
			payload := pages[page]
			if payload == nil {
				payload = map[string]any{"total_count": 0, "workflow_runs": []any{}}
			}
			if _, hasNext := pages[page+1]; hasNext {
				w.Header().Set("Link", fmt.Sprintf(`<%s%s?head_sha=%s&per_page=100&page=%d>; rel="next"`, srv.URL, r.URL.Path, sha, page+1))
			}
			_ = json.NewEncoder(w).Encode(payload)
			return

		case strings.HasPrefix(rel, "/commits/") && strings.HasSuffix(rel, "/check-runs"):
			sha := strings.TrimSuffix(strings.TrimPrefix(rel, "/commits/"), "/check-runs")
			pages := st.checkRunPages[sha]
			payload := pages[page]
			if payload == nil {
				payload = map[string]any{"total_count": 0, "check_runs": []any{}}
			}
			if _, hasNext := pages[page+1]; hasNext {
				w.Header().Set("Link", fmt.Sprintf(`<%s%s?per_page=100&page=%d>; rel="next"`, srv.URL, r.URL.Path, page+1))
			}
			_ = json.NewEncoder(w).Encode(payload)
			return

		case strings.HasPrefix(rel, "/issues/"):
			rest := strings.TrimPrefix(rel, "/issues/")
			parts := strings.Split(rest, "/")
			num, err := strconv.Atoi(parts[0])
			if err != nil {
				http.NotFound(w, r)
				return
			}
			if len(parts) == 1 {
				item, ok := st.issuesByNumber[num]
				if !ok {
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(item)
				return
			}
			switch parts[1] {
			case "comments":
				writePaginated(st.issueCommentPages[num], "per_page=100")
				return
			case "timeline":
				writePaginated(st.issueTimelinePages[num], "per_page=100")
				return
			}

		case strings.HasPrefix(rel, "/pulls/"):
			rest := strings.TrimPrefix(rel, "/pulls/")
			parts := strings.Split(rest, "/")
			num, err := strconv.Atoi(parts[0])
			if err != nil || len(parts) != 2 || parts[1] != "reviews" {
				http.NotFound(w, r)
				return
			}
			writePaginated(st.prReviewPages[num], "per_page=100")
			return
		}

		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func makeIncidentFakeGitHubState(in EscalationGoldenFixtureInput) *fakeGitHubState {
	st := &fakeGitHubState{
		repo:               in.Snapshot.Repository,
		openIssuePages:     map[int][]map[string]any{},
		closedIssuePages:   map[int][]map[string]any{},
		issuesByNumber:     map[int]map[string]any{},
		openPRPages:        map[int][]map[string]any{},
		closedPRPages:      map[int][]map[string]any{},
		issueCommentPages:  map[int]map[int][]map[string]any{},
		issueTimelinePages: map[int]map[int][]map[string]any{},
		prReviewPages:      map[int]map[int][]map[string]any{},
		checkRunPages:      map[string]map[int]map[string]any{},
		workflowRunPages:   map[string]map[int]map[string]any{},
	}

	for _, iss := range in.Snapshot.Issues {
		labels := make([]map[string]any, 0, len(iss.Labels))
		for _, l := range iss.Labels {
			labels = append(labels, map[string]any{"name": l})
		}
		payload := map[string]any{
			"number":             iss.Number,
			"title":              iss.Title,
			"body":               iss.Body,
			"state":              iss.State,
			"author_association": iss.AuthorAssociation,
			"user":               map[string]any{"login": iss.Author},
			"labels":             labels,
			"created_at":         iss.CreatedAt,
			"updated_at":         iss.UpdatedAt,
		}
		if iss.ClosedAt != nil {
			payload["closed_at"] = iss.ClosedAt
		}
		st.issuesByNumber[iss.Number] = payload
		if isOpen(iss.State) {
			st.openIssuePages[1] = append(st.openIssuePages[1], payload)
		} else {
			st.closedIssuePages[1] = append(st.closedIssuePages[1], payload)
		}
	}

	for _, pr := range in.Snapshot.PullRequests {
		payload := map[string]any{
			"number":             pr.Number,
			"title":              pr.Title,
			"body":               pr.Body,
			"state":              pr.State,
			"author_association": pr.AuthorAssociation,
			"user":               map[string]any{"login": pr.Author},
			"head": map[string]any{
				"ref":  pr.HeadRef,
				"sha":  pr.HeadSHA,
				"repo": map[string]any{"full_name": pr.HeadRepoFullName},
			},
			"base": map[string]any{
				"ref":  pr.BaseRef,
				"repo": map[string]any{"full_name": pr.BaseRepoFullName},
			},
			"created_at": pr.CreatedAt,
		}
		if pr.Draft != nil {
			payload["draft"] = *pr.Draft
		}
		if pr.MergedAt != nil {
			payload["merged_at"] = pr.MergedAt
		}
		if pr.ClosedAt != nil {
			payload["closed_at"] = pr.ClosedAt
		}
		if isOpen(pr.State) {
			st.openPRPages[1] = append(st.openPRPages[1], payload)
		} else {
			st.closedPRPages[1] = append(st.closedPRPages[1], payload)
		}

		// Populate PR timeline connected events matching closing_refs.
		var timeline []map[string]any
		for _, ref := range pr.ClosingRefs {
			timeline = append(timeline, map[string]any{
				"event": "connected",
				"issue": map[string]any{
					"number":     ref.Issue,
					"repository": map[string]any{"full_name": ref.Repository},
				},
			})
		}
		st.issueTimelinePages[pr.Number] = map[int][]map[string]any{1: timeline}

		// Populate PR reviews.
		var reviews []map[string]any
		for _, rev := range pr.Reviews {
			rec := map[string]any{
				"id":                 rev.ID,
				"state":              rev.State,
				"commit_id":          rev.CommitID,
				"body":               rev.Body,
				"author_association": rev.AuthorAssociation,
				"user":               map[string]any{"login": rev.Author},
			}
			if rev.SubmittedAt != nil {
				rec["submitted_at"] = rev.SubmittedAt
			} else if !rev.CreatedAt.IsZero() {
				rec["submitted_at"] = rev.CreatedAt
			}
			reviews = append(reviews, rec)
		}
		st.prReviewPages[pr.Number] = map[int][]map[string]any{1: reviews}
	}
	return st
}

// runEscalationPaginationSuite exercises AC-3 pagination, completeness tracking,
// legacy missing-field handling, and live-vs-offline parity against a local
// httptest fake GitHub server.
func runEscalationPaginationSuite(t *testing.T) {
	t.Helper()

	t.Run("blocking_rejection_on_page_2", func(t *testing.T) {
		in, exp := loadEscalationGoldenPair(t, "incident")
		st := makeIncidentFakeGitHubState(in)

		// Move PR #1050's blocking review to page 2 behind an ordinary comment review on page 1.
		sha1050 := in.Snapshot.PullRequests[0].HeadSHA
		blockingReview := st.prReviewPages[1050][1][0]
		st.prReviewPages[1050] = map[int][]map[string]any{
			1: {
				{
					"id":                 6474359800,
					"state":              "COMMENTED",
					"commit_id":          sha1050,
					"body":               "Initial walkthrough note without verdict.",
					"author_association": "COLLABORATOR",
					"submitted_at":       "2026-12-23T06:20:00Z",
					"user":               map[string]any{"login": "factory-reviewer-codex"},
				},
			},
			2: {blockingReview},
		}

		srv := newFakeGitHubServer(t, st)
		client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
			ObservedAt:       in.Snapshot.ObservedAt,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot: %v", err)
		}
		if len(st.nonGETMethods) != 0 {
			t.Fatalf("expected strictly read-only GET requests, saw %v", st.nonGETMethods)
		}

		// Verify page 2 review was captured and completeness reports 2 pages.
		var pr1050 *PullRequest
		for i := range snap.PullRequests {
			if snap.PullRequests[i].Number == 1050 {
				pr1050 = &snap.PullRequests[i]
				break
			}
		}
		if pr1050 == nil || pr1050.Observation == nil || pr1050.Observation.Reviews == nil {
			t.Fatalf("expected PR #1050 with reviews completeness metadata, got %+v", pr1050)
		}
		if !collectionObservationComplete(pr1050.Observation.Reviews) || pr1050.Observation.Reviews.PageCount != 2 {
			t.Fatalf("expected complete 2-page review fetch, got %+v", pr1050.Observation.Reviews)
		}
		if len(pr1050.Reviews) != 2 || pr1050.Reviews[1].ID != 6474359845 {
			t.Fatalf("expected blocking review 6474359845 on page 2, got %+v", pr1050.Reviews)
		}

		report, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 := report.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusComplete || r1040.BounceCount == nil || *r1040.BounceCount != 1 {
			t.Fatalf("issue #1040 should capture page-2 blocking review completely: %+v", r1040)
		}
		if r1040.RoutingAction != EscalationActionCorrectiveRetry || r1040.Provenance == nil || !reflect.DeepEqual(r1040.Provenance.ReviewIDs, []int64{6474359845}) {
			t.Fatalf("unexpected issue #1040 routing/provenance: %+v", r1040)
		}
		if exp.Report.Issues[0].ActionKey != r1040.ActionKey {
			t.Fatalf("action_key mismatch: got %q want %q", r1040.ActionKey, exp.Report.Issues[0].ActionKey)
		}
	})

	t.Run("complete_empty_reviews_vs_failed_page_2", func(t *testing.T) {
		in, _ := loadEscalationGoldenPair(t, "incident")
		st := makeIncidentFakeGitHubState(in)

		// PR #1050 has a genuinely empty review list (complete -> bounce_count 0, await_review).
		st.prReviewPages[1050] = map[int][]map[string]any{1: {}}

		// PR #1051 has page 1 with rel="next" to page 2, which fails with HTTP 502.
		sha1051 := in.Snapshot.PullRequests[1].HeadSHA
		st.prReviewPages[1051] = map[int][]map[string]any{
			1: {
				{
					"id":                 6474409400,
					"state":              "COMMENTED",
					"commit_id":          sha1051,
					"body":               "Page 1 note",
					"author_association": "COLLABORATOR",
					"submitted_at":       "2026-12-23T06:25:00Z",
					"user":               map[string]any{"login": "factory-reviewer-claude"},
				},
			},
			2: {},
		}
		st.overrideHandler = func(w http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path == "/repos/"+st.repo+"/pulls/1051/reviews" && r.URL.Query().Get("page") == "2" {
				http.Error(w, "bad gateway", http.StatusBadGateway)
				return true
			}
			return false
		}

		srv := newFakeGitHubServer(t, st)
		client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
			ObservedAt:       in.Snapshot.ObservedAt,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot should return snapshot with explicit incompleteness on partial failure, got err: %v", err)
		}

		report, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}

		// Issue #1040 (PR #1050): genuinely empty reviews -> complete, bounce_count == 0, await_review.
		r1040 := report.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusComplete || r1040.BounceCount == nil || *r1040.BounceCount != 0 || r1040.RoutingAction != EscalationActionAwaitReview {
			t.Fatalf("genuinely empty review list must yield complete/0/await_review, got %+v", r1040)
		}

		// Issue #1041 (PR #1051): failed page 2 -> indeterminate, bounce_count == nil, hold_incomplete, exact source named.
		r1041 := report.Issues[1]
		if r1041.EvidenceStatus != EvidenceStatusIndeterminate || r1041.BounceCount != nil || r1041.RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("failed page 2 must yield indeterminate/null/hold_incomplete, got %+v", r1041)
		}
		if !slices.Contains(r1041.MissingEvidence, "pr#1051:reviews:page_2_fetch_failed") || !slices.Contains(r1041.MissingEvidence, "pr_reviews_incomplete") {
			t.Fatalf("expected missing source pr#1051:reviews:page_2_fetch_failed in %v", r1041.MissingEvidence)
		}
	})

	t.Run("page_cap_truncation_marks_indeterminate_with_missing_source", func(t *testing.T) {
		in, _ := loadEscalationGoldenPair(t, "incident")
		st := makeIncidentFakeGitHubState(in)

		// PR #1050 spans 2 review pages; enforce MaxReviewPages=1 to trigger truncation.
		sha1050 := in.Snapshot.PullRequests[0].HeadSHA
		blockingReview := st.prReviewPages[1050][1][0]
		st.prReviewPages[1050] = map[int][]map[string]any{
			1: {
				{
					"id":                 6474359801,
					"state":              "COMMENTED",
					"commit_id":          sha1050,
					"body":               "Page 1 only",
					"author_association": "COLLABORATOR",
					"submitted_at":       "2026-12-23T06:20:00Z",
					"user":               map[string]any{"login": "factory-reviewer-codex"},
				},
			},
			2: {blockingReview},
		}

		srv := newFakeGitHubServer(t, st)
		client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
			ObservedAt:       in.Snapshot.ObservedAt,
			MaxReviewPages:   1,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot: %v", err)
		}

		report, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}

		r1040 := report.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.BounceCount != nil || r1040.RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("review page cap truncation must mark issue #1040 indeterminate/null/hold_incomplete, got %+v", r1040)
		}
		if !slices.Contains(r1040.MissingEvidence, "pr#1050:reviews:page_cap_reached") || !slices.Contains(r1040.MissingEvidence, "pr_reviews_truncated") {
			t.Fatalf("expected pr#1050:reviews:page_cap_reached in %v", r1040.MissingEvidence)
		}

		// Unaffected PR #1051 (1 page <= cap 1) remains complete.
		r1041 := report.Issues[1]
		if r1041.EvidenceStatus != EvidenceStatusComplete || r1041.BounceCount == nil || *r1041.BounceCount != 1 {
			t.Fatalf("1-page PR #1051 within cap should stay complete, got %+v", r1041)
		}

		// Closed-PR page cap truncation marks closed_pull_requests incomplete across decisions.
		stClosed := makeIncidentFakeGitHubState(in)
		stClosed.closedPRPages[2] = []map[string]any{
			{
				"number":             1049,
				"title":              "Older closed PR on page 2",
				"body":               "Closes #1040",
				"state":              "closed",
				"draft":              false,
				"author_association": "COLLABORATOR",
				"user":               map[string]any{"login": "factory-bot"},
				"head": map[string]any{
					"ref":  "feat/issue-1040-old",
					"sha":  "9999999999999999999999999999999999999999",
					"repo": map[string]any{"full_name": in.Snapshot.Repository},
				},
				"base": map[string]any{
					"ref":  "main",
					"repo": map[string]any{"full_name": in.Snapshot.Repository},
				},
			},
		}
		srvClosed := newFakeGitHubServer(t, stClosed)
		clientClosed := &GitHubClient{BaseURL: srvClosed.URL, HTTPClient: srvClosed.Client()}
		snapClosedCap, err := clientClosed.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
			ObservedAt:       in.Snapshot.ObservedAt,
			MaxClosedPRPages: 1,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot(closed cap): %v", err)
		}
		repClosedCap, err := EvaluateEscalationEvidence(snapClosedCap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence(closed cap): %v", err)
		}
		for _, row := range repClosedCap.Issues {
			if row.EvidenceStatus != EvidenceStatusIndeterminate || row.BounceCount != nil || row.RoutingAction != EscalationActionHoldIncomplete {
				t.Fatalf("closed-PR truncation must mark issue #%d indeterminate, got %+v", row.Issue, row)
			}
			if !slices.Contains(row.MissingEvidence, "closed_pull_requests:page_cap_reached") {
				t.Fatalf("expected closed_pull_requests:page_cap_reached in %v", row.MissingEvidence)
			}
		}
	})

	t.Run("legacy_snapshot_missing_review_id_or_draft_is_indeterminate", func(t *testing.T) {
		in, _ := loadEscalationGoldenPair(t, "incident")
		st := makeIncidentFakeGitHubState(in)

		// PR #1050 omits draft flag (legacy/partial response); PR #1051 review has missing upstream ID (0).
		delete(st.openPRPages[1][0], "draft")
		st.prReviewPages[1051][1][0]["id"] = 0

		srv := newFakeGitHubServer(t, st)
		client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
			ObservedAt:       in.Snapshot.ObservedAt,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot: %v", err)
		}

		// Collector MUST NOT fabricate draft=false or synthesize positive review IDs.
		for _, pr := range snap.PullRequests {
			if pr.Number == 1050 && pr.Draft != nil {
				t.Fatalf("expected PR #1050 draft to stay nil when omitted upstream, got %v", *pr.Draft)
			}
			if pr.Number == 1051 && (len(pr.Reviews) != 1 || pr.Reviews[0].ID != 0) {
				t.Fatalf("expected PR #1051 missing review ID to remain 0 (never synthesized), got %+v", pr.Reviews)
			}
		}

		report, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}

		r1040 := report.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.BounceCount != nil || r1040.RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("missing draft flag must yield indeterminate/null/hold_incomplete: %+v", r1040)
		}
		if !slices.Contains(r1040.MissingEvidence, "pr_draft_status_unknown") {
			t.Fatalf("expected pr_draft_status_unknown in %v", r1040.MissingEvidence)
		}

		r1041 := report.Issues[1]
		if r1041.EvidenceStatus != EvidenceStatusIndeterminate || r1041.BounceCount != nil || r1041.RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("missing review ID must yield indeterminate/null/hold_incomplete: %+v", r1041)
		}
		if !slices.Contains(r1041.MissingEvidence, "review_id_missing") {
			t.Fatalf("expected review_id_missing in %v", r1041.MissingEvidence)
		}

		// Abbreviated review commit_id must never be padded/substituted from pr.HeadSHA.
		stShort := makeIncidentFakeGitHubState(in)
		stShort.prReviewPages[1050][1][0]["commit_id"] = "c963907"
		srvShort := newFakeGitHubServer(t, stShort)
		clientShort := &GitHubClient{BaseURL: srvShort.URL, HTTPClient: srvShort.Client()}
		snapShort, err := clientShort.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
			ObservedAt:       in.Snapshot.ObservedAt,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot(short commit): %v", err)
		}
		repShort, err := EvaluateEscalationEvidence(snapShort, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence(short commit): %v", err)
		}
		if repShort.Issues[0].EvidenceStatus != EvidenceStatusIndeterminate || !slices.Contains(repShort.Issues[0].MissingEvidence, "review_commit_sha_invalid") {
			t.Fatalf("abbreviated review commit_id must yield review_commit_sha_invalid, got %+v", repShort.Issues[0])
		}
	})

	t.Run("live_fake_github_matches_offline_fixture_identically", func(t *testing.T) {
		in, exp := loadEscalationGoldenPair(t, "incident")
		st := makeIncidentFakeGitHubState(in)
		srv := newFakeGitHubServer(t, st)

		client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		liveSnap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:        in.TargetIssues,
			ControllerExport:    in.Snapshot.ControllerExport,
			ObservedAt:          in.Snapshot.ObservedAt,
			IncludeClosedIssues: true,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot: %v", err)
		}
		if len(st.nonGETMethods) != 0 {
			t.Fatalf("expected strictly read-only GET requests, saw %v", st.nonGETMethods)
		}

		offlineComp, offlineReport, err := CompareLegacyVsCanonicalAttribution(in.Snapshot, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("offline CompareLegacyVsCanonicalAttribution: %v", err)
		}
		liveComp, liveReport, err := CompareLegacyVsCanonicalAttribution(liveSnap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("live CompareLegacyVsCanonicalAttribution: %v", err)
		}

		// Live fake-GitHub report and attribution comparison MUST be byte-equivalent to offline fixture and golden expected output.
		assertJSONSemanticEqual(t, "live_vs_offline_report", liveReport, offlineReport)
		assertJSONSemanticEqual(t, "live_vs_expected_report", liveReport, exp.Report)
		assertJSONSemanticEqual(t, "live_vs_offline_comparison", liveComp, offlineComp)

		liveBytes, err := json.Marshal(liveReport)
		if err != nil {
			t.Fatalf("marshal liveReport: %v", err)
		}
		offlineBytes, err := json.Marshal(offlineReport)
		if err != nil {
			t.Fatalf("marshal offlineReport: %v", err)
		}
		if string(liveBytes) != string(offlineBytes) {
			t.Fatalf("live and offline JSON reports are not byte-identical:\nLIVE:    %s\nOFFLINE: %s", string(liveBytes), string(offlineBytes))
		}

		// Also verify closed sibling #1042 and numeric prefix #104 match offline identically.
		offlineExtraComp, offlineExtraReport, err := CompareLegacyVsCanonicalAttribution(in.Snapshot, *in.Policy, []int{104, 1042})
		if err != nil {
			t.Fatalf("offline extra: %v", err)
		}
		liveExtraComp, liveExtraReport, err := CompareLegacyVsCanonicalAttribution(liveSnap, *in.Policy, []int{104, 1042})
		if err != nil {
			t.Fatalf("live extra: %v", err)
		}
		assertJSONSemanticEqual(t, "live_vs_offline_extra_report", liveExtraReport, offlineExtraReport)
		assertJSONSemanticEqual(t, "live_vs_offline_extra_comparison", liveExtraComp, offlineExtraComp)
	})
}

func TestFetchEscalationSnapshotCrossOriginInvalidLinksAndRedirects(t *testing.T) {
	in, _ := loadEscalationGoldenPair(t, "incident")

	t.Run("cross_origin_next_link_never_followed", func(t *testing.T) {
		evilHits := 0
		evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			evilHits++
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`[]`))
		}))
		defer evilSrv.Close()

		st := makeIncidentFakeGitHubState(in)
		st.overrideHandler = func(w http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path == "/repos/"+st.repo+"/pulls/1050/reviews" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/%s/pulls/1050/reviews?page=2>; rel="next"`, evilSrv.URL, st.repo))
				_ = json.NewEncoder(w).Encode(st.prReviewPages[1050][1])
				return true
			}
			return false
		}

		srv := newFakeGitHubServer(t, st)
		client := &GitHubClient{BaseURL: srv.URL, Token: "test-token-must-not-leak", HTTPClient: srv.Client()}
		snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot: %v", err)
		}
		if evilHits != 0 {
			t.Fatalf("cross-origin next Link must NEVER be requested, got %d hits", evilHits)
		}

		rep, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		r1040 := rep.Issues[0]
		if r1040.EvidenceStatus != EvidenceStatusIndeterminate || r1040.RoutingAction != EscalationActionHoldIncomplete {
			t.Fatalf("cross-origin next Link must mark issue #1040 indeterminate, got %+v", r1040)
		}
		if !slices.Contains(r1040.MissingEvidence, "pr#1050:reviews:cross_origin_next_link") {
			t.Fatalf("expected pr#1050:reviews:cross_origin_next_link in %v", r1040.MissingEvidence)
		}
	})

	t.Run("malformed_next_link_and_pagination_cycle", func(t *testing.T) {
		st := makeIncidentFakeGitHubState(in)
		st.overrideHandler = func(w http.ResponseWriter, r *http.Request, serverURL string) bool {
			if r.URL.Path == "/repos/"+st.repo+"/pulls/1050/reviews" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Link", `<> ; rel="next"`)
				_, _ = w.Write([]byte(`[]`))
				return true
			}
			if r.URL.Path == "/repos/"+st.repo+"/pulls/1051/reviews" {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("Link", fmt.Sprintf(`<%s%s?%s>; rel="next"`, serverURL, r.URL.Path, r.URL.RawQuery))
				_, _ = w.Write([]byte(`[]`))
				return true
			}
			return false
		}
		srv := newFakeGitHubServer(t, st)
		client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
		snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot: %v", err)
		}
		rep, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		if !slices.Contains(rep.Issues[0].MissingEvidence, "pr#1050:reviews:invalid_next_link") {
			t.Fatalf("expected invalid_next_link for #1040, got %v", rep.Issues[0].MissingEvidence)
		}
		if !slices.Contains(rep.Issues[1].MissingEvidence, "pr#1051:reviews:pagination_cycle") {
			t.Fatalf("expected pagination_cycle for #1041, got %v", rep.Issues[1].MissingEvidence)
		}
	})

	t.Run("cross_origin_redirect_blocked", func(t *testing.T) {
		evilHits := 0
		evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			evilHits++
			_, _ = w.Write([]byte(`[]`))
		}))
		defer evilSrv.Close()

		st := makeIncidentFakeGitHubState(in)
		st.overrideHandler = func(w http.ResponseWriter, r *http.Request, _ string) bool {
			if r.URL.Path == "/repos/"+st.repo+"/pulls/1050/reviews" {
				http.Redirect(w, r, evilSrv.URL+"/steal", http.StatusFound)
				return true
			}
			return false
		}
		srv := newFakeGitHubServer(t, st)
		client := &GitHubClient{BaseURL: srv.URL, Token: "test-token-must-not-leak", HTTPClient: srv.Client()}
		snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
			TargetIssues:     in.TargetIssues,
			ControllerExport: in.Snapshot.ControllerExport,
		})
		if err != nil {
			t.Fatalf("FetchEscalationSnapshot: %v", err)
		}
		if evilHits != 0 {
			t.Fatalf("cross-origin redirect must be blocked, got %d hits", evilHits)
		}
		rep, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
		if err != nil {
			t.Fatalf("EvaluateEscalationEvidence: %v", err)
		}
		if rep.Issues[0].EvidenceStatus != EvidenceStatusIndeterminate || !slices.Contains(rep.Issues[0].MissingEvidence, "pr#1050:reviews:page_1_fetch_failed") {
			t.Fatalf("expected blocked redirect to mark #1040 indeterminate, got %+v", rep.Issues[0])
		}
	})
}

func TestFetchEscalationSnapshotChecksTimelineCommentsAndClosedPRs(t *testing.T) {
	repo := "synthetic/planfi-cli"
	sha := "1111111111111111111111111111111111111111"
	t0 := time.Date(2026, 12, 23, 9, 0, 0, 0, time.UTC)

	st := &fakeGitHubState{
		repo: repo,
		openIssuePages: map[int][]map[string]any{
			1: {
				{
					"number":             701,
					"title":              "Open issue on page 1",
					"state":              "open",
					"author_association": "OWNER",
					"user":               map[string]any{"login": "maintainer"},
					"labels":             []map[string]any{{"name": "stage:review"}},
				},
			},
			2: {
				{
					"number":             702,
					"title":              "Open issue on page 2",
					"state":              "open",
					"author_association": "OWNER",
					"user":               map[string]any{"login": "maintainer"},
					"labels":             []map[string]any{{"name": "stage:ready"}},
				},
			},
		},
		closedIssuePages: map[int][]map[string]any{},
		issuesByNumber:   map[int]map[string]any{},
		openPRPages: map[int][]map[string]any{
			1: {
				{
					"number":             801,
					"title":              "PR on page 1",
					"body":               "Sidebar linked PR without body keyword.",
					"state":              "open",
					"draft":              false,
					"author_association": "COLLABORATOR",
					"user":               map[string]any{"login": "factory-bot"},
					"head":               map[string]any{"ref": "feat/custom-branch", "sha": sha, "repo": map[string]any{"full_name": repo}},
					"base":               map[string]any{"ref": "main", "repo": map[string]any{"full_name": repo}},
					"created_at":         t0,
				},
			},
		},
		closedPRPages: map[int][]map[string]any{
			1: {
				{
					"number":             799,
					"title":              "Superseded closed PR on page 1",
					"body":               "Closes #701",
					"state":              "closed",
					"draft":              false,
					"author_association": "COLLABORATOR",
					"user":               map[string]any{"login": "factory-bot"},
					"head":               map[string]any{"ref": "feat/issue-701-old", "sha": "2222222222222222222222222222222222222222", "repo": map[string]any{"full_name": repo}},
					"base":               map[string]any{"ref": "main", "repo": map[string]any{"full_name": repo}},
				},
			},
			2: {
				{
					"number":             798,
					"title":              "Earlier closed PR on page 2",
					"body":               "No keyword, linked via issue #701 timeline",
					"state":              "closed",
					"draft":              false,
					"author_association": "COLLABORATOR",
					"user":               map[string]any{"login": "factory-bot"},
					"head":               map[string]any{"ref": "feat/alt", "sha": "3333333333333333333333333333333333333333", "repo": map[string]any{"full_name": repo}},
					"base":               map[string]any{"ref": "main", "repo": map[string]any{"full_name": repo}},
				},
			},
		},
		issueCommentPages: map[int]map[int][]map[string]any{
			701: {
				1: {{"id": 5001, "body": "Comment page 1", "author_association": "OWNER", "user": map[string]any{"login": "maintainer"}, "created_at": t0}},
				2: {{"id": 5002, "body": "/resume issue=701 pr=801 epoch=0 head=" + sha, "author_association": "OWNER", "user": map[string]any{"login": "maintainer"}, "created_at": t0.Add(time.Minute)}},
			},
		},
		issueTimelinePages: map[int]map[int][]map[string]any{
			701: {
				1: {
					{"id": 6001, "event": "labeled", "label": map[string]any{"name": "needs-human"}, "actor": map[string]any{"login": "factory-bot"}, "actor_association": "COLLABORATOR", "created_at": t0},
				},
				2: {
					{"id": 6002, "event": "unlabeled", "label": map[string]any{"name": "needs-human"}, "actor": map[string]any{"login": "maintainer"}, "actor_association": "OWNER", "created_at": t0.Add(2 * time.Minute)},
					{
						"id":    6003,
						"event": "cross-referenced",
						"source": map[string]any{
							"type": "issue",
							"issue": map[string]any{
								"number":       798,
								"pull_request": map[string]any{"url": "https://api.github.com/repos/" + repo + "/pulls/798"},
								"repository":   map[string]any{"full_name": repo},
							},
						},
					},
				},
			},
			// PR #801 linked to issue #701 on timeline page 2 (and #702 was connected then disconnected).
			801: {
				1: {
					{"event": "connected", "issue": map[string]any{"number": 702, "repository": map[string]any{"full_name": repo}}},
				},
				2: {
					{"event": "disconnected", "issue": map[string]any{"number": 702, "repository": map[string]any{"full_name": repo}}},
					{"event": "connected", "issue": map[string]any{"number": 701, "repository": map[string]any{"full_name": repo}}},
				},
			},
			799: {1: {}},
			798: {1: {{"event": "connected", "issue": map[string]any{"number": 701, "repository": map[string]any{"full_name": repo}}}}},
		},
		prReviewPages: map[int]map[int][]map[string]any{
			801: {1: {}},
			799: {1: {}},
			798: {1: {}},
		},
		checkRunPages: map[string]map[int]map[string]any{
			sha: {
				1: {
					"total_count": 2,
					"check_runs": []map[string]any{
						{
							"id":          4001,
							"name":        "go-test",
							"status":      "completed",
							"conclusion":  "failure",
							"head_sha":    sha,
							"details_url": "https://github.com/" + repo + "/actions/runs/900101/job/4001",
							"output":      map[string]any{"title": "FAIL internal/factorycontrol"},
						},
					},
				},
				2: {
					"total_count": 2,
					"check_runs": []map[string]any{
						{
							"id":          4002,
							"name":        "go-vet",
							"status":      "completed",
							"conclusion":  "success",
							"head_sha":    sha,
							"details_url": "https://github.com/" + repo + "/actions/runs/900101/job/4002",
						},
					},
				},
			},
		},
		workflowRunPages: map[string]map[int]map[string]any{
			sha: {
				1: {
					"total_count": 2,
					"workflow_runs": []map[string]any{
						{
							"id":          900101,
							"run_attempt": 2,
							"name":        "Contributor checks",
							"head_sha":    sha,
							"status":      "completed",
							"conclusion":  "failure",
							"updated_at":  t0,
						},
					},
				},
				2: {
					"total_count": 2,
					"workflow_runs": []map[string]any{
						{
							"id":          900102,
							"run_attempt": 1,
							"name":        "Conformance",
							"head_sha":    sha,
							"status":      "completed",
							"conclusion":  "success",
							"updated_at":  t0,
						},
					},
				},
			},
		},
	}

	srv := newFakeGitHubServer(t, st)
	client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}
	snap, err := client.FetchEscalationSnapshot(context.Background(), repo, EscalationSnapshotOptions{
		ObservedAt: &t0,
		ControllerExport: &ControllerObservationExport{
			Schema:                 ControllerObservationExportSchemaV1,
			Repository:             repo,
			Complete:               boolPtr(true),
			ReceiptHistoryComplete: boolPtr(true),
			TimelineComplete:       boolPtr(true),
		},
	})
	if err != nil {
		t.Fatalf("FetchEscalationSnapshot: %v", err)
	}
	if len(st.nonGETMethods) != 0 {
		t.Fatalf("expected strictly GET requests, got %v", st.nonGETMethods)
	}

	// Verify 2-page issues, 2-page comments, 2-page issue timeline.
	if len(snap.Issues) != 2 || snap.ObservationCompleteness.Issues.PageCount != 2 {
		t.Fatalf("expected 2 issues across 2 pages, got len=%d comp=%+v", len(snap.Issues), snap.ObservationCompleteness.Issues)
	}
	iss701 := snap.Issues[0]
	if len(iss701.Comments) != 2 || iss701.Comments[1].ID != 5002 || iss701.Observation.Comments.PageCount != 2 {
		t.Fatalf("expected 2 paginated comments on #701, got %+v obs=%+v", iss701.Comments, iss701.Observation)
	}
	if len(iss701.Events) != 3 || iss701.Events[1].Event != "unlabeled" || iss701.Events[1].Actor != "maintainer" || iss701.Events[1].ActorAssociation != "OWNER" {
		t.Fatalf("expected 3 paginated timeline events with actor metadata on #701, got %+v", iss701.Events)
	}

	// Verify closed PRs across 2 pages (798 and 799) + open PR 801.
	if snap.ObservationCompleteness.ClosedPullRequests.PageCount != 2 || !collectionObservationComplete(snap.ObservationCompleteness.ClosedPullRequests) {
		t.Fatalf("expected complete 2-page closed PR collection, got %+v", snap.ObservationCompleteness.ClosedPullRequests)
	}
	prByNum := map[int]PullRequest{}
	for _, pr := range snap.PullRequests {
		prByNum[pr.Number] = pr
	}

	// PR #801 closing refs should contain ONLY #701 (connected on page 2; #702 disconnected on page 2).
	pr801 := prByNum[801]
	wantRefs := []ClosingIssueRef{{Repository: repo, Issue: 701}}
	if !reflect.DeepEqual(pr801.ClosingRefs, wantRefs) {
		t.Fatalf("PR #801 closing_refs = %+v, want %+v", pr801.ClosingRefs, wantRefs)
	}

	// PR #801 check runs should include both paginated check runs enriched with workflow_run_id=900101 & run_attempt=2,
	// plus standalone workflow run 900102 attempt 1 from workflow_runs page 2.
	if !collectionObservationComplete(pr801.Observation.CheckRuns) || len(pr801.CheckRuns) != 3 {
		t.Fatalf("expected 3 complete check/workflow runs on PR #801, got len=%d obs=%+v checks=%+v", len(pr801.CheckRuns), pr801.Observation.CheckRuns, pr801.CheckRuns)
	}
	if pr801.CheckRuns[0].WorkflowRunID != 900101 || pr801.CheckRuns[0].RunAttempt != 2 || pr801.CheckRuns[1].WorkflowRunID != 900101 || pr801.CheckRuns[1].RunAttempt != 2 {
		t.Fatalf("expected check runs enriched with workflow_run_id=900101 run_attempt=2, got %+v", pr801.CheckRuns[:2])
	}
	if pr801.CheckRuns[2].WorkflowRunID != 900102 || pr801.CheckRuns[2].RunAttempt != 1 {
		t.Fatalf("expected standalone workflow run 900102 attempt 1, got %+v", pr801.CheckRuns[2])
	}

	// Timeline-discovered closed PR #798 was hydrated with its closing ref to #701.
	pr798 := prByNum[798]
	if !reflect.DeepEqual(pr798.ClosingRefs, wantRefs) {
		t.Fatalf("timeline-linked closed PR #798 should be hydrated with closing_refs=%+v, got %+v", wantRefs, pr798.ClosingRefs)
	}

	// Evaluator attributes PR #801 cleanly to #701 (and #798, #799 as superseded history) and leaves #702 unlinked.
	rep, err := EvaluateEscalationEvidence(snap, DefaultEscalationPolicy(), []int{701, 702})
	if err != nil {
		t.Fatalf("EvaluateEscalationEvidence: %v", err)
	}
	if rep.Issues[0].EvidenceStatus != EvidenceStatusComplete || rep.Issues[0].ActivePR == nil || *rep.Issues[0].ActivePR != 801 || !reflect.DeepEqual(rep.Issues[0].SupersededPRs, []int{798, 799}) {
		t.Fatalf("unexpected issue #701 evaluation: %+v", rep.Issues[0])
	}
	if rep.Issues[1].EvidenceStatus != EvidenceStatusComplete || rep.Issues[1].ActivePR != nil || rep.Issues[1].BounceCount == nil || *rep.Issues[1].BounceCount != 0 {
		t.Fatalf("disconnected issue #702 should have no active PR and 0 bounces: %+v", rep.Issues[1])
	}
}

func TestFetchEscalationSnapshotSubFetchFailuresNeverSwallowed(t *testing.T) {
	in, _ := loadEscalationGoldenPair(t, "incident")

	cases := []struct {
		name            string
		setupFault      func(st *fakeGitHubState)
		wantMissingCode string
		checkIssueIndex int
	}{
		{
			name: "check_runs_http_500",
			setupFault: func(st *fakeGitHubState) {
				sha1050 := in.Snapshot.PullRequests[0].HeadSHA
				st.overrideHandler = func(w http.ResponseWriter, r *http.Request, _ string) bool {
					if r.URL.Path == "/repos/"+st.repo+"/commits/"+sha1050+"/check-runs" {
						http.Error(w, "upstream failure", http.StatusInternalServerError)
						return true
					}
					return false
				}
			},
			wantMissingCode: "pr#1050:check_runs:page_1_fetch_failed",
			checkIssueIndex: 0,
		},
		{
			name: "workflow_runs_http_503",
			setupFault: func(st *fakeGitHubState) {
				sha1050 := in.Snapshot.PullRequests[0].HeadSHA
				st.overrideHandler = func(w http.ResponseWriter, r *http.Request, _ string) bool {
					if r.URL.Path == "/repos/"+st.repo+"/actions/runs" && r.URL.Query().Get("head_sha") == sha1050 {
						http.Error(w, "service unavailable", http.StatusServiceUnavailable)
						return true
					}
					return false
				}
			},
			wantMissingCode: "pr#1050:workflow_runs:page_1_fetch_failed",
			checkIssueIndex: 0,
		},
		{
			name: "check_runs_missing_next_page_total_count_mismatch",
			setupFault: func(st *fakeGitHubState) {
				sha1050 := in.Snapshot.PullRequests[0].HeadSHA
				st.checkRunPages[sha1050] = map[int]map[string]any{
					1: {
						"total_count": 3,
						"check_runs": []map[string]any{
							{"id": 1, "name": "ci", "status": "completed", "conclusion": "success", "head_sha": sha1050},
						},
					},
				}
			},
			wantMissingCode: "pr#1050:check_runs:missing_next_page",
			checkIssueIndex: 0,
		},
		{
			name: "issue_timeline_http_500",
			setupFault: func(st *fakeGitHubState) {
				st.overrideHandler = func(w http.ResponseWriter, r *http.Request, _ string) bool {
					if r.URL.Path == "/repos/"+st.repo+"/issues/1040/timeline" {
						http.Error(w, "timeline error", http.StatusInternalServerError)
						return true
					}
					return false
				}
			},
			wantMissingCode: "issue#1040:timeline:page_1_fetch_failed",
			checkIssueIndex: 0,
		},
		{
			name: "pr_closing_refs_timeline_http_502",
			setupFault: func(st *fakeGitHubState) {
				st.overrideHandler = func(w http.ResponseWriter, r *http.Request, _ string) bool {
					if r.URL.Path == "/repos/"+st.repo+"/issues/1050/timeline" {
						http.Error(w, "timeline error", http.StatusBadGateway)
						return true
					}
					return false
				}
			},
			wantMissingCode: "pr#1050:closing_refs:page_1_fetch_failed",
			checkIssueIndex: 0,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			st := makeIncidentFakeGitHubState(in)
			tc.setupFault(st)
			srv := newFakeGitHubServer(t, st)
			client := &GitHubClient{BaseURL: srv.URL, HTTPClient: srv.Client()}

			snap, err := client.FetchEscalationSnapshot(context.Background(), in.Snapshot.Repository, EscalationSnapshotOptions{
				TargetIssues:     in.TargetIssues,
				ControllerExport: in.Snapshot.ControllerExport,
				ObservedAt:       in.Snapshot.ObservedAt,
			})
			if err != nil {
				t.Fatalf("FetchEscalationSnapshot failed unexpectedly: %v", err)
			}
			rep, err := EvaluateEscalationEvidence(snap, *in.Policy, in.TargetIssues)
			if err != nil {
				t.Fatalf("EvaluateEscalationEvidence: %v", err)
			}
			row := rep.Issues[tc.checkIssueIndex]
			if row.EvidenceStatus != EvidenceStatusIndeterminate || row.BounceCount != nil || row.RoutingAction != EscalationActionHoldIncomplete {
				t.Fatalf("expected indeterminate/null/hold_incomplete on %s, got %+v", tc.name, row)
			}
			if !slices.Contains(row.MissingEvidence, tc.wantMissingCode) {
				t.Fatalf("expected missing source %q in %v", tc.wantMissingCode, row.MissingEvidence)
			}
			// Unrelated sibling #1041 must stay complete.
			if rep.Issues[1].EvidenceStatus != EvidenceStatusComplete {
				t.Fatalf("unrelated sibling #1041 should stay complete, got %+v", rep.Issues[1])
			}
		})
	}
}

func TestFetchEscalationSnapshotTotalFailureAndValidation(t *testing.T) {
	client := &GitHubClient{BaseURL: "https://api.github.com"}
	if _, err := client.FetchEscalationSnapshot(context.Background(), "bad-repo", EscalationSnapshotOptions{}); err == nil {
		t.Fatal("expected error for invalid repo format")
	}

	// Total fetch failure returns error without leaking token.
	const secretToken = "synthetic-bearer-token-99999"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	}))
	defer srv.Close()

	failClient := &GitHubClient{BaseURL: srv.URL, Token: secretToken, HTTPClient: srv.Client()}
	_, err := failClient.FetchEscalationSnapshot(context.Background(), "owner/repo", EscalationSnapshotOptions{})
	if err == nil {
		t.Fatal("expected error when all top-level GitHub requests fail")
	}
	if strings.Contains(err.Error(), secretToken) {
		t.Fatalf("error leaked auth token: %v", err)
	}
}
