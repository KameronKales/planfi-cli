package factorycontrol

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFetchSnapshotPaginatesAllOpenIssuesAndSkipsZeroComments(t *testing.T) {
	var commentCalls []string
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/owner/repo/actions/workflows":
			_, _ = w.Write([]byte(`{"workflows":[]}`))
		case "/repos/owner/repo/issues":
			state := r.URL.Query().Get("state")
			page := r.URL.Query().Get("page")
			if state == "open" && (page == "" || page == "1") {
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/owner/repo/issues?state=open&per_page=100&page=2>; rel="next", <%s/repos/owner/repo/issues?state=open&per_page=100&page=2>; rel="last"`, server.URL, server.URL))
				_, _ = w.Write([]byte(`[
					{"number":201,"title":"Open page 1","state":"open","author_association":"OWNER","user":{"login":"maintainer"},"comments":0,"labels":[{"name":"stage:ready"}]},
					{"number":202,"title":"Open PR skipped","state":"open","comments":0,"pull_request":{}}
				]`))
				return
			}
			if state == "open" && page == "2" {
				_, _ = w.Write([]byte(`[
					{"number":101,"title":"Open page 2 P0","state":"open","author_association":"NONE","user":{"login":"external-user"},"comments":1,"labels":[{"name":"stage:ready"}]}
				]`))
				return
			}
			if state == "closed" {
				_, _ = w.Write([]byte(`[
					{"number":101,"title":"Duplicate ignored","state":"closed","comments":0},
					{"number":99,"title":"Recently closed","state":"closed","comments":0,"labels":[{"name":"mix:feature"}]}
				]`))
				return
			}
			t.Errorf("unexpected issues query: %s", r.URL.RawQuery)
			_, _ = w.Write([]byte(`[]`))
		case "/repos/owner/repo/issues/101/comments":
			commentCalls = append(commentCalls, r.URL.Path)
			_, _ = w.Write([]byte(`[{"id":1,"body":"hello","user":{"login":"alice"}}]`))
		case "/repos/owner/repo/issues/201/comments":
			commentCalls = append(commentCalls, r.URL.Path)
			_, _ = w.Write([]byte(`[]`))
		case "/repos/owner/repo/issues/101/events", "/repos/owner/repo/issues/201/events":
			_, _ = w.Write([]byte(`[]`))
		case "/repos/owner/repo/pulls":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &GitHubClient{BaseURL: server.URL, HTTPClient: server.Client()}
	snap, err := client.FetchSnapshot(context.Background(), "owner/repo")
	if err != nil {
		t.Fatalf("FetchSnapshot failed: %v", err)
	}

	got := make(map[int]Issue, len(snap.Issues))
	for _, iss := range snap.Issues {
		got[iss.Number] = iss
	}
	if len(got) != 3 {
		b, _ := json.Marshal(snap.Issues)
		t.Fatalf("expected 3 issues (201, 101, 99), got %d: %s", len(got), string(b))
	}
	if got[101].State != "open" || len(got[101].Comments) != 1 || got[101].Author != "external-user" || got[101].AuthorAssociation != "NONE" {
		t.Fatalf("expected open issue #101 with 1 comment and author metadata from page 2, got %+v", got[101])
	}
	if got[201].State != "open" || len(got[201].Comments) != 0 || got[201].Author != "maintainer" || got[201].AuthorAssociation != "OWNER" {
		t.Fatalf("expected open issue #201 with 0 comments and OWNER metadata, got %+v", got[201])
	}
	if got[99].State != "closed" {
		t.Fatalf("expected closed issue #99, got %+v", got[99])
	}
	if len(commentCalls) != 1 || commentCalls[0] != "/repos/owner/repo/issues/101/comments" {
		t.Fatalf("expected comments fetched only for issue #101 (comments>0), got %v", commentCalls)
	}
}

func TestParseNextLink(t *testing.T) {
	hdr := `<https://api.github.com/repos/o/r/issues?page=2>; rel="next", <https://api.github.com/repos/o/r/issues?page=5>; rel="last"`
	if got := parseNextLink(hdr); got != "https://api.github.com/repos/o/r/issues?page=2" {
		t.Fatalf("unexpected next link: %q", got)
	}
	if got := parseNextLink(`<https://api.github.com/repos/o/r/issues?page=1>; rel="prev"`); got != "" {
		t.Fatalf("expected empty next link, got %q", got)
	}
}

func TestFetchRolloutSnapshotLoadsReviewCommentsPagesAndMissingPrereqs(t *testing.T) {
	root := makeStorageRoot(t, "022.sql", "023.sql")
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/owner/repo/actions/workflows":
			_, _ = w.Write([]byte(`{"workflows":[]}`))
		case "/repos/owner/repo/issues":
			state := r.URL.Query().Get("state")
			if state == "open" {
				_, _ = w.Write([]byte(`[
					{"number":301,"title":"Open review slice with occupied comment","state":"open","comments":1,"labels":[{"name":"stage:review"}]},
					{"number":302,"title":"Open review slice retargeted on comment page 2","state":"open","comments":101,"labels":[{"name":"stage:review"}]}
				]`))
				return
			}
			if state == "closed" {
				// Older closed prerequisite #813 is NOT in the 50-item recent window.
				_, _ = w.Write([]byte(`[
					{"number":1033,"title":"Recently closed prereq","state":"closed","comments":0}
				]`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case "/repos/owner/repo/issues/301/comments":
			_, _ = w.Write([]byte(`[
				{"id":1,"body":"<!-- planfi-migration-target: {\"file\":\"022.sql\"} -->","author_association":"OWNER","created_at":"2026-12-23T01:00:00Z","user":{"login":"maintainer"}}
			]`))
		case "/repos/owner/repo/issues/302/comments":
			page := r.URL.Query().Get("page")
			if page == "" || page == "1" {
				w.Header().Set("Link", fmt.Sprintf(`<%s/repos/owner/repo/issues/302/comments?per_page=100&page=2>; rel="next"`, server.URL))
				_, _ = w.Write([]byte(`[
					{"id":10,"body":"<!-- planfi-migration-target: {\"file\":\"022.sql\"} -->","author_association":"OWNER","created_at":"2026-12-23T01:00:00Z","user":{"login":"maintainer"}}
				]`))
				return
			}
			if page == "2" {
				_, _ = w.Write([]byte(`[
					{"id":11,"body":"Retargeting:\n<!-- planfi-migration-target: {\"file\":\"024.sql\"} -->","author_association":"OWNER","created_at":"2026-12-23T02:00:00Z","user":{"login":"maintainer"}}
				]`))
				return
			}
			_, _ = w.Write([]byte(`[]`))
		case "/repos/owner/repo/issues/813":
			_, _ = w.Write([]byte(`{"number":813,"title":"Older closed control-plane prerequisite","state":"closed","labels":[{"name":"mix:hygiene"}]}`))
		case "/repos/owner/repo/issues/9999":
			http.NotFound(w, r)
		case "/repos/owner/repo/issues/8888":
			// A PR number supplied as a prerequisite must not count as a closed issue.
			_, _ = w.Write([]byte(`{"number":8888,"title":"Closed PR not an issue","state":"closed","pull_request":{}}`))
		case "/repos/owner/repo/pulls":
			_, _ = w.Write([]byte(`[]`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	client := &GitHubClient{BaseURL: server.URL, HTTPClient: server.Client()}
	policy := RolloutPolicy{
		Phase0PrereqIssues: []int{813, 1033},
		Phase2PrereqIssues: []int{813, 1033},
		Attestations: RolloutAttestations{
			ControllerFlagsDeployed: true,
			ShadowSoakVerified:      true,
		},
	}

	snap, err := client.FetchRolloutSnapshot(context.Background(), "owner/repo", policy)
	if err != nil {
		t.Fatalf("FetchRolloutSnapshot failed: %v", err)
	}

	report, err := AuditArchitectureGateRollout(snap, RolloutAuditOptions{
		RootDir: root,
		Policy:  policy,
	})
	if err != nil {
		t.Fatalf("AuditArchitectureGateRollout failed: %v", err)
	}

	// #301 (stage:review, 1 OWNER comment declaring 022.sql) MUST produce a blocking conflict.
	// #302 (stage:review, page 1 declares 022.sql, page 2 retargets to 024.sql) MUST be clean.
	if report.Summary.BlockingConflictsCount != 1 {
		t.Fatalf("BlockingConflictsCount = %d, want 1 (conflicts=%+v)", report.Summary.BlockingConflictsCount, report.ConcreteConflicts)
	}
	if report.ConcreteConflicts[0].Issue != 301 || report.ConcreteConflicts[0].Code != RolloutConflictOccupiedMigration || !report.ConcreteConflicts[0].Blocking {
		t.Fatalf("unexpected conflict: %+v", report.ConcreteConflicts[0])
	}
	inFlightByNum := make(map[int]InFlightSliceEntry, len(report.InFlightWork))
	for _, s := range report.InFlightWork {
		inFlightByNum[s.Number] = s
	}
	if s301 := inFlightByNum[301]; s301.PreserveAllowed || s301.DeclaredMigration != 22 {
		t.Fatalf("#301 = %+v, want PreserveAllowed=false DeclaredMigration=22", s301)
	}
	if s302 := inFlightByNum[302]; !s302.PreserveAllowed || s302.DeclaredMigration != 24 {
		t.Fatalf("#302 = %+v, want PreserveAllowed=true DeclaredMigration=24 (page-2 retarget)", s302)
	}

	// Older closed prerequisite #813 was hydrated by number -> phase0_prereqs must be Ready=true.
	if !report.PhaseReadiness[0].Ready {
		t.Fatalf("phase0_prereqs should be ready after hydrating older closed #813, got %+v", report.PhaseReadiness[0])
	}

	// Missing (404) or PR-backed prerequisites must remain fail-closed blocked.
	missingPolicy := RolloutPolicy{
		Phase0PrereqIssues: []int{813, 9999, 8888},
		Attestations:       RolloutAttestations{ControllerFlagsDeployed: true},
	}
	snapMissing, err := client.FetchRolloutSnapshot(context.Background(), "owner/repo", missingPolicy)
	if err != nil {
		t.Fatalf("FetchRolloutSnapshot(missingPolicy) failed: %v", err)
	}
	repMissing, err := AuditArchitectureGateRollout(snapMissing, RolloutAuditOptions{
		RootDir: root,
		Policy:  missingPolicy,
	})
	if err != nil {
		t.Fatalf("AuditArchitectureGateRollout(missingPolicy) failed: %v", err)
	}
	if repMissing.PhaseReadiness[0].Ready {
		t.Fatalf("phase0_prereqs must stay blocked for 404 (#9999) and PR (#8888), got %+v", repMissing.PhaseReadiness[0])
	}
}
