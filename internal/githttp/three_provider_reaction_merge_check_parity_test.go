package githttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"strings"
	"testing"
)

type roleScopedPolicy struct {
	Policy
	otherID        string
	ownerViewerNow *bool
	ownerID        string
}

func (p roleScopedPolicy) Workspace(ctx context.Context, a auth.Context, ws string, role auth.Role) error {
	if a.EffectiveUser.ID == p.otherID || (p.ownerViewerNow != nil && *p.ownerViewerNow && a.EffectiveUser.ID == p.ownerID) {
		if role == auth.Viewer {
			return nil
		}
		return forbidden("viewer cannot edit")
	}
	return p.Policy.Workspace(ctx, a, ws, role)
}

func TestThreeProviderReactionAndMergeCheckParityWithStableOwnerScope(t *testing.T) {
	t.Run("github-editor-vs-viewer-and-owner-scope", func(t *testing.T) {
		f := fixtureHTTP(t)
		ownerViewer := false
		f.handler.o.Policy = roleScopedPolicy{Policy: f.handler.o.Policy, otherID: f.other.ID, ownerID: f.owner.ID, ownerViewerNow: &ownerViewer}

		var reactionCalls int
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && r.URL.Path == "/user":
				io.WriteString(w, `{"id":1,"login":"alice"}`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/pulls/11":
				io.WriteString(w, `{"number":11,"title":"GH PR","state":"open","mergeable":false,"mergeable_state":"blocked","user":{"id":1,"login":"alice"},"head":{"ref":"f","sha":"head11"},"base":{"ref":"main"}}`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/issues/11/comments":
				io.WriteString(w, `[{"id":101,"body":"hi","user":{"id":1,"login":"alice"},"created_at":"2026-01-01T00:00:00Z","reactions":{"+1":1}}]`)
			case r.URL.Path == "/repos/acme/app/pulls/11/comments", r.URL.Path == "/repos/acme/app/pulls/11/reviews":
				io.WriteString(w, `[]`)
			case r.Method == "POST" && r.URL.Path == "/graphql":
				io.WriteString(w, `{"data":{"repository":{"pullRequest":{"reviewThreads":{"nodes":[]}}}}}`)
			case r.URL.Path == "/repos/acme/app/commits/head11/check-runs":
				io.WriteString(w, `{"total_count":0,"check_runs":[]}`)
			case r.URL.Path == "/repos/acme/app/commits/head11/status":
				io.WriteString(w, `{"state":"success","statuses":[]}`)
			case r.Method == "POST" && r.URL.Path == "/repos/acme/app/issues/comments/101/reactions":
				reactionCalls++
				io.WriteString(w, `{"id":501,"content":"+1"}`)
			case r.Method == "GET" && r.URL.Path == "/repos/acme/app/issues/comments/101/reactions":
				io.WriteString(w, `[{"id":501,"content":"+1","user":{"id":1,"login":"alice"}}]`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/app.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"t"}`, "")
		repo := register(t, f)

		editorPR := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/11", "", "")
		if editorPR.Code != 200 {
			t.Fatalf("editor GET PR failed: %d %s", editorPR.Code, editorPR.Body.String())
		}
		var detail gitservice.PrDetail
		if err := json.Unmarshal(editorPR.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		if len(detail.Comments) != 1 || detail.Comments[0].CanReact == nil || !*detail.Comments[0].CanReact {
			t.Fatalf("expected editor can_react=true, got %+v", detail.Comments)
		}
		if len(detail.MergeChecks) == 0 {
			t.Fatalf("expected github merge_checks populated, got %+v", detail.MergeChecks)
		}

		// Non-owner workspace Viewer must never read or write through another user's linked PAT.
		nonOwnerPR := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/11", "", "other")
		if nonOwnerPR.Code != 403 || !strings.Contains(nonOwnerPR.Body.String(), "not the account owner") {
			t.Fatalf("expected non-owner GET PR 403 account-owner refusal, got %d %s", nonOwnerPR.Code, nonOwnerPR.Body.String())
		}

		// Workspace Viewer who owns the linked account can read PR detail with can_react=false
		// and is refused 403 on reaction writes without hitting the provider.
		ownerViewer = true
		viewerPR := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/11", "", "")
		if viewerPR.Code != 200 {
			t.Fatalf("viewer GET PR failed: %d %s", viewerPR.Code, viewerPR.Body.String())
		}
		var viewerDetail gitservice.PrDetail
		if err := json.Unmarshal(viewerPR.Body.Bytes(), &viewerDetail); err != nil {
			t.Fatal(err)
		}
		if len(viewerDetail.Comments) != 1 || viewerDetail.Comments[0].CanReact == nil || *viewerDetail.Comments[0].CanReact {
			t.Fatalf("expected viewer can_react=false, got %+v", viewerDetail.Comments)
		}

		beforeCalls := reactionCalls
		viewerWrite := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/11/comments/101/reactions/thumbs_up", "", "")
		if viewerWrite.Code != 403 || reactionCalls != beforeCalls {
			t.Fatalf("expected viewer reaction write 403 without provider call, got code=%d calls=%d", viewerWrite.Code, reactionCalls)
		}
	})

	t.Run("gitlab-reactions-and-merge-checks", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && r.URL.EscapedPath() == "/api/v4/user":
				io.WriteString(w, `{"id":7,"username":"gl-alice"}`)
			case r.Method == "GET" && r.URL.EscapedPath() == "/api/v4/projects/acme%2Fapp/merge_requests/4":
				io.WriteString(w, `{"iid":4,"title":"GL MR","state":"opened","detailed_merge_status":"not_approved","has_conflicts":false,"blocking_discussions_resolved":false,"draft":false,"author":{"id":7,"username":"gl-alice"},"source_branch":"f","target_branch":"main","sha":"head4"}`)
			case r.Method == "GET" && r.URL.EscapedPath() == "/api/v4/projects/acme%2Fapp/merge_requests/4/discussions":
				io.WriteString(w, `[{"id":"disc1","notes":[{"id":401,"body":"note","system":false,"resolvable":true,"author":{"id":7,"username":"gl-alice"},"created_at":"2026-01-01T00:00:00Z"}]}]`)
			case r.Method == "GET" && r.URL.EscapedPath() == "/api/v4/projects/acme%2Fapp/merge_requests/4/notes/401/award_emoji":
				io.WriteString(w, `[{"id":901,"name":"thumbsup","user":{"id":7,"username":"gl-alice"}}]`)
			case r.Method == "GET" && r.URL.EscapedPath() == "/api/v4/projects/acme%2Fapp/merge_requests/4/approvals":
				io.WriteString(w, `{"approved_by":[]}`)
			case r.Method == "GET" && r.URL.EscapedPath() == "/api/v4/projects/acme%2Fapp/merge_requests/4/pipelines":
				io.WriteString(w, `[]`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		base := server.URL
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGitlab(token, &base, gitservice.ProviderHTTPOptions{Client: server.Client(), Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://gitlab.com/acme/app.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"gitlab","label":"GL","username":"gl-alice","token":"t"}`, "")
		repo := register(t, f)

		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/4", "", "")
		if resp.Code != 200 {
			t.Fatalf("gitlab GET PR failed: %d %s", resp.Code, resp.Body.String())
		}
		var detail gitservice.PrDetail
		if err := json.Unmarshal(resp.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		if len(detail.Comments) != 1 || detail.Comments[0].CanReact == nil || !*detail.Comments[0].CanReact {
			t.Fatalf("expected gitlab can_react=true, got %+v", detail.Comments)
		}
		if len(detail.MergeChecks) == 0 {
			t.Fatalf("expected gitlab merge_checks populated, got %+v", detail.MergeChecks)
		}
	})

	t.Run("bitbucket-reactions-409-and-merge-checks", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch {
			case r.Method == "GET" && r.URL.Path == "/2.0/user":
				io.WriteString(w, `{"uuid":"{u1}","username":"bb-alice","display_name":"Alice"}`)
			case r.Method == "GET" && r.URL.Path == "/2.0/repositories/acme/app/pullrequests/9":
				io.WriteString(w, `{"id":9,"title":"BB PR","state":"OPEN","author":{"uuid":"{u1}","display_name":"Alice"},"source":{"branch":{"name":"f"},"commit":{"hash":"head9"}},"destination":{"branch":{"name":"main"}},"participants":[]}`)
			case r.Method == "GET" && r.URL.Path == "/2.0/repositories/acme/app/pullrequests/9/comments":
				io.WriteString(w, `{"values":[{"id":901,"content":{"raw":"bb comment"},"user":{"uuid":"{u1}","display_name":"Alice"},"created_on":"2026-01-01T00:00:00Z"}]}`)
			case r.Method == "GET" && r.URL.Path == "/2.0/repositories/acme/app/pullrequests/9/statuses":
				io.WriteString(w, `{"values":[]}`)
			case r.Method == "GET" && r.URL.Path == "/2.0/repositories/acme/app/pullrequests/9/tasks":
				io.WriteString(w, `{"values":[{"id":1,"state":"UNRESOLVED"}]}`)
			case r.Method == "GET" && r.URL.Path == "/2.0/repositories/acme/app/branch-restrictions":
				io.WriteString(w, `{"values":[{"kind":"require_tasks_to_be_completed","pattern":"main"}]}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewBitbucket(a.Username, token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://bitbucket.org/acme/app.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"bitbucket","label":"BB","username":"bb-alice","token":"t"}`, "")
		repo := register(t, f)

		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/9", "", "")
		if resp.Code != 200 {
			t.Fatalf("bitbucket GET PR failed: %d %s", resp.Code, resp.Body.String())
		}
		var detail gitservice.PrDetail
		if err := json.Unmarshal(resp.Body.Bytes(), &detail); err != nil {
			t.Fatal(err)
		}
		if len(detail.Comments) != 1 || detail.Comments[0].CanReact == nil || *detail.Comments[0].CanReact {
			t.Fatalf("expected bitbucket can_react=false, got %+v", detail.Comments)
		}
		if len(detail.MergeChecks) == 0 {
			t.Fatalf("expected bitbucket merge_checks populated, got %+v", detail.MergeChecks)
		}
		react := request(t, f, "PUT", "/api/v1/repos/"+repo.ID+"/prs/9/comments/901/reactions/thumbs_up", "", "")
		if react.Code != 409 {
			t.Fatalf("expected bitbucket reaction write 409 Conflict, got %d %s", react.Code, react.Body.String())
		}
	})
}
