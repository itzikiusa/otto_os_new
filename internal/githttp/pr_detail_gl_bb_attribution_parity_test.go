package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"sync/atomic"
	"testing"
)

func TestPRDetailGitLabAndBitbucketAttributionParityNormalRoute(t *testing.T) {
	t.Run("gitlab", func(t *testing.T) {
		f := fixtureHTTP(t)
		var userFetches atomic.Int32
		cache := gitservice.NewProviderPageCache()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.EscapedPath() {
			case "/api/v4/user":
				userFetches.Add(1)
				io.WriteString(w, `{"id":42,"username":"alice_login","name":"Alice Display"}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests":
				io.WriteString(w, `[{"iid":14,"title":"GL Attribution","state":"opened","author":{"id":42,"username":"alice_login","name":"Alice Display"},"source_branch":"feat/gl","target_branch":"main","web_url":"https://gitlab.example/acme/glapp/-/merge_requests/14","sha":"glsha1","reviewers":[{"id":42,"username":"alice_login","name":"Alice Display"},{"id":99,"username":"bob_login","name":"Bob Display"}]}]`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/14":
				io.WriteString(w, `{"iid":14,"title":"GL Attribution","state":"opened","description":"GL body","author":{"id":42,"username":"alice_login","name":"Alice Display"},"source_branch":"feat/gl","target_branch":"main","web_url":"https://gitlab.example/acme/glapp/-/merge_requests/14","sha":"glsha1","merge_status":"can_be_merged","reviewers":[{"id":42,"username":"alice_login","name":"Alice Display"},{"id":99,"username":"bob_login","name":"Bob Display"}]}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/14/discussions":
				io.WriteString(w, `[{"id":"disc-1","notes":[{"id":101,"body":"Alice head","author":{"id":42,"name":"Alice Display"},"resolvable":true,"resolved":false},{"id":102,"body":"Bob reply","author":{"id":99,"name":"Bob Display"}},{"id":103,"body":"Alice reply","author":{"id":42,"name":"Alice Display"}}]}]`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/14/approvals":
				io.WriteString(w, `{"approved_by":[{"user":{"id":99,"username":"bob_login","name":"Bob Display"}}]}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/14/pipelines":
				io.WriteString(w, `[]`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/14/notes/101/award_emoji",
				"/api/v4/projects/acme%2Fglapp/merge_requests/14/notes/102/award_emoji",
				"/api/v4/projects/acme%2Fglapp/merge_requests/14/notes/103/award_emoji":
				io.WriteString(w, `[]`)
			default:
				t.Errorf("unexpected gitlab request: %s %s", r.Method, r.URL.EscapedPath())
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		baseURL := server.URL
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGitlab(token, &baseURL, gitservice.ProviderHTTPOptions{Client: server.Client(), Cache: cache}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://gitlab.com/acme/glapp.git")
		if acct := request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"gitlab","label":"GL","username":"alice_login","token":"tok-gl-attr"}`, ""); acct.Code != 200 {
			t.Fatalf("create gitlab account: %d %s", acct.Code, acct.Body.String())
		}
		repo := register(t, f)

		listResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
		var list gitservice.PrListResponse
		if listResp.Code != 200 || json.Unmarshal(listResp.Body.Bytes(), &list) != nil || len(list.Items) != 1 {
			t.Fatalf("GET GitLab PR list failed: code=%d body=%s", listResp.Code, listResp.Body.String())
		}
		if !list.Items[0].IsMine || !list.Items[0].AsksMe {
			t.Fatalf("expected GitLab summary is_mine=true asks_me=true, got %+v", list.Items[0])
		}

		detResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/14", "", "")
		var d gitservice.PrDetail
		if detResp.Code != 200 || json.Unmarshal(detResp.Body.Bytes(), &d) != nil {
			t.Fatalf("GET GitLab PR detail failed: code=%d body=%s", detResp.Code, detResp.Body.String())
		}
		if !d.IsMine || !d.AsksMe {
			t.Fatalf("expected GitLab detail is_mine=true asks_me=true, got %+v", d.PrSummary)
		}
		if len(d.Comments) != 1 || !d.Comments[0].CanEdit || len(d.Comments[0].Replies) != 2 || d.Comments[0].Replies[0].CanEdit || !d.Comments[0].Replies[1].CanEdit {
			t.Fatalf("expected GitLab own comments can_edit=true and Bob reply can_edit=false, got %+v", d.Comments)
		}
		if len(d.Reviewers) != 2 || d.Reviewers[0].IsMe || !d.Reviewers[1].IsMe {
			t.Fatalf("expected GitLab Bob is_me=false and Alice pending is_me=true, got %+v", d.Reviewers)
		}
		if userFetches.Load() != 1 {
			t.Fatalf("expected cached /api/v4/user fetch count 1 across list+detail, got %d", userFetches.Load())
		}
	})

	t.Run("bitbucket", func(t *testing.T) {
		f := fixtureHTTP(t)
		var userFetches atomic.Int32
		cache := gitservice.NewProviderPageCache()
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/2.0/user":
				userFetches.Add(1)
				io.WriteString(w, `{"uuid":"{1111-alice}","account_id":"acct-alice-1","display_name":"Alice Display"}`)
			case "/2.0/repositories/acme/bbapp/pullrequests":
				io.WriteString(w, `{"values":[`+
					`{"id":22,"title":"BB Pending Review","state":"OPEN","author":{"uuid":"{1111-alice}","account_id":"acct-alice-1","display_name":"Alice Display"},"source":{"branch":{"name":"feat/bb"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":false,"state":null,"user":{"uuid":"{1111-alice}","account_id":"acct-alice-1","display_name":"Alice Display"}}]},`+
					`{"id":23,"title":"BB Already Approved","state":"OPEN","author":{"uuid":"{2222-bob}","account_id":"acct-bob-2","display_name":"Bob Display"},"source":{"branch":{"name":"feat/bb2"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":true,"state":"approved","user":{"uuid":"{1111-alice}","account_id":"acct-alice-1","display_name":"Alice Display"}}]}]}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/22":
				io.WriteString(w, `{"id":22,"title":"BB Pending Review","state":"OPEN","description":"BB body","author":{"uuid":"{1111-alice}","account_id":"acct-alice-1","display_name":"Alice Display"},"source":{"branch":{"name":"feat/bb"}},"destination":{"branch":{"name":"main"}},"participants":[{"role":"REVIEWER","approved":false,"state":null,"user":{"uuid":"{1111-alice}","account_id":"acct-alice-1","display_name":"Alice Display"}},{"role":"REVIEWER","approved":false,"state":"changes_requested","user":{"uuid":"{2222-bob}","account_id":"acct-bob-2","display_name":"Bob Display"}}]}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/22/comments":
				io.WriteString(w, `{"values":[{"id":301,"content":{"raw":"Alice top"},"user":{"uuid":"{1111-alice}","display_name":"Alice Display"}},{"id":302,"parent":{"id":301},"content":{"raw":"Bob reply"},"user":{"uuid":"{2222-bob}","display_name":"Bob Display"}},{"id":303,"parent":{"id":301},"content":{"raw":"Alice reply"},"user":{"account_id":"acct-alice-1","display_name":"Alice Display"}}]}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/22/statuses":
				io.WriteString(w, `{"values":[]}`)
			case "/2.0/repositories/acme/bbapp/branch-restrictions",
				"/2.0/repositories/acme/bbapp/pullrequests/22/tasks":
				w.WriteHeader(404)
			default:
				t.Errorf("unexpected bitbucket path: %s", r.URL.Path)
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewBitbucket(a.Username, token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: cache}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://bitbucket.org/acme/bbapp.git")
		if acct := request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"bitbucket","label":"BB","username":"alice_bb","token":"tok-bb-attr"}`, ""); acct.Code != 200 {
			t.Fatalf("create bitbucket account: %d %s", acct.Code, acct.Body.String())
		}
		repo := register(t, f)

		listResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=open", "", "")
		var list gitservice.PrListResponse
		if listResp.Code != 200 || json.Unmarshal(listResp.Body.Bytes(), &list) != nil || len(list.Items) != 2 {
			t.Fatalf("GET Bitbucket PR list failed: code=%d body=%s", listResp.Code, listResp.Body.String())
		}
		if !list.Items[0].IsMine || !list.Items[0].AsksMe {
			t.Fatalf("expected BB #22 is_mine=true asks_me=true, got %+v", list.Items[0])
		}
		if list.Items[1].IsMine || list.Items[1].AsksMe {
			t.Fatalf("expected BB #23 (already approved by me) is_mine=false asks_me=false, got %+v", list.Items[1])
		}

		detResp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/22", "", "")
		var d gitservice.PrDetail
		if detResp.Code != 200 || json.Unmarshal(detResp.Body.Bytes(), &d) != nil {
			t.Fatalf("GET Bitbucket PR detail failed: code=%d body=%s", detResp.Code, detResp.Body.String())
		}
		if !d.IsMine || !d.AsksMe {
			t.Fatalf("expected BB detail is_mine=true asks_me=true, got %+v", d.PrSummary)
		}
		if len(d.Comments) != 1 || !d.Comments[0].CanEdit || len(d.Comments[0].Replies) != 2 || d.Comments[0].Replies[0].CanEdit || !d.Comments[0].Replies[1].CanEdit {
			t.Fatalf("expected BB own top+reply can_edit=true and Bob reply can_edit=false, got %+v", d.Comments)
		}
		if len(d.Reviewers) != 2 || !d.Reviewers[0].IsMe || d.Reviewers[1].IsMe || !d.Reviewers[1].ChangesRequested {
			t.Fatalf("expected BB Alice reviewer is_me=true and Bob changes_requested=true is_me=false, got %+v", d.Reviewers)
		}
		if userFetches.Load() != 1 {
			t.Fatalf("expected cached /2.0/user fetch count 1 across list+detail, got %d", userFetches.Load())
		}
	})
}
