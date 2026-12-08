package githttp

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"testing"
)

func TestPRReactionsHydrationAndCapabilityAllProvidersNormalRoute(t *testing.T) {
	t.Run("github", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/user":
				io.WriteString(w, `{"id":101,"login":"alice"}`)
			case "/repos/acme/project/pulls/12":
				io.WriteString(w, `{"number":12,"title":"GH Rx","state":"open","body":"b","user":{"id":101,"login":"alice"},"head":{"ref":"f","sha":"s1"},"base":{"ref":"main"},"html_url":"https://gh.invalid/12"}`)
			case "/repos/acme/project/issues/12/comments":
				io.WriteString(w, `[{"id":501,"body":"nice","user":{"id":101,"login":"alice"},"reactions":{"+1":2,"rocket":1}}]`)
			case "/repos/acme/project/issues/comments/501/reactions":
				io.WriteString(w, `[{"id":1,"content":"+1","user":{"id":101,"login":"alice"}},{"id":2,"content":"+1","user":{"id":202,"login":"bob"}},{"id":3,"content":"rocket","user":{"id":202,"login":"bob"}}]`)
			case "/repos/acme/project/pulls/12/comments", "/repos/acme/project/pulls/12/reviews":
				io.WriteString(w, `[]`)
			case "/repos/acme/project/commits/s1/check-runs":
				io.WriteString(w, `{"check_runs":[]}`)
			case "/repos/acme/project/commits/s1/status":
				io.WriteString(w, `{"statuses":[]}`)
			default:
				t.Errorf("unexpected GH path: %s", r.URL.Path)
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"GH","username":"alice","token":"tok-186-gh"}`, "")
		repo := register(t, f)
		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/12", "", "")
		var d gitservice.PrDetail
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
			t.Fatalf("GET GH PR failed: %d %s", resp.Code, resp.Body.String())
		}
		if d.ReactionsSupported == nil || !*d.ReactionsSupported || len(d.Comments) != 1 || d.Comments[0].CanReact == nil || !*d.Comments[0].CanReact {
			t.Fatalf("expected GH reactions_supported=true & can_react=true: %+v", d)
		}
		if len(d.Comments[0].Reactions) != 2 || d.Comments[0].Reactions[0].Key != "thumbs_up" || d.Comments[0].Reactions[0].Count != 2 || !d.Comments[0].Reactions[0].Me || d.Comments[0].Reactions[1].Me {
			t.Fatalf("unexpected GH hydrated reactions: %+v", d.Comments[0].Reactions)
		}
	})

	t.Run("gitlab", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.EscapedPath() {
			case "/api/v4/user":
				io.WriteString(w, `{"id":42,"username":"alice"}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/3":
				io.WriteString(w, `{"iid":3,"title":"GL Rx","state":"opened","description":"b","author":{"id":42,"name":"Alice"},"source_branch":"f","target_branch":"main","web_url":"https://gl.invalid/3","sha":"s1"}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/3/discussions":
				io.WriteString(w, `[{"id":"disc3","notes":[{"id":301,"body":"note","author":{"id":42,"name":"Alice"}}]}]`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/3/notes/301/award_emoji":
				io.WriteString(w, `[{"id":9,"name":"tada","user":{"id":42}}]`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/3/approvals":
				io.WriteString(w, `{"approved_by":[]}`)
			case "/api/v4/projects/acme%2Fglapp/merge_requests/3/pipelines":
				io.WriteString(w, `[]`)
			default:
				t.Errorf("unexpected GL path: %s", r.URL.EscapedPath())
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		baseURL := server.URL
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewGitlab(token, &baseURL, gitservice.ProviderHTTPOptions{Client: server.Client(), Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://gitlab.com/acme/glapp.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"gitlab","label":"GL","username":"alice","token":"tok-186-gl"}`, "")
		repo := register(t, f)
		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/3", "", "")
		var d gitservice.PrDetail
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
			t.Fatalf("GET GL PR failed: %d %s", resp.Code, resp.Body.String())
		}
		if d.ReactionsSupported == nil || !*d.ReactionsSupported || len(d.Comments) != 1 || len(d.Comments[0].Reactions) != 1 || d.Comments[0].Reactions[0].Key != "hooray" || !d.Comments[0].Reactions[0].Me {
			t.Fatalf("unexpected GL hydrated reactions: %+v", d)
		}
	})

	t.Run("bitbucket", func(t *testing.T) {
		f := fixtureHTTP(t)
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/2.0/user":
				io.WriteString(w, `{"uuid":"{u1}"}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/4":
				io.WriteString(w, `{"id":4,"title":"BB No Rx","state":"OPEN","description":"b","author":{"uuid":"{u1}","display_name":"Alice"},"source":{"branch":{"name":"f"}},"destination":{"branch":{"name":"main"}},"participants":[]}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/4/comments":
				io.WriteString(w, `{"values":[{"id":401,"content":{"raw":"hi"},"user":{"uuid":"{u1}","display_name":"Alice"}}]}`)
			case "/2.0/repositories/acme/bbapp/pullrequests/4/statuses":
				io.WriteString(w, `{"values":[]}`)
			default:
				w.WriteHeader(404)
			}
		}))
		defer server.Close()
		f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
			return gitservice.NewBitbucket(a.Username, token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}, Cache: gitservice.NewProviderPageCache()}), nil
		}
		fixtureGit(t, f.root, "remote", "add", "origin", "https://bitbucket.org/acme/bbapp.git")
		request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"bitbucket","label":"BB","username":"alice","token":"tok-186-bb"}`, "")
		repo := register(t, f)
		resp := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs/4", "", "")
		var d gitservice.PrDetail
		if resp.Code != 200 || json.Unmarshal(resp.Body.Bytes(), &d) != nil {
			t.Fatalf("GET BB PR failed: %d %s", resp.Code, resp.Body.String())
		}
		if d.ReactionsSupported == nil || *d.ReactionsSupported || len(d.Comments) != 1 || d.Comments[0].CanReact == nil || *d.Comments[0].CanReact {
			t.Fatalf("expected BB reactions_supported=false & can_react=false: %+v", d)
		}
	})
}
