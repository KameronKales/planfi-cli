package factorycontrol

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"
)

type fakeRefreshClock struct {
	now time.Time
}

func (c *fakeRefreshClock) Now() time.Time {
	return c.now.UTC()
}

func (c *fakeRefreshClock) Advance(d time.Duration) time.Time {
	c.now = c.now.Add(d).UTC()
	return c.now
}

func mustJSONRestartRefreshState(t *testing.T, state CapabilityGraphRefreshState) CapabilityGraphRefreshState {
	t.Helper()
	raw, err := json.Marshal(state)
	if err != nil {
		t.Fatalf("marshal refresh state for restart simulation: %v", err)
	}
	var restored CapabilityGraphRefreshState
	if err := json.Unmarshal(raw, &restored); err != nil {
		t.Fatalf("unmarshal refresh state after restart simulation: %v", err)
	}
	return restored
}

func TestCapabilityGraphV1RefreshBoundsAndLiveness(t *testing.T) {
	const (
		project = "planfi"
		repo    = "kameronkales/planfi-cli"
	)

	t.Run("TwoRequestBudgetFairContinuationsAndRestart", func(t *testing.T) {
		clk := &fakeRefreshClock{now: time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)}
		policy := DefaultCapabilityGraphPolicy(repo)
		policy.MaxRequestsPerPass = 2

		state, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}

		// Verify ApplyCapabilityGraphPass rejects > MaxRequestsPerPass responses.
		_, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now: clk.Now(),
			Responses: []CapabilityGraphSourceResponse{
				{Request: CapabilityGraphSourceRequest{Kind: CapabilityGraphRequestRootPage, Repository: repo, Page: 1}},
				{Request: CapabilityGraphSourceRequest{Kind: CapabilityGraphRequestRootPage, Repository: repo, Page: 2}},
				{Request: CapabilityGraphSourceRequest{Kind: CapabilityGraphRequestRootPage, Repository: repo, Page: 3}},
			},
		})
		if !errors.Is(err, ErrCapabilityGraphBudgetExceeded) {
			t.Fatalf("expected ErrCapabilityGraphBudgetExceeded for 3 responses under MaxRequestsPerPass=2, got %v", err)
		}

		p779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 779}
		p800 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 800}
		p810 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 810}
		c779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 1019}
		pr779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 1020}

		// Synthetic multi-page source backing our fake executor.
		execRequest := func(req CapabilityGraphSourceRequest, now time.Time) CapabilityGraphSourceResponse {
			ts := now
			switch req.Kind {
			case CapabilityGraphRequestRootPage:
				switch req.Page {
				case 1:
					return CapabilityGraphSourceResponse{
						Request:     req,
						StatusCode:  200,
						ETag:        `"root-p1"`,
						ObservedAt:  &ts,
						HasNextPage: true,
						NextPage:    2,
						RootIssues:  []CapabilityGraphRepoIssueRef{p779, p800},
					}
				case 2:
					return CapabilityGraphSourceResponse{
						Request:     req,
						StatusCode:  200,
						ETag:        `"root-p2"`,
						ObservedAt:  &ts,
						HasNextPage: false,
						RootIssues:  []CapabilityGraphRepoIssueRef{p810},
					}
				}
			case CapabilityGraphRequestIssue:
				switch req.Issue {
				case 779:
					return CapabilityGraphSourceResponse{
						Request:               req,
						StatusCode:            200,
						ETag:                  `"iss-779"`,
						ObservedAt:            &ts,
						NeedsCommentPages:     true,
						NeedsAssociationPages: true,
						DeclaredChildren:      []CapabilityGraphChildTarget{{Ref: c779, SliceKey: "cap-779:s1"}},
						Issue:                 &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 779, State: "open"}},
					}
				case 800:
					return CapabilityGraphSourceResponse{
						Request:           req,
						StatusCode:        200,
						ETag:              `"iss-800"`,
						ObservedAt:        &ts,
						NeedsCommentPages: true,
						Issue:             &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 800, State: "open"}},
					}
				case 810:
					return CapabilityGraphSourceResponse{
						Request:    req,
						StatusCode: 200,
						ETag:       `"iss-810"`,
						ObservedAt: &ts,
						Issue:      &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 810, State: "open"}},
					}
				case 1019:
					return CapabilityGraphSourceResponse{
						Request:               req,
						StatusCode:            200,
						ETag:                  `"iss-1019"`,
						ObservedAt:            &ts,
						NeedsAssociationPages: true,
						Issue:                 &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 1019, State: "closed"}},
					}
				}
			case CapabilityGraphRequestCommentPage:
				if req.Issue == 779 && req.Page == 1 {
					return CapabilityGraphSourceResponse{
						Request:     req,
						StatusCode:  200,
						ETag:        `"c-779-p1"`,
						ObservedAt:  &ts,
						HasNextPage: true,
						NextPage:    2,
						Comments:    []Comment{{ID: 1, Author: "KameronKales", AuthorAssociation: "OWNER", Body: "page1"}},
					}
				}
				return CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ETag:        `"c-last"`,
					ObservedAt:  &ts,
					HasNextPage: false,
					Comments:    []Comment{{ID: int64(req.Issue*10 + req.Page), Author: "KameronKales", AuthorAssociation: "OWNER", Body: "last"}},
				}
			case CapabilityGraphRequestAssociationPage:
				if req.Issue == 1019 && req.Page == 1 {
					return CapabilityGraphSourceResponse{
						Request:      req,
						StatusCode:   200,
						ETag:         `"a-1019-p1"`,
						ObservedAt:   &ts,
						HasNextPage:  false,
						CandidatePRs: []CapabilityGraphRepoIssueRef{pr779},
						Edges: []CapabilityGraphEdge{{
							Source:       CapabilityGraphEdgeSourceClosingIssueRelation,
							Issue:        c779,
							PRRepository: repo,
							PRNumber:     1020,
						}},
					}
				}
				return CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ETag:        `"a-empty"`,
					ObservedAt:  &ts,
					HasNextPage: false,
				}
			case CapabilityGraphRequestPullRequest:
				return CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ETag:        `"pr-1020"`,
					ObservedAt:  &ts,
					PullRequest: &CapabilityGraphPRObservation{PullRequest: PullRequest{Repository: repo, Number: 1020, Merged: true}},
				}
			}
			t.Fatalf("unexpected request: %+v", req)
			return CapabilityGraphSourceResponse{}
		}

		// Drive multi-pass refresh with simulated JSON restart after EVERY pass,
		// verifying strict 2-request budget and fair progress across buckets.
		var sawParent800BeforeAll779Finished bool
		var passCount int
		for passCount = 1; passCount <= 20; passCount++ {
			plan, err := PlanCapabilityGraphRefresh(state, clk.Now())
			if err != nil {
				t.Fatalf("pass %d PlanCapabilityGraphRefresh: %v", passCount, err)
			}
			if len(plan.Requests) > 2 {
				t.Fatalf("pass %d planned %d requests, exceeding MaxRequestsPerPass=2", passCount, len(plan.Requests))
			}
			if plan.Coalesced {
				break
			}
			resps := make([]CapabilityGraphSourceResponse, 0, len(plan.Requests))
			for _, req := range plan.Requests {
				if req.ParentRef != nil && req.ParentRef.Number == 800 {
					// Check if #779 still has pending work in this plan -> fairness proved!
					for _, c := range plan.PlannedContinuations {
						if c.ParentRef != nil && c.ParentRef.Number == 779 {
							sawParent800BeforeAll779Finished = true
						}
					}
				}
				resps = append(resps, execRequest(req, clk.Now()))
			}
			var res CapabilityGraphPassResult
			state, res, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
				Now:       clk.Now(),
				Plan:      &plan,
				Responses: resps,
			})
			if err != nil {
				t.Fatalf("pass %d ApplyCapabilityGraphPass: %v", passCount, err)
			}
			if res.RequestsExecuted > 2 {
				t.Fatalf("pass %d executed %d requests, exceeding MaxRequestsPerPass=2", passCount, res.RequestsExecuted)
			}
			holds := append(slices.Clone(res.Published.ParentHoldLiveness), res.Published.HoldLiveness)
			for _, hold := range holds {
				if hold.ConsecutiveExemptHolds != 0 || hold.TotalExemptHoldsInEpoch != 0 || hold.ExemptCapReached {
					t.Fatalf("pass %d charged successful pagination to exempt attempts: %+v", passCount, hold)
				}
			}
			// Simulate controller crash + restart mid-pagination via JSON round-trip.
			state = mustJSONRestartRefreshState(t, state)
			if res.Published.Generation.Completeness.Status == CapabilityGraphCompletenessComplete {
				break
			}
			clk.Advance(time.Second)
		}

		if state.PublishedGeneration == nil {
			t.Fatalf("expected published generation after multi-pass refresh")
		}
		pub := state.PublishedGeneration
		if pub.Generation.Completeness.Status != CapabilityGraphCompletenessComplete {
			t.Fatalf("expected completeness=complete after %d passes, got %q (gaps=%+v, pending=%d)",
				passCount, pub.Generation.Completeness.Status, pub.Generation.Completeness.Gaps, len(state.PendingContinuations))
		}
		if pub.CountsObservedOnly {
			t.Fatalf("expected CountsObservedOnly=false on complete generation")
		}
		if pub.KnownTotalParents == nil || *pub.KnownTotalParents != 3 {
			t.Fatalf("expected KnownTotalParents=3, got %v", pub.KnownTotalParents)
		}
		if !sawParent800BeforeAll779Finished {
			t.Fatalf("expected fair round-robin scheduling to service parent #800 before draining all #779 continuations")
		}

		// Verify materialized CapabilityGraphInput contains root pages, issues, comments, edges, and PRs.
		mat := BuildCapabilityGraphInputFromRefreshState(state, clk.Now())
		if len(mat.RootPages) != 2 || len(mat.Issues) != 4 || len(mat.PullRequests) != 1 {
			t.Fatalf("unexpected materialized counts: root_pages=%d issues=%d prs=%d",
				len(mat.RootPages), len(mat.Issues), len(mat.PullRequests))
		}
	})

	t.Run("OverlappingPagesMovingMembershipRecheckAndPageLimits", func(t *testing.T) {
		clk := &fakeRefreshClock{now: time.Date(2026, 12, 27, 13, 0, 0, 0, time.UTC)}
		policy := DefaultCapabilityGraphPolicy(repo)
		policy.MaxRequestsPerPass = 4
		policy.MaxCommentPages = 2
		policy.MaxAssociationPages = 2
		policy.FreshnessTTLSeconds = 300
		policy.FullReconcileIntervalSeconds = 600
		policy.MaxHoldSeconds = 1200

		state, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}

		p777 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 777}
		p778 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 778}
		p779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 779}

		// Cycle 1: Page 1 has #777, #778; Page 2 overlaps #778 and adds #779.
		plan1, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("plan1: %v", err)
		}
		ts := clk.Now()
		state, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  clk.Now(),
			Plan: &plan1,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     plan1.Requests[0],
				StatusCode:  200,
				ETag:        `"p1-c1"`,
				ObservedAt:  &ts,
				HasNextPage: true,
				NextPage:    2,
				RootIssues:  []CapabilityGraphRepoIssueRef{p777, p778},
			}},
		})
		if err != nil {
			t.Fatalf("apply page 1: %v", err)
		}

		// Apply page 2 with overlapping #778 and #779.
		plan2, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("plan2: %v", err)
		}
		var res2 CapabilityGraphPassResult
		var resps2 []CapabilityGraphSourceResponse
		for _, req := range plan2.Requests {
			switch req.Kind {
			case CapabilityGraphRequestRootPage:
				resps2 = append(resps2, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ETag:        `"p2-c1"`,
					ObservedAt:  &ts,
					HasNextPage: false,
					RootIssues:  []CapabilityGraphRepoIssueRef{p778, p779},
				})
			case CapabilityGraphRequestIssue:
				resps2 = append(resps2, CapabilityGraphSourceResponse{
					Request:    req,
					StatusCode: 200,
					ETag:       `"iss"`,
					ObservedAt: &ts,
					Issue:      &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: req.Issue, State: "open"}},
				})
			}
		}
		state, res2, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:       clk.Now(),
			Plan:      &plan2,
			Responses: resps2,
		})
		if err != nil {
			t.Fatalf("apply page 2: %v", err)
		}
		if res2.DeduplicatedRootParents != 1 {
			t.Fatalf("expected 1 deduplicated overlapping root parent (#778), got %d", res2.DeduplicatedRootParents)
		}
		if len(res2.Published.Parents) != 3 {
			t.Fatalf("expected 3 unique parents after overlap dedup, got %d", len(res2.Published.Parents))
		}

		// Finish remaining parent #779 issue fetch so cycle 1 completes.
		plan3, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("plan3: %v", err)
		}
		var resps3 []CapabilityGraphSourceResponse
		for _, req := range plan3.Requests {
			resps3 = append(resps3, CapabilityGraphSourceResponse{
				Request:               req,
				StatusCode:            200,
				ETag:                  `"iss-779"`,
				ObservedAt:            &ts,
				NeedsCommentPages:     true,
				NeedsAssociationPages: true,
				Issue:                 &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: req.Issue, State: "open"}},
			})
		}
		state, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: clk.Now(), Plan: &plan3, Responses: resps3})
		if err != nil {
			t.Fatalf("apply plan3: %v", err)
		}

		// Test overlapping comments + MaxCommentPages=2 overrun + MaxAssociationPages=2 overrun.
		// Page 1 of comments & associations:
		plan4, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("plan4: %v", err)
		}
		var resps4 []CapabilityGraphSourceResponse
		for _, req := range plan4.Requests {
			switch req.Kind {
			case CapabilityGraphRequestCommentPage:
				resps4 = append(resps4, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ObservedAt:  &ts,
					HasNextPage: true,
					NextPage:    2,
					Comments:    []Comment{{ID: 9001, Author: "KameronKales", AuthorAssociation: "OWNER", Body: "overlap"}},
				})
			case CapabilityGraphRequestAssociationPage:
				resps4 = append(resps4, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ObservedAt:  &ts,
					HasNextPage: true,
					NextPage:    2,
				})
			}
		}
		state, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: clk.Now(), Plan: &plan4, Responses: resps4})
		if err != nil {
			t.Fatalf("apply plan4: %v", err)
		}

		// Page 2 of comments (overlaps comment 9001 and claims page 3 > MaxCommentPages=2)
		// and Page 2 of associations (claims page 3 > MaxAssociationPages=2):
		plan5, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("plan5: %v", err)
		}
		var resps5 []CapabilityGraphSourceResponse
		for _, req := range plan5.Requests {
			switch req.Kind {
			case CapabilityGraphRequestCommentPage:
				resps5 = append(resps5, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ObservedAt:  &ts,
					HasNextPage: true,
					NextPage:    3, // exceeds MaxCommentPages=2!
					Comments: []Comment{
						{ID: 9001, Author: "KameronKales", AuthorAssociation: "OWNER", Body: "overlap"},
						{ID: 9002, Author: "KameronKales", AuthorAssociation: "OWNER", Body: "unique"},
					},
				})
			case CapabilityGraphRequestAssociationPage:
				resps5 = append(resps5, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ObservedAt:  &ts,
					HasNextPage: true,
					NextPage:    3, // exceeds MaxAssociationPages=2!
				})
			}
		}
		var res5 CapabilityGraphPassResult
		state, res5, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: clk.Now(), Plan: &plan5, Responses: resps5})
		if err != nil {
			t.Fatalf("apply plan5: %v", err)
		}
		if res5.DeduplicatedComments != 1 {
			t.Fatalf("expected 1 deduplicated overlapping comment, got %d", res5.DeduplicatedComments)
		}
		var sawCommentOverrun, sawAssocOverrun bool
		for _, g := range res5.Published.Generation.Completeness.Gaps {
			if g.Code == CapabilityGraphGapCommentPageUnreadable && strings.Contains(g.Source, "/comments/page/3") {
				sawCommentOverrun = true
			}
			if g.Code == CapabilityGraphGapSourceUnavailable && strings.Contains(g.Source, "/associations/page/3") {
				sawAssocOverrun = true
			}
		}
		if !sawCommentOverrun || !sawAssocOverrun {
			t.Fatalf("expected both comment_page_unreadable and source_unavailable overrun gaps, got %+v", res5.Published.Generation.Completeness.Gaps)
		}
		// Ensure planner never schedules page 3 beyond policy limits.
		planAfterOverrun, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("planAfterOverrun: %v", err)
		}
		for _, req := range planAfterOverrun.Requests {
			if (req.Kind == CapabilityGraphRequestCommentPage && req.Page > 2) ||
				(req.Kind == CapabilityGraphRequestAssociationPage && req.Page > 2) {
				t.Fatalf("planner scheduled out-of-bounds page request: %+v", req)
			}
		}

		// Trigger Cycle 2 (full reconcile after FullReconcileIntervalSeconds) where #777 and #778
		// do NOT appear in root page 1 (moving pages / closed). Must enqueue membership_recheck
		// before deleting either parent!
		clk.Advance(600 * time.Second)
		ts2 := clk.Now()
		state.ForceFullReconcile = true
		planRec, err := PlanCapabilityGraphRefresh(state, ts2)
		if err != nil {
			t.Fatalf("planRec: %v", err)
		}
		if !planRec.FullReconcileTriggered {
			t.Fatalf("expected FullReconcileTriggered=true")
		}
		var rootReq CapabilityGraphSourceRequest
		for _, req := range planRec.Requests {
			if req.Kind == CapabilityGraphRequestRootPage {
				rootReq = req
				break
			}
		}
		var resRec CapabilityGraphPassResult
		state, resRec, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  ts2,
			Plan: &planRec,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     rootReq,
				StatusCode:  200,
				ETag:        `"p1-c2"`,
				ObservedAt:  &ts2,
				HasNextPage: false,
				PageMoved:   true,
				RootIssues:  []CapabilityGraphRepoIssueRef{p779}, // #777 and #778 absent!
			}},
		})
		if err != nil {
			t.Fatalf("apply moving-page root: %v", err)
		}
		if resRec.MembershipRechecksAdded != 2 {
			t.Fatalf("expected 2 membership rechecks added for absent #777 and #778, got %d", resRec.MembershipRechecksAdded)
		}
		// Both #777 and #778 MUST still be retained until membership recheck confirms!
		if len(resRec.Published.Parents) != 3 {
			t.Fatalf("expected all 3 parents retained prior to membership recheck, got %d", len(resRec.Published.Parents))
		}

		// Execute membership rechecks: #777 is closed (removed), #778 is still open (moved pages -> retained!).
		planCheck, err := PlanCapabilityGraphRefresh(state, ts2)
		if err != nil {
			t.Fatalf("planCheck: %v", err)
		}
		stillOpenTrue := true
		stillOpenFalse := false
		var checkResps []CapabilityGraphSourceResponse
		for _, req := range planCheck.Requests {
			if req.Kind != CapabilityGraphRequestMembershipRecheck {
				continue
			}
			if req.Issue == 777 {
				checkResps = append(checkResps, CapabilityGraphSourceResponse{
					Request:         req,
					StatusCode:      200,
					ObservedAt:      &ts2,
					StillOpenParent: &stillOpenFalse,
				})
			} else if req.Issue == 778 {
				checkResps = append(checkResps, CapabilityGraphSourceResponse{
					Request:         req,
					StatusCode:      200,
					ObservedAt:      &ts2,
					StillOpenParent: &stillOpenTrue,
				})
			}
		}
		var resCheck CapabilityGraphPassResult
		state, resCheck, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:       ts2,
			Plan:      &planCheck,
			Responses: checkResps,
		})
		if err != nil {
			t.Fatalf("apply membership rechecks: %v", err)
		}
		if len(resCheck.Published.Parents) != 2 {
			t.Fatalf("expected 2 open parents (#778 retained, #779 open; #777 closed & dropped), got %d (%+v)",
				len(resCheck.Published.Parents), resCheck.Published.Parents)
		}
		if resCheck.Published.Parents[0].Ref != p778 || resCheck.Published.Parents[1].Ref != p779 {
			t.Fatalf("unexpected surviving parents: %+v", resCheck.Published.Parents)
		}
	})

	t.Run("ColdStartUnavailableVsExhaustiveEmptyAndZeroRequestReads", func(t *testing.T) {
		clk := &fakeRefreshClock{now: time.Date(2026, 12, 27, 14, 0, 0, 0, time.UTC)}
		policy := DefaultCapabilityGraphPolicy(repo)
		policy.MaxRequestsPerPass = 2
		policy.FreshnessTTLSeconds = 300
		policy.FullReconcileIntervalSeconds = 900
		policy.MaxHoldSeconds = 1800

		state, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}

		// 1. Cold start read-only query before any pass: unavailable, never complete, 0 requests.
		coldView := ReadCapabilityGraphGeneration(state, clk.Now())
		if coldView.SourceRequestsIssued != 0 {
			t.Fatalf("expected 0 source requests on cold read, got %d", coldView.SourceRequestsIssued)
		}
		if coldView.Published.Generation.Completeness.Status != CapabilityGraphCompletenessUnavailable {
			t.Fatalf("expected cold start completeness=unavailable, got %q", coldView.Published.Generation.Completeness.Status)
		}
		if coldView.Published.KnownTotalParents != nil {
			t.Fatalf("expected cold start KnownTotalParents=nil, got %d", *coldView.Published.KnownTotalParents)
		}
		if coldView.Published.SchedulerStatus != SchedulerStatusCapabilityEligibilityUnknown {
			t.Fatalf("expected cold start scheduler_status=capability_eligibility_unknown, got %q", coldView.Published.SchedulerStatus)
		}

		// 2. Cold start where page 1 fails with 429: STILL unavailable (zero usable pages!).
		planCold, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("planCold: %v", err)
		}
		retryAt := clk.Now().Add(60 * time.Second)
		var resColdFail CapabilityGraphPassResult
		state, resColdFail, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  clk.Now(),
			Plan: &planCold,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     planCold.Requests[0],
				StatusCode:  429,
				RateLimited: true,
				RetryAfter:  &retryAt,
				Error:       "API rate limit exceeded",
			}},
		})
		if err != nil {
			t.Fatalf("apply cold 429: %v", err)
		}
		if resColdFail.Published.Generation.Completeness.Status != CapabilityGraphCompletenessUnavailable {
			t.Fatalf("expected cold-start page-1 429 to publish unavailable, got %q", resColdFail.Published.Generation.Completeness.Status)
		}
		if resColdFail.Published.KnownTotalParents != nil {
			t.Fatalf("expected KnownTotalParents=nil on cold-start 429")
		}

		// 3. Exhaustive successful zero-parent scan at retryAt -> complete with known total 0!
		clk.Advance(60 * time.Second)
		planEmpty, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("planEmpty: %v", err)
		}
		if len(planEmpty.Requests) != 1 || !planEmpty.Requests[0].IsRetry {
			t.Fatalf("expected 1 retry request at RetryAfter, got %+v", planEmpty.Requests)
		}
		tsEmpty := clk.Now()
		var resEmpty CapabilityGraphPassResult
		state, resEmpty, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  tsEmpty,
			Plan: &planEmpty,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     planEmpty.Requests[0],
				StatusCode:  200,
				ETag:        `"empty-etag-1"`,
				ObservedAt:  &tsEmpty,
				HasNextPage: false,
				RootIssues:  nil,
			}},
		})
		if err != nil {
			t.Fatalf("apply empty complete: %v", err)
		}
		if resEmpty.RetriesExecuted != 1 {
			t.Fatalf("expected RetriesExecuted=1, got %d", resEmpty.RetriesExecuted)
		}
		if resEmpty.Published.Generation.Completeness.Status != CapabilityGraphCompletenessComplete {
			t.Fatalf("expected exhaustive empty inventory completeness=complete, got %q", resEmpty.Published.Generation.Completeness.Status)
		}
		if resEmpty.Published.KnownTotalParents == nil || *resEmpty.Published.KnownTotalParents != 0 {
			t.Fatalf("expected exhaustive empty inventory KnownTotalParents=0, got %v", resEmpty.Published.KnownTotalParents)
		}
		if resEmpty.Published.CountsObservedOnly {
			t.Fatalf("expected CountsObservedOnly=false on complete empty inventory")
		}

		// 4. Repeated read-only management queries issue 0 source requests and coalesce.
		reqsBefore := state.TotalSourceRequests
		for i := 0; i < 10; i++ {
			clk.Advance(5 * time.Second)
			view := ReadCapabilityGraphGeneration(state, clk.Now())
			if view.SourceRequestsIssued != 0 {
				t.Fatalf("management read %d issued %d source requests, expected 0", i, view.SourceRequestsIssued)
			}
			if view.Published.Generation.Provenance.Source != CapabilityGraphProvenanceSource {
				t.Fatalf("expected provenance source=%q, got %q", CapabilityGraphProvenanceSource, view.Published.Generation.Provenance.Source)
			}
			if view.FreshnessSeconds != int64((i+1)*5) {
				t.Fatalf("expected FreshnessSeconds=%d, got %d", (i+1)*5, view.FreshnessSeconds)
			}
			planCoalesced, err := PlanCapabilityGraphRefresh(state, clk.Now())
			if err != nil {
				t.Fatalf("PlanCapabilityGraphRefresh coalesced: %v", err)
			}
			if !planCoalesced.Coalesced || len(planCoalesced.Requests) != 0 {
				t.Fatalf("expected fresh generation to coalesce with 0 requests, got %+v", planCoalesced)
			}
		}
		if state.TotalSourceRequests != reqsBefore {
			t.Fatalf("expected TotalSourceRequests unchanged (%d), got %d", reqsBefore, state.TotalSourceRequests)
		}

		// 5. In-flight pass coalescing returns 0 requests.
		inFlightState := state
		inFlightState.InFlightPassID = "pass-active-1"
		planInFlight, err := PlanCapabilityGraphRefresh(inFlightState, clk.Now().Add(time.Hour))
		if err != nil {
			t.Fatalf("planInFlight: %v", err)
		}
		if !planInFlight.Coalesced || planInFlight.CoalesceReason != "inflight_pass_coalesced" || len(planInFlight.Requests) != 0 {
			t.Fatalf("expected inflight_pass_coalesced with 0 requests, got %+v", planInFlight)
		}

		// 6. Periodic full-root reconciliation triggers at FullReconcileIntervalSeconds with conditional ETag 304
		//    still counting 1 toward MaxRequestsPerPass!
		clk.Advance(850 * time.Second) // total 900s since tsEmpty
		planFull, err := PlanCapabilityGraphRefresh(state, clk.Now())
		if err != nil {
			t.Fatalf("planFull: %v", err)
		}
		if !planFull.FullReconcileTriggered {
			t.Fatalf("expected periodic FullReconcileTriggered=true at FullReconcileIntervalSeconds")
		}
		if len(planFull.Requests) != 1 || !planFull.Requests[0].IsConditional || planFull.Requests[0].IfNoneMatch != `"empty-etag-1"` {
			t.Fatalf("expected 1 conditional ETag request, got %+v", planFull.Requests)
		}
		ts304 := clk.Now()
		var res304 CapabilityGraphPassResult
		state, res304, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  ts304,
			Plan: &planFull,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     planFull.Requests[0],
				StatusCode:  304,
				NotModified: true,
				ETag:        `"empty-etag-1"`,
				ObservedAt:  &ts304,
			}},
		})
		if err != nil {
			t.Fatalf("apply 304: %v", err)
		}
		if res304.RequestsExecuted != 1 || res304.ConditionalNotModified != 1 || res304.BudgetRemaining != 1 {
			t.Fatalf("expected 304 to count 1 toward MaxRequestsPerPass=2, got executed=%d 304=%d remaining=%d",
				res304.RequestsExecuted, res304.ConditionalNotModified, res304.BudgetRemaining)
		}
		if res304.Published.Generation.Completeness.Status != CapabilityGraphCompletenessComplete {
			t.Fatalf("expected complete after 304 conditional confirmation, got %q", res304.Published.Generation.Completeness.Status)
		}
	})

	t.Run("Page2RateLimitStaleCacheMissingChildAndTimestampPreservation", func(t *testing.T) {
		clk := &fakeRefreshClock{now: time.Date(2026, 12, 27, 15, 0, 0, 0, time.UTC)}
		t0 := clk.Now()
		policy := DefaultCapabilityGraphPolicy(repo)
		policy.MaxRequestsPerPass = 2
		policy.FreshnessTTLSeconds = 300
		policy.FullReconcileIntervalSeconds = 900
		policy.MaxHoldSeconds = 1800

		state, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}

		p779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 779}
		p780 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 780}
		missingChild := CapabilityGraphRepoIssueRef{Repository: repo, Number: 999}

		// Pass 1 at t0: root page 1 returns #779 and #780 with HasNextPage=true.
		plan1, err := PlanCapabilityGraphRefresh(state, t0)
		if err != nil {
			t.Fatalf("plan1: %v", err)
		}
		state, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  t0,
			Plan: &plan1,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     plan1.Requests[0],
				StatusCode:  200,
				ETag:        `"p1"`,
				ObservedAt:  &t0,
				HasNextPage: true,
				NextPage:    2,
				RootIssues:  []CapabilityGraphRepoIssueRef{p779, p780},
			}},
		})
		if err != nil {
			t.Fatalf("apply page 1: %v", err)
		}

		// Pass 2 at t0+10s: page 2 returns 429 rate_limited with Retry-After and embedded secret!
		// #779 returns DeclaredChildren=[#999].
		t1 := clk.Advance(10 * time.Second)
		retryAfter := t1.Add(120 * time.Second)
		secretToken := "ghp_superSecretLiveTokenValue1234567890"
		plan2, err := PlanCapabilityGraphRefresh(state, t1)
		if err != nil {
			t.Fatalf("plan2: %v", err)
		}
		var resps2 []CapabilityGraphSourceResponse
		for _, req := range plan2.Requests {
			switch req.Kind {
			case CapabilityGraphRequestRootPage:
				resps2 = append(resps2, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  429,
					RateLimited: true,
					RetryAfter:  &retryAfter,
					Error:       "secondary rate limit hit with Bearer " + secretToken,
				})
			case CapabilityGraphRequestIssue:
				resps2 = append(resps2, CapabilityGraphSourceResponse{
					Request:          req,
					StatusCode:       200,
					ETag:             `"iss-779"`,
					ObservedAt:       &t1,
					DeclaredChildren: []CapabilityGraphChildTarget{{Ref: missingChild, SliceKey: "cap-779:missing"}},
					Issue:            &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 779, State: "open"}},
				})
			}
		}
		var res2 CapabilityGraphPassResult
		state, res2, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:          t1,
			Plan:         &plan2,
			Responses:    resps2,
			KnownSecrets: []string{secretToken},
		})
		if err != nil {
			t.Fatalf("apply pass 2: %v", err)
		}

		if res2.Published.Generation.Completeness.Status != CapabilityGraphCompletenessPartial {
			t.Fatalf("expected completeness=partial on page-2 429, got %q", res2.Published.Generation.Completeness.Status)
		}
		var rateLimitGap *CapabilityGraphGap
		for i := range res2.Published.Generation.Completeness.Gaps {
			g := &res2.Published.Generation.Completeness.Gaps[i]
			if strings.Contains(g.Message, secretToken) || strings.Contains(g.RecoveryAction, secretToken) || strings.Contains(g.Source, secretToken) {
				t.Fatalf("secret leaked in gap: %+v", *g)
			}
			if g.Code == CapabilityGraphGapRateLimited && g.Source == "github/open-capabilities/page/2" {
				rateLimitGap = g
			}
		}
		if rateLimitGap == nil {
			t.Fatalf("expected scoped rate_limited gap for github/open-capabilities/page/2, got %+v", res2.Published.Generation.Completeness.Gaps)
		}
		if rateLimitGap.RetryAfter == nil || !rateLimitGap.RetryAfter.Equal(retryAfter) {
			t.Fatalf("expected RetryAfter=%s on gap, got %v", retryAfter, rateLimitGap.RetryAfter)
		}
		if strings.TrimSpace(rateLimitGap.RecoveryAction) == "" {
			t.Fatalf("expected non-empty sanitized recovery action on rate_limited gap")
		}

		// Verify previously observed parent #780 is RETAINED with its ORIGINAL observed_at (t0)!
		var snap780 *CapabilityGraphObservedParentSnapshot
		for i := range res2.Published.Parents {
			if res2.Published.Parents[i].Ref == p780 {
				snap780 = &res2.Published.Parents[i]
			}
		}
		if snap780 == nil || !snap780.ObservedAt.Equal(t0) {
			t.Fatalf("expected retained parent #780 to preserve original observed_at=%s, got %+v", t0, snap780)
		}

		// Before RetryAfter: planner MUST NOT schedule page 2, while it CAN fetch #780 and missing child #999.
		t2 := clk.Advance(30 * time.Second)
		plan3, err := PlanCapabilityGraphRefresh(state, t2)
		if err != nil {
			t.Fatalf("plan3 before retry_after: %v", err)
		}
		if plan3.RateLimitedCount < 1 || plan3.EarliestRetryAfter == nil || !plan3.EarliestRetryAfter.Equal(retryAfter) {
			t.Fatalf("expected RateLimitedCount>=1 and EarliestRetryAfter=%s, got count=%d retry=%v",
				retryAfter, plan3.RateLimitedCount, plan3.EarliestRetryAfter)
		}
		var resps3 []CapabilityGraphSourceResponse
		for _, req := range plan3.Requests {
			if req.Kind == CapabilityGraphRequestRootPage && req.Page == 2 {
				t.Fatalf("planner retried rate-limited root page 2 before RetryAfter!")
			}
			if req.Kind == CapabilityGraphRequestIssue && req.Issue == 999 {
				resps3 = append(resps3, CapabilityGraphSourceResponse{
					Request:    req,
					StatusCode: 404,
					NotFound:   true,
					Error:      "Not Found",
				})
			} else if req.Kind == CapabilityGraphRequestIssue && req.Issue == 780 {
				resps3 = append(resps3, CapabilityGraphSourceResponse{
					Request:    req,
					StatusCode: 200,
					ETag:       `"iss-780"`,
					ObservedAt: &t2,
					Issue:      &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 780, State: "open"}},
				})
			}
		}
		var res3 CapabilityGraphPassResult
		state, res3, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:       t2,
			Plan:      &plan3,
			Responses: resps3,
		})
		if err != nil {
			t.Fatalf("apply pass 3: %v", err)
		}
		var sawMissingChild bool
		for _, g := range res3.Published.Generation.Completeness.Gaps {
			if g.Code == CapabilityGraphGapChildMissing && g.Issue == 779 && g.SliceKey == "cap-779:missing" {
				sawMissingChild = true
			}
		}
		if !sawMissingChild {
			t.Fatalf("expected scoped child_missing gap for #779 slice cap-779:missing, got %+v", res3.Published.Generation.Completeness.Gaps)
		}

		// Expired/stale cache: advance clock past FreshnessTTLSeconds (300s) without refreshing.
		// Retained observations MUST preserve original observed_at and emit stale gap!
		tStale := clk.Advance(400 * time.Second)
		var resStale CapabilityGraphPassResult
		state, resStale, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now: tStale,
		})
		if err != nil {
			t.Fatalf("apply stale tick: %v", err)
		}
		if resStale.Published.Generation.Completeness.Status != CapabilityGraphCompletenessPartial {
			t.Fatalf("expected completeness=partial on expired/stale cache, got %q", resStale.Published.Generation.Completeness.Status)
		}
		var sawStaleGap bool
		for _, g := range resStale.Published.Generation.Completeness.Gaps {
			if g.Code == CapabilityGraphGapStale {
				sawStaleGap = true
				break
			}
		}
		if !sawStaleGap || len(resStale.Published.Generation.Completeness.StaleSources) == 0 {
			t.Fatalf("expected stale gap and non-empty StaleSources, got gaps=%+v stale=%+v",
				resStale.Published.Generation.Completeness.Gaps, resStale.Published.Generation.Completeness.StaleSources)
		}
		for _, ps := range resStale.Published.Parents {
			if !ps.Stale {
				t.Fatalf("expected parent %s to be marked Stale=true", ps.Ref)
			}
			if ps.ObservedAt.Equal(tStale) {
				t.Fatalf("stale parent %s had its observed_at refreshed into fresh time %s!", ps.Ref, tStale)
			}
		}
		if !resStale.Published.Generation.ObservedAt.Before(tStale) {
			t.Fatalf("expected partial generation ObservedAt (%s) to preserve older retained observation time before %s",
				resStale.Published.Generation.ObservedAt, tStale)
		}
	})

	t.Run("GlobalVsPerParentGateIsolation", func(t *testing.T) {
		clk := &fakeRefreshClock{now: time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)}
		t0 := clk.Now()
		policy := DefaultCapabilityGraphPolicy(repo)
		policy.MaxRequestsPerPass = 10

		p779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 779}
		p780 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 780}
		p781 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 781}
		p782 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 782}
		childMissing := CapabilityGraphRepoIssueRef{Repository: repo, Number: 1099}

		// Dependency graph: #781 -> #780 -> #779; #782 is independent.
		deps := map[CapabilityGraphRepoIssueRef][]CapabilityGraphRepoIssueRef{
			p780: {p779},
			p781: {p780},
		}

		// Case A: Root enumeration incomplete (page 2 rate-limited) and P0 coverage NOT independently proved.
		stateA, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}
		planA, _ := PlanCapabilityGraphRefresh(stateA, t0)
		stateA, _, err = ApplyCapabilityGraphPass(stateA, CapabilityGraphPassInput{
			Now:  t0,
			Plan: &planA,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     planA.Requests[0],
				StatusCode:  200,
				ObservedAt:  &t0,
				HasNextPage: true,
				NextPage:    2,
				RootIssues:  []CapabilityGraphRepoIssueRef{p779, p782},
			}},
		})
		if err != nil {
			t.Fatalf("apply stateA page 1: %v", err)
		}
		gateUnproved, err := EvaluateCapabilityGraphGateIsolation(stateA, CapabilityGraphGlobalGates{
			ProjectControlProved: true,
			P0CoverageProved:     false, // root cannot prove P0 absence!
			ActiveJobsProved:     true,
			CapacityProved:       true,
		}, deps, t0)
		if err != nil {
			t.Fatalf("EvaluateCapabilityGraphGateIsolation A: %v", err)
		}
		if !gateUnproved.GlobalHold || !gateUnproved.LowerPriorityWorkHeld || gateUnproved.UnaffectedWorkReleased {
			t.Fatalf("expected incomplete root without P0 proof to hold lower-priority work, got %+v", gateUnproved)
		}
		if gateUnproved.RootCanProveP0Absence {
			t.Fatalf("expected RootCanProveP0Absence=false when root incomplete and P0CoverageProved=false")
		}

		gates := CapabilityGraphGlobalGates{
			ProjectControlProved: true, P0CoverageProved: true,
			ActiveJobsProved: true, CapacityProved: true,
		}
		rootHold, err := EvaluateCapabilityGraphGateIsolation(stateA, gates, deps, t0)
		if err != nil {
			t.Fatal(err)
		}
		if !rootHold.GlobalHold || rootHold.GlobalHoldReason != "incomplete_root_enumeration" ||
			len(rootHold.ReleasedParents) != 0 || !slices.Equal(rootHold.HeldParents, []CapabilityGraphRepoIssueRef{p779, p780, p781, p782}) ||
			!rootHold.UnaffectedWorkReleased || rootHold.LowerPriorityWorkHeld {
			t.Fatalf("expected incomplete root to hold every capability parent while independent work can proceed: %+v", rootHold)
		}

		// Case B: Complete root enumeration + all 4 global gates independently proved,
		// with a single-parent child_missing gap confined to #779.
		stateB, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState B: %v", err)
		}
		planB1, _ := PlanCapabilityGraphRefresh(stateB, t0)
		stateB, _, err = ApplyCapabilityGraphPass(stateB, CapabilityGraphPassInput{
			Now:  t0,
			Plan: &planB1,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     planB1.Requests[0],
				StatusCode:  200,
				ObservedAt:  &t0,
				HasNextPage: false,
				RootIssues:  []CapabilityGraphRepoIssueRef{p779, p780, p781, p782},
			}},
		})
		if err != nil {
			t.Fatalf("apply stateB root: %v", err)
		}
		planB2, _ := PlanCapabilityGraphRefresh(stateB, t0)
		var respsB2 []CapabilityGraphSourceResponse
		for _, req := range planB2.Requests {
			r := CapabilityGraphSourceResponse{
				Request:    req,
				StatusCode: 200,
				ObservedAt: &t0,
				Issue:      &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: req.Issue, State: "open"}},
			}
			if req.Issue == 779 {
				r.DeclaredChildren = []CapabilityGraphChildTarget{{Ref: childMissing, SliceKey: "cap-779:s10"}}
			}
			respsB2 = append(respsB2, r)
		}
		stateB, _, err = ApplyCapabilityGraphPass(stateB, CapabilityGraphPassInput{Now: t0, Plan: &planB2, Responses: respsB2})
		if err != nil {
			t.Fatalf("apply stateB issues: %v", err)
		}
		planB3, _ := PlanCapabilityGraphRefresh(stateB, t0)
		var resB3 CapabilityGraphPassResult
		stateB, resB3, err = ApplyCapabilityGraphPass(stateB, CapabilityGraphPassInput{
			Now:  t0,
			Plan: &planB3,
			Responses: []CapabilityGraphSourceResponse{{
				Request:    planB3.Requests[0],
				StatusCode: 404,
				NotFound:   true,
				Error:      "child missing",
			}},
			GlobalGates:        &gates,
			ParentDependencies: deps,
		})
		if err != nil {
			t.Fatalf("apply stateB missing child: %v", err)
		}
		gd := resB3.Published.GateDecision
		if gd == nil {
			t.Fatalf("expected GateDecision on published generation")
		}
		if gd.GlobalHold || gd.LowerPriorityWorkHeld || !gd.UnaffectedWorkReleased {
			t.Fatalf("expected unaffected work released when global gates proved and gap isolated to #779, got %+v", *gd)
		}
		if len(gd.HeldParents) != 3 || gd.HeldParents[0] != p779 || gd.HeldParents[1] != p780 || gd.HeldParents[2] != p781 {
			t.Fatalf("expected HeldParents=[#779,#780,#781] (parent + dependent closure), got %+v", gd.HeldParents)
		}
		if len(gd.ReleasedParents) != 1 || gd.ReleasedParents[0] != p782 {
			t.Fatalf("expected ReleasedParents=[#782], got %+v", gd.ReleasedParents)
		}
		// At the node limit the entire closure is proved, even with a cycle.
		stateB.Policy.MaxGraphNodes = 3
		deps[p779] = []CapabilityGraphRepoIssueRef{p781}
		atLimit, err := EvaluateCapabilityGraphGateIsolation(stateB, gates, deps, t0)
		if err != nil {
			t.Fatal(err)
		}
		if atLimit.GlobalHold || !slices.Equal(atLimit.ReleasedParents, []CapabilityGraphRepoIssueRef{p782}) {
			t.Fatalf("exactly bounded closure should release the independent parent: %+v", atLimit)
		}

		// Extend the chain two nodes beyond the limit. The tail and the
		// independent parent must both remain held when isolation is unproved.
		p783 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 783}
		p784 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 784}
		deps[p783] = []CapabilityGraphRepoIssueRef{p781}
		deps[p784] = []CapabilityGraphRepoIssueRef{p783}
		overLimit, err := EvaluateCapabilityGraphGateIsolation(stateB, gates, deps, t0)
		if err != nil {
			t.Fatal(err)
		}
		wantHeld := []CapabilityGraphRepoIssueRef{p779, p780, p781, p782, p783, p784}
		if !overLimit.GlobalHold || overLimit.GlobalHoldReason != "dependency_closure_bound_exceeded" ||
			overLimit.UnaffectedWorkReleased || !overLimit.LowerPriorityWorkHeld ||
			len(overLimit.ReleasedParents) != 0 || !slices.Equal(overLimit.HeldParents, wantHeld) {
			t.Fatalf("incomplete dependent closure must hold all parents: %+v", overLimit)
		}

		stateB.Policy.MaxGraphNodes = len(wantHeld)
		stateB.Policy.MaxGraphDepth = 2
		overDepth, err := EvaluateCapabilityGraphGateIsolation(stateB, gates, deps, t0)
		if err != nil {
			t.Fatal(err)
		}
		if !overDepth.GlobalHold || overDepth.GlobalHoldReason != "dependency_closure_bound_exceeded" ||
			overDepth.UnaffectedWorkReleased || len(overDepth.ReleasedParents) != 0 || !slices.Equal(overDepth.HeldParents, wantHeld) {
			t.Fatalf("unproved dependent closure past depth limit must hold all parents: %+v", overDepth)
		}
	})

	t.Run("BudgetExemptHoldUnchangedWorkerRetryAndHoldCeilingEscalationRecovery", func(t *testing.T) {
		clk := &fakeRefreshClock{now: time.Date(2026, 12, 27, 17, 0, 0, 0, time.UTC)}
		t0 := clk.Now()

		// Verify exempt policy validator rejects priority:p0.
		badExempt := DefaultCapabilityGraphExemptPolicy()
		badExempt.IncidentPriority = "priority:p0"
		if err := ValidateCapabilityGraphExemptPolicy(badExempt); err == nil {
			t.Fatalf("expected ValidateCapabilityGraphExemptPolicy to reject priority:p0")
		}

		// Baseline ADR-0004 worker retry accounting with 2 prior unproductive attempts.
		workerSnap := Snapshot{
			Repository: repo,
			Issues: []Issue{{
				Repository: repo,
				Number:     779,
				State:      "open",
				Labels:     []string{"stage:verify"},
			}},
			ControllerExport: &ControllerObservationExport{
				Schema:     ControllerObservationExportSchemaV1,
				Repository: repo,
				WorkItemExecutions: []ControllerWorkItemExecution{
					{
						JobID:             "job-1",
						Repository:        repo,
						TargetKey:         "issue-779",
						Issue:             779,
						Stage:             "verify",
						Outcome:           "failed",
						ExitCode:          intPtr(1),
						TerminationReason: "hard_exit",
						FailureClass:      FailureClassImplementationDefect,
						FailureSubcode:    FailureSubcodeHardExitMissingSummary,
						CompletedAt:       timePtr(t0.Add(-20 * time.Minute)),
					},
					{
						JobID:             "job-2",
						Repository:        repo,
						TargetKey:         "issue-779",
						Issue:             779,
						Stage:             "verify",
						Outcome:           "failed",
						ExitCode:          intPtr(1),
						TerminationReason: "hard_exit",
						FailureClass:      FailureClassImplementationDefect,
						FailureSubcode:    FailureSubcodeHardExitMissingSummary,
						CompletedAt:       timePtr(t0.Add(-10 * time.Minute)),
					},
				},
			},
		}
		beforeRetry, err := EvaluateWorkItemRetries(workerSnap, WorkItemRetryOptions{Now: &t0})
		if err != nil || len(beforeRetry.Decisions) != 1 || beforeRetry.Decisions[0].ConsecutiveUnproductive != 2 {
			t.Fatalf("unexpected baseline worker retry decision: err=%v report=%+v", err, beforeRetry)
		}

		policy := DefaultCapabilityGraphPolicy(repo)
		policy.MaxRequestsPerPass = 2
		policy.FreshnessTTLSeconds = 300
		policy.FullReconcileIntervalSeconds = 900
		policy.MaxHoldSeconds = 1800 // 30 minutes

		state, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}

		p779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 779}
		child901 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 901}

		// Step 1 (t0): page 1 succeeds (#779), page 2 hits 429 with Retry-After = t0 + 3600s (LATER than MaxHoldSeconds=1800s!).
		plan1, _ := PlanCapabilityGraphRefresh(state, t0)
		state, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  t0,
			Plan: &plan1,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     plan1.Requests[0],
				StatusCode:  200,
				ETag:        `"p1"`,
				ObservedAt:  &t0,
				HasNextPage: true,
				NextPage:    2,
				RootIssues:  []CapabilityGraphRepoIssueRef{p779},
			}},
		})
		if err != nil {
			t.Fatalf("step 1 page 1: %v", err)
		}

		// Record first gap at t0 via page 2 429 with RetryAfter = t0 + 3600s.
		retryFarFuture := t0.Add(3600 * time.Second)
		plan2, _ := PlanCapabilityGraphRefresh(state, t0)
		var resps2 []CapabilityGraphSourceResponse
		for _, req := range plan2.Requests {
			if req.Kind == CapabilityGraphRequestRootPage {
				resps2 = append(resps2, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  429,
					RateLimited: true,
					RetryAfter:  &retryFarFuture,
					Error:       "rate limited for 1h",
				})
			} else {
				resps2 = append(resps2, CapabilityGraphSourceResponse{
					Request:          req,
					StatusCode:       200,
					ETag:             `"iss-779"`,
					ObservedAt:       &t0,
					DeclaredChildren: []CapabilityGraphChildTarget{{Ref: child901, SliceKey: "cap-779:s1"}},
					Issue:            &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 779, State: "open"}},
				})
			}
		}
		var res2 CapabilityGraphPassResult
		state, res2, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: t0, Plan: &plan2, Responses: resps2})
		if err != nil {
			t.Fatalf("step 1 page 2 429: %v", err)
		}
		if res2.Published.HoldLiveness.FirstGapAt == nil || !res2.Published.HoldLiveness.FirstGapAt.Equal(t0) {
			t.Fatalf("expected FirstGapAt=%s, got %v", t0, res2.Published.HoldLiveness.FirstGapAt)
		}
		if !res2.Published.HoldLiveness.BudgetExempt ||
			res2.Published.HoldLiveness.ConsumesWorkerNoProgressBudget ||
			res2.Published.HoldLiveness.ResetsWorkerNoProgressBudget {
			t.Fatalf("discovery hold violated ADR-0004 INV-0004-02 budget-exempt flags: %+v", res2.Published.HoldLiveness)
		}
		if len(res2.EmittedIncidents) != 0 {
			t.Fatalf("expected 0 incidents before MaxHoldSeconds, got %+v", res2.EmittedIncidents)
		}

		// Step 2 (t0 + 600s): JSON restart mid-hold + changing gap code (add child_missing + stale).
		state = mustJSONRestartRefreshState(t, state)
		t600 := clk.Advance(600 * time.Second)
		plan3, _ := PlanCapabilityGraphRefresh(state, t600)
		var resps3 []CapabilityGraphSourceResponse
		for _, req := range plan3.Requests {
			if req.Kind == CapabilityGraphRequestIssue && req.Issue == 901 {
				resps3 = append(resps3, CapabilityGraphSourceResponse{
					Request:    req,
					StatusCode: 404,
					NotFound:   true,
					Error:      "child missing",
				})
			}
		}
		var res3 CapabilityGraphPassResult
		state, res3, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: t600, Plan: &plan3, Responses: resps3})
		if err != nil {
			t.Fatalf("step 2 changing gap code: %v", err)
		}
		if res3.Published.HoldLiveness.FirstGapAt == nil || !res3.Published.HoldLiveness.FirstGapAt.Equal(t0) {
			t.Fatalf("expected FirstGapAt to persist as %s across restart & changing gap codes, got %v",
				t0, res3.Published.HoldLiveness.FirstGapAt)
		}
		if res3.Published.HoldLiveness.HoldDurationSeconds != 600 || res3.Published.HoldLiveness.HoldCeilingExceeded {
			t.Fatalf("expected HoldDurationSeconds=600 and HoldCeilingExceeded=false, got %+v", res3.Published.HoldLiveness)
		}

		// Step 3 (t0 + 1200s): another held pass (verify bounded exempt backoff + cap tracking).
		t1200 := clk.Advance(600 * time.Second)
		state, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: t1200})
		if err != nil {
			t.Fatalf("step 3: %v", err)
		}
		if state.HoldState.ExemptCapReached || state.HoldState.ConsecutiveExemptHolds != 3 || state.HoldState.TotalExemptHoldsInEpoch != 3 {
			t.Fatalf("expected three faulted passes below the cap, got %+v", state.HoldState)
		}
		if state.HoldState.ExemptBackoffSeconds <= 0 || state.HoldState.ExemptBackoffSeconds > DefaultMaxExemptCooldownSeconds {
			t.Fatalf("expected bounded exempt backoff, got %d", state.HoldState.ExemptBackoffSeconds)
		}

		// Step 4 (t0 + 1800s == MaxHoldSeconds, while Retry-After is STILL t0 + 3600s in the future!):
		// Restart mid-hold first to prove persistence across restarts!
		state = mustJSONRestartRefreshState(t, state)
		t1800 := clk.Advance(600 * time.Second)
		planCeil, err := PlanCapabilityGraphRefresh(state, t1800)
		if err != nil {
			t.Fatalf("planCeil: %v", err)
		}
		if !planCeil.HoldCeilingExceeded {
			t.Fatalf("expected plan.HoldCeilingExceeded=true at MaxHoldSeconds even when RetryAfter is later")
		}
		var resCeil CapabilityGraphPassResult
		state, resCeil, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: t1800, Plan: &planCeil})
		if err != nil {
			t.Fatalf("apply hold ceiling: %v", err)
		}
		if !state.HoldState.ExemptCapReached || state.HoldState.ExemptBoundAction != ExemptBoundActionHoldUntilSignal {
			t.Fatalf("expected hold_until_signal on fourth faulted pass, got %+v", state.HoldState)
		}
		if len(resCeil.EmittedIncidents) != 1 {
			t.Fatalf("expected exactly 1 escalation incident at MaxHoldSeconds, got %d (%+v)", len(resCeil.EmittedIncidents), resCeil.EmittedIncidents)
		}
		inc := resCeil.EmittedIncidents[0]
		if inc.Priority == "priority:p0" || !IsValidQuarantineIncidentPriority(inc.Priority) {
			t.Fatalf("escalation incident MUST be non-P0 (INV-0004-04), got %q", inc.Priority)
		}
		if inc.Status != CapabilityGraphIncidentStatusOpen || inc.BlockerStatus != WorkItemBlockerStatusActive || inc.Action != IncidentActionOpenIncident {
			t.Fatalf("unexpected incident open state: %+v", inc)
		}
		if inc.EmissionCount != 1 || !inc.FirstGapAt.Equal(t0) {
			t.Fatalf("expected EmissionCount=1 and FirstGapAt=%s, got %+v", t0, inc)
		}
		if inc.NextRetryAfter == nil || !inc.NextRetryAfter.Equal(retryFarFuture) {
			t.Fatalf("expected incident NextRetryAfter=%s, got %v", retryFarFuture, inc.NextRetryAfter)
		}

		// Step 5 (t0 + 2100s): restart again -> MUST deduplicate (0 new incidents, EmissionCount stays 1).
		state = mustJSONRestartRefreshState(t, state)
		t2100 := clk.Advance(300 * time.Second)
		var resDup CapabilityGraphPassResult
		state, resDup, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: t2100})
		if err != nil {
			t.Fatalf("apply dedup pass: %v", err)
		}
		if len(resDup.EmittedIncidents) != 0 {
			t.Fatalf("expected 0 duplicate incidents on subsequent held pass, got %+v", resDup.EmittedIncidents)
		}
		if resDup.Published.HoldLiveness.Incident == nil ||
			resDup.Published.HoldLiveness.Incident.EmissionCount != 1 ||
			resDup.Published.HoldLiveness.Incident.Action != IncidentActionReuseExistingIncident ||
			resDup.Published.HoldLiveness.Incident.Status != CapabilityGraphIncidentStatusOpen {
			t.Fatalf("expected reused open incident with EmissionCount=1, got %+v", resDup.Published.HoldLiveness.Incident)
		}

		// Verify worker no-progress retry accounting is completely unchanged (neither consumed nor reset)!
		afterRetry, err := EvaluateWorkItemRetries(workerSnap, WorkItemRetryOptions{Now: &t2100})
		if err != nil || len(afterRetry.Decisions) != 1 {
			t.Fatalf("EvaluateWorkItemRetries after holds failed: %v", err)
		}
		if afterRetry.Decisions[0].ConsecutiveUnproductive != beforeRetry.Decisions[0].ConsecutiveUnproductive ||
			afterRetry.Decisions[0].Epoch != beforeRetry.Decisions[0].Epoch {
			t.Fatalf("discovery holds altered worker retry accounting: before=%+v after=%+v",
				beforeRetry.Decisions[0], afterRetry.Decisions[0])
		}

		// Step 6 (t0 + 3600s): partial recovery (page 2 succeeds, but #901 still missing / stale).
		// Incident MUST stay open until fresh proved recovery!
		t3600 := clk.Advance(1500 * time.Second)
		planRec1, err := PlanCapabilityGraphRefresh(state, t3600)
		if err != nil {
			t.Fatalf("planRec1: %v", err)
		}
		var respsRec1 []CapabilityGraphSourceResponse
		for _, req := range planRec1.Requests {
			if req.Kind == CapabilityGraphRequestRootPage {
				respsRec1 = append(respsRec1, CapabilityGraphSourceResponse{
					Request:     req,
					StatusCode:  200,
					ETag:        `"p2-fresh"`,
					ObservedAt:  &t3600,
					HasNextPage: false,
					RootIssues:  []CapabilityGraphRepoIssueRef{p779},
				})
			} else {
				respsRec1 = append(respsRec1, CapabilityGraphSourceResponse{
					Request:          req,
					StatusCode:       200,
					ETag:             `"iss-779-fresh"`,
					ObservedAt:       &t3600,
					DeclaredChildren: []CapabilityGraphChildTarget{{Ref: child901, SliceKey: "cap-779:s1"}},
					Issue:            &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: req.Issue, State: "open"}},
				})
			}
		}
		var resPartialRec CapabilityGraphPassResult
		state, resPartialRec, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:       t3600,
			Plan:      &planRec1,
			Responses: respsRec1,
		})
		if err != nil {
			t.Fatalf("apply partial recovery: %v", err)
		}
		if len(resPartialRec.ResolvedIncidents) != 0 {
			t.Fatalf("incident MUST NOT resolve before fresh proved recovery, got %+v", resPartialRec.ResolvedIncidents)
		}
		if resPartialRec.Published.HoldLiveness.Incident == nil ||
			resPartialRec.Published.HoldLiveness.Incident.Status != CapabilityGraphIncidentStatusOpen {
			t.Fatalf("expected incident to remain open during partial recovery, got %+v", resPartialRec.Published.HoldLiveness.Incident)
		}

		// Step 7: finish fresh root page 1 + fresh #779 + fresh child #901 -> fresh proved recovery resolves incident!
		var resolvedIncident *CapabilityGraphEscalationIncident
		for pass := 0; pass < 6; pass++ {
			tNow := clk.Advance(time.Second)
			planFinish, err := PlanCapabilityGraphRefresh(state, tNow)
			if err != nil {
				t.Fatalf("recovery pass %d plan: %v", pass, err)
			}
			if planFinish.Coalesced {
				break
			}
			var resps []CapabilityGraphSourceResponse
			for _, req := range planFinish.Requests {
				switch req.Kind {
				case CapabilityGraphRequestRootPage:
					resps = append(resps, CapabilityGraphSourceResponse{
						Request:     req,
						StatusCode:  200,
						ETag:        `"root-fresh"`,
						ObservedAt:  &tNow,
						HasNextPage: false,
						RootIssues:  []CapabilityGraphRepoIssueRef{p779},
					})
				case CapabilityGraphRequestIssue:
					r := CapabilityGraphSourceResponse{
						Request:    req,
						StatusCode: 200,
						ETag:       `"iss-fresh"`,
						ObservedAt: &tNow,
						Issue:      &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: req.Issue, State: "open"}},
					}
					if req.Issue == 779 {
						r.DeclaredChildren = []CapabilityGraphChildTarget{{Ref: child901, SliceKey: "cap-779:s1"}}
					}
					resps = append(resps, r)
				}
			}
			var resFinish CapabilityGraphPassResult
			state, resFinish, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
				Now:       tNow,
				Plan:      &planFinish,
				Responses: resps,
			})
			if err != nil {
				t.Fatalf("recovery pass %d apply: %v", pass, err)
			}
			if len(resFinish.ResolvedIncidents) > 0 {
				cp := resFinish.ResolvedIncidents[0]
				resolvedIncident = &cp
			}
			if resFinish.Published.Generation.Completeness.Status == CapabilityGraphCompletenessComplete {
				break
			}
		}

		if state.PublishedGeneration.Generation.Completeness.Status != CapabilityGraphCompletenessComplete {
			t.Fatalf("expected complete after fresh recovery, got %q (gaps=%+v)",
				state.PublishedGeneration.Generation.Completeness.Status, state.PublishedGeneration.Generation.Completeness.Gaps)
		}
		if resolvedIncident == nil {
			t.Fatalf("expected open escalation incident to resolve on fresh proved recovery")
		}
		if resolvedIncident.Status != CapabilityGraphIncidentStatusResolved ||
			resolvedIncident.BlockerStatus != WorkItemBlockerStatusResolved ||
			resolvedIncident.Action != CapabilityGraphIncidentActionResolve ||
			resolvedIncident.ResolvedAt == nil {
			t.Fatalf("unexpected resolved incident payload: %+v", *resolvedIncident)
		}
		if state.HoldState.FirstGapAt != nil || state.HoldState.ConsecutiveExemptHolds != 0 || state.HoldState.TotalExemptHoldsInEpoch != 0 {
			t.Fatalf("expected hold state reset after fresh recovery, got %+v", state.HoldState)
		}
		if state.HoldState.HoldEpoch != 1 {
			t.Fatalf("expected HoldEpoch incremented to 1 after recovery, got %d", state.HoldState.HoldEpoch)
		}
	})

	t.Run("PerParentIsolatedHoldCeilingEscalationAndRecovery", func(t *testing.T) {
		clk := &fakeRefreshClock{now: time.Date(2026, 12, 27, 18, 0, 0, 0, time.UTC)}
		t0 := clk.Now()
		policy := DefaultCapabilityGraphPolicy(repo)
		policy.MaxRequestsPerPass = 10
		policy.FreshnessTTLSeconds = 3600
		policy.FullReconcileIntervalSeconds = 3600
		policy.MaxHoldSeconds = 3600

		state, err := NewCapabilityGraphRefreshState(project, []string{repo}, policy)
		if err != nil {
			t.Fatalf("NewCapabilityGraphRefreshState: %v", err)
		}

		p779 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 779}
		p782 := CapabilityGraphRepoIssueRef{Repository: repo, Number: 782}
		missingChild := CapabilityGraphRepoIssueRef{Repository: repo, Number: 1099}
		gates := CapabilityGraphGlobalGates{
			ProjectControlProved: true,
			P0CoverageProved:     true,
			ActiveJobsProved:     true,
			CapacityProved:       true,
		}

		// Complete root + both parents, with #779 declaring missing child #1099.
		plan1, _ := PlanCapabilityGraphRefresh(state, t0)
		state, _, _ = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  t0,
			Plan: &plan1,
			Responses: []CapabilityGraphSourceResponse{{
				Request:     plan1.Requests[0],
				StatusCode:  200,
				ObservedAt:  &t0,
				HasNextPage: false,
				RootIssues:  []CapabilityGraphRepoIssueRef{p779, p782},
			}},
		})
		plan2, _ := PlanCapabilityGraphRefresh(state, t0)
		var resps2 []CapabilityGraphSourceResponse
		for _, req := range plan2.Requests {
			r := CapabilityGraphSourceResponse{
				Request:    req,
				StatusCode: 200,
				ObservedAt: &t0,
				Issue:      &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: req.Issue, State: "open"}},
			}
			if req.Issue == 779 {
				r.DeclaredChildren = []CapabilityGraphChildTarget{{Ref: missingChild, SliceKey: "cap-779:s10"}}
			}
			resps2 = append(resps2, r)
		}
		state, _, _ = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{Now: t0, Plan: &plan2, Responses: resps2})
		plan3, _ := PlanCapabilityGraphRefresh(state, t0)
		state, _, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:  t0,
			Plan: &plan3,
			Responses: []CapabilityGraphSourceResponse{{
				Request:    plan3.Requests[0],
				StatusCode: 404,
				NotFound:   true,
			}},
			GlobalGates: &gates,
		})
		if err != nil {
			t.Fatalf("apply missing child: %v", err)
		}

		// Advance to MaxHoldSeconds (3600s) -> parent-scoped non-P0 incident emitted for #779, #782 still released!
		tCeil := clk.Advance(3600 * time.Second)
		var resCeil CapabilityGraphPassResult
		state, resCeil, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now:         tCeil,
			GlobalGates: &gates,
		})
		if err != nil {
			t.Fatalf("apply parent hold ceiling: %v", err)
		}
		if len(resCeil.EmittedIncidents) != 1 {
			t.Fatalf("expected 1 parent-scoped escalation incident, got %+v", resCeil.EmittedIncidents)
		}
		pInc := resCeil.EmittedIncidents[0]
		if pInc.Scope != "parent" || pInc.Issue != 779 || pInc.Priority == "priority:p0" {
			t.Fatalf("expected non-P0 parent-scoped incident for #779, got %+v", pInc)
		}
		if resCeil.Published.GateDecision == nil || len(resCeil.Published.GateDecision.ReleasedParents) != 1 || resCeil.Published.GateDecision.ReleasedParents[0] != p782 {
			t.Fatalf("expected #782 to remain released while #779 escalates, got %+v", resCeil.Published.GateDecision)
		}

		// Recover child #1099 with fresh proof -> parent incident resolves!
		var resRec CapabilityGraphPassResult
		state, resRec, err = ApplyCapabilityGraphPass(state, CapabilityGraphPassInput{
			Now: tCeil,
			Responses: []CapabilityGraphSourceResponse{{
				Request: CapabilityGraphSourceRequest{
					ContinuationID: issueContinuationID(missingChild),
					Kind:           CapabilityGraphRequestIssue,
					Repository:     repo,
					Issue:          1099,
					Role:           CapabilityGraphTargetRoleChild,
					ParentRef:      &p779,
					SliceKey:       "cap-779:s10",
					Source:         issueSource(missingChild),
				},
				StatusCode: 200,
				ObservedAt: &tCeil,
				Issue:      &CapabilityGraphIssueObservation{Issue: Issue{Repository: repo, Number: 1099, State: "closed"}},
			}},
			GlobalGates: &gates,
		})
		if err != nil {
			t.Fatalf("apply parent recovery: %v", err)
		}
		if len(resRec.ResolvedIncidents) != 1 || resRec.ResolvedIncidents[0].Issue != 779 {
			t.Fatalf("expected parent #779 incident to resolve on fresh proof, got %+v", resRec.ResolvedIncidents)
		}
	})
}

func timePtr(t time.Time) *time.Time {
	u := t.UTC()
	return &u
}
