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
