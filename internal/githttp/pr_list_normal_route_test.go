package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"otto/internal/workspaces"
	"sync/atomic"
	"testing"
)

// TestRepoPRListNormalRoute verifies the ordinary selected-repository PR list
// route (GET /api/v1/repos/{id}/prs) over the shared Go/Wails authorized
// provider transport: workspace + owner authorization, response/order parity,
// merged/declined split, and fresh=true manual refresh cache invalidation.
func TestRepoPRListNormalRoute(t *testing.T) {
	var calls atomic.Int32
	var refreshSeq atomic.Int32
	cache := gitservice.NewProviderPageCache()

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-pr-tok" {
			t.Errorf("missing host credential on %s", r.URL.Path)
			w.WriteHeader(401)
			return
		}
		if r.Method == "GET" && r.URL.Path == "/user" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":1,"login":"alice"}`))
			return
		}
		calls.Add(1)
		if r.URL.Path != "/repos/acme/project/pulls" {
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Query().Get("state") {
		case "open":
			seq := refreshSeq.Add(1)
			title := "First open PR"
			if seq > 1 {
				title = "First open PR (refreshed)"
			}
			w.Header().Set("Link", `<https://api.github.com/repos/acme/project/pulls?state=open&page=2>; rel="next"`)
			_, _ = w.Write([]byte(`[
				{"number":12,"title":"` + title + `","state":"open","draft":false,"user":{"login":"alice"},"head":{"ref":"feat/a","sha":"aaaa1111"},"base":{"ref":"main"},"updated_at":"2026-10-02T10:00:00Z","html_url":"https://github.com/acme/project/pull/12","labels":[{"name":"parity"}]},
				{"number":9,"title":"Second open PR","state":"open","draft":true,"user":{"login":"bob"},"head":{"ref":"feat/b","sha":"bbbb2222"},"base":{"ref":"main"},"updated_at":"2026-10-01T10:00:00Z","html_url":"https://github.com/acme/project/pull/9","labels":[]}
			]`))
		case "closed":
			_, _ = w.Write([]byte(`[
				{"number":7,"title":"Merged PR","state":"closed","merged_at":"2026-10-01T12:00:00Z","user":{"login":"alice"},"head":{"ref":"feat/m","sha":"cccc3333"},"base":{"ref":"main"},"updated_at":"2026-10-01T12:00:00Z","html_url":"https://github.com/acme/project/pull/7","labels":[]},
				{"number":6,"title":"Declined PR","state":"closed","merged_at":null,"user":{"login":"alice"},"head":{"ref":"feat/d","sha":"dddd4444"},"base":{"ref":"main"},"updated_at":"2026-10-01T11:00:00Z","html_url":"https://github.com/acme/project/pull/6","labels":[]}
			]`))
		default:
			t.Errorf("unexpected state %q", r.URL.Query().Get("state"))
			w.WriteHeader(400)
		}
	}))
	defer server.Close()

	f := fixtureHTTP(t, func(o *Options) {
		o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{
				Client: &http.Client{Transport: providerTransport{server.URL}},
				Cache:  cache,
			}), nil
		}
	})

	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	acctResp := request(t, f, "POST", "/api/v1/git/accounts",
		`{"provider":"github","label":"Alice GH","username":"alice","token":"fixture-pr-tok"}`, "")
	if acctResp.Code != 200 {
		t.Fatalf("create account: %d %s", acctResp.Code, acctResp.Body.String())
	}
	repo := register(t, f)

	// 1) Workspace denial (non-member) emits 0 upstream calls.
	deniedWS := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&page=1&per_page=50", "", "other")
	if deniedWS.Code != 403 || calls.Load() != 0 {
		t.Fatalf("non-member workspace gate: code=%d calls=%d", deniedWS.Code, calls.Load())
	}

	// 2) Workspace Viewer who does not own the bound account is denied by S4 with 0 upstream calls.
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	deniedOwner := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&page=1&per_page=50", "", "other")
	if deniedOwner.Code != 403 || calls.Load() != 0 {
		t.Fatalf("foreign owner gate: code=%d calls=%d", deniedOwner.Code, calls.Load())
	}

	// 3) Ordinary selected-repo open PR list preserves exact forge order and response contract.
	openResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&page=1&per_page=50", "", "")
	if openResp.Code != 200 {
		t.Fatalf("open PR list: %d %s", openResp.Code, openResp.Body.String())
	}
	var page gitservice.PrListResponse
	if err := json.Unmarshal(openResp.Body.Bytes(), &page); err != nil {
		t.Fatal(err)
	}
	if !page.HasMore || page.Page != 1 || page.PerPage != 50 || len(page.Items) != 2 {
		t.Fatalf("unexpected page envelope: %+v", page)
	}
	if page.Items[0].Number != 12 || page.Items[0].Title != "First open PR" || page.Items[1].Number != 9 || page.Items[1].Draft == nil || !*page.Items[1].Draft {
		t.Fatalf("unexpected item order/fields: %+v", page.Items)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream fetch, got %d", calls.Load())
	}

	// 4) Warm repeat uses shared ProviderPageCache; fresh=true invalidates repo scope and refetches.
	warm := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&page=1&per_page=50", "", "")
	if warm.Code != 200 || calls.Load() != 1 {
		t.Fatalf("warm cache hit expected: code=%d calls=%d", warm.Code, calls.Load())
	}
	fresh := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open&page=1&per_page=50&fresh=true", "", "")
	if fresh.Code != 200 || calls.Load() != 2 {
		t.Fatalf("fresh=true refresh expected: code=%d calls=%d", fresh.Code, calls.Load())
	}
	var refreshed gitservice.PrListResponse
	if err := json.Unmarshal(fresh.Body.Bytes(), &refreshed); err != nil {
		t.Fatal(err)
	}
	if len(refreshed.Items) != 2 || refreshed.Items[0].Title != "First open PR (refreshed)" {
		t.Fatalf("fresh=true returned stale payload: %+v", refreshed.Items)
	}

	// 5) Merged vs declined filter preserves forge order and state classification.
	for _, tc := range []struct {
		state string
		want  uint64
	}{{"merged", 7}, {"declined", 6}} {
		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state="+tc.state+"&page=1&per_page=50", "", "")
		if resp.Code != 200 {
			t.Fatalf("state=%s: %d %s", tc.state, resp.Code, resp.Body.String())
		}
		var got gitservice.PrListResponse
		if err := json.Unmarshal(resp.Body.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		if len(got.Items) != 1 || got.Items[0].Number != tc.want || got.Items[0].State != tc.state {
			t.Fatalf("state=%s got %+v", tc.state, got.Items)
		}
	}
}
