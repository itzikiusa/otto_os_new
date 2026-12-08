package githttp

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/gitservice"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"testing"
)

type providerTransport struct{ base string }

func (p providerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	n := r.Clone(r.Context())
	u := *r.URL
	endpoint := strings.TrimPrefix(p.base, "http://")
	u.Scheme = "http"
	u.Host = endpoint
	n.URL = &u
	return http.DefaultTransport.RoundTrip(n)
}
func TestProviderHTTPActualWireAndOwnership(t *testing.T) {
	f := fixtureHTTP(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("missing credential")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/repos/acme/project/pulls":
			if r.URL.Query().Get("per_page") != "100" {
				t.Error(r.URL.RawQuery)
			}
			w.Write([]byte(`[]`))
		case "/user":
			w.Write([]byte(`{"login":"fixture"}`))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	account := request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"Fixture","username":"fixture","token":"fixture-token"}`, "")
	if account.Code != 200 {
		t.Fatal(account.Body.String())
	}
	repo := register(t, f)
	list := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?per_page=1000", "", "")
	if list.Code != 200 || !strings.Contains(list.Body.String(), `"per_page":100`) {
		t.Fatalf("%d %s", list.Code, list.Body.String())
	}
	fresh, err := f.store.GetRepo(context.Background(), repo.ID)
	if err != nil || fresh.GitAccountID == nil {
		t.Fatalf("adoption %v %+v", err, fresh)
	}
	before := calls.Load()
	denied := request(t, f, "GET", "/api/v1/git/accounts/"+*fresh.GitAccountID+"/test", "", "other")
	if denied.Code != 405 || calls.Load() != before {
		t.Fatalf("wrong method %d", denied.Code)
	}
	denied = request(t, f, "POST", "/api/v1/git/accounts/"+*fresh.GitAccountID+"/test", "", "other")
	if denied.Code != 403 || calls.Load() != before {
		t.Fatalf("owner gate %d %s", denied.Code, denied.Body.String())
	}
	checked := request(t, f, "POST", "/api/v1/git/accounts/"+*fresh.GitAccountID+"/test", "", "")
	if checked.Code != 200 || !strings.Contains(checked.Body.String(), `"ok":true`) {
		t.Fatalf("test %d %s", checked.Code, checked.Body.String())
	}
	invalid := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs?state=oops", "", "")
	if invalid.Code != 400 {
		t.Fatalf("invalid %d", invalid.Code)
	}
}
func TestProviderPRDiffCacheAndProofFailClosed(t *testing.T) {
	f := fixtureHTTP(t)
	var diffs atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/project/pulls/7", "/repos/other/project/pulls/7":
			diffs.Add(1)
			w.Write([]byte("diff --git a/a.txt b/a.txt\n--- a/a.txt\n+++ b/a.txt\n@@ -1 +1 @@\n-old\n+new\n"))
		default:
			t.Errorf("unexpected network %s", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"Fixture","username":"fixture","token":"fixture-token"}`, "")
	repo := register(t, f)
	path := "/api/v1/repos/" + repo.ID + "/prs/7/diff?rev=one"
	first := request(t, f, "GET", path, "", "")
	if first.Code != 200 || first.Header().Get("x-otto-diff-cache") != "miss" {
		t.Fatalf("first %d %s", first.Code, first.Body.String())
	}
	second := request(t, f, "GET", path+"&summary=true", "", "")
	if second.Code != 200 || second.Header().Get("x-otto-diff-cache") != "hit" || strings.Contains(second.Body.String(), `"content":"new"`) {
		t.Fatalf("summary %d %s", second.Code, second.Body.String())
	}
	if diffs.Load() != 1 {
		t.Fatalf("fetches %d", diffs.Load())
	}
	proof := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/prs", `{"title":"x","description":"d","source_branch":"topic","target_branch":"main","proof_pack_id":"linked"}`, "")
	if proof.Code != 502 || diffs.Load() != 1 {
		t.Fatalf("proof %d %s", proof.Code, proof.Body.String())
	}
	fixtureGit(t, f.root, "remote", "set-url", "origin", "https://github.com/other/project.git")
	// Live origin change still rechecks account binding before memo lookup.
	third := request(t, f, "GET", path, "", "")
	if third.Code != 200 || third.Header().Get("x-otto-diff-cache") != "miss" || diffs.Load() != 2 {
		t.Fatalf("origin %d %s", third.Code, third.Body.String())
	}
}
func TestProviderWriteSurvivesRequestDisconnect(t *testing.T) {
	f := fixtureHTTP(t)
	started, release := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/reviews") {
			close(started)
			<-release
			w.Write([]byte(`{}`))
			return
		}
		w.WriteHeader(404)
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"Fixture","username":"fixture","token":"fixture-token"}`, "")
	repo := register(t, f)
	ctx, cancel := context.WithCancel(context.Background())
	r := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/prs/7/approve", nil).WithContext(ctx)
	w := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { f.handler.ServeHTTP(w, r); close(done) }()
	<-started
	cancel()
	close(release)
	<-done
	if w.Code != 204 {
		t.Fatalf("disconnect killed accepted write: %d %s", w.Code, w.Body.String())
	}
}
func TestCollaboratorsMemoStillChecksCredentialOwner(t *testing.T) {
	f := fixtureHTTP(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.Write([]byte(`[{"login":"alice","name":"Alice Example"},{"login":"bob","name":"Bob"}]`))
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"Fixture","username":"fixture","token":"fixture-token"}`, "")
	repo := register(t, f)
	for _, q := range []string{"a", "ALICE"} {
		got := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/collaborators?q="+q, "", "")
		if got.Code != 200 || !strings.Contains(got.Body.String(), "alice") {
			t.Fatalf("%d %s", got.Code, got.Body.String())
		}
	}
	if calls.Load() != 1 {
		t.Fatalf("typing refetched %d", calls.Load())
	}
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	denied := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/collaborators?q=alice", "", "other")
	if denied.Code != 403 || calls.Load() != 1 {
		t.Fatalf("memo bypassed owner gate: %d %s", denied.Code, denied.Body.String())
	}

}
func TestViewerAdoptionIsEphemeralAndProviderFailuresStayInline(t *testing.T) {
	f := fixtureHTTP(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/user" {
			w.WriteHeader(401)
			w.Write([]byte(`{"message":"bad credential"}`))
			return
		}
		w.Write([]byte(`[]`))
	}))
	defer server.Close()
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{Client: &http.Client{Transport: providerTransport{server.URL}}}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	repo := register(t, f)
	if err := f.handler.o.Workspaces.SetMember(context.Background(), f.workspace, f.other.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	created := request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"Fixture","username":"viewer","token":"fixture-token"}`, "other")
	if created.Code != 200 {
		t.Fatal(created.Body.String())
	}
	result := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/prs", "", "other")
	if result.Code != 200 {
		t.Fatalf("viewer own %d %s", result.Code, result.Body.String())
	}
	fresh, err := f.store.GetRepo(context.Background(), repo.ID)
	if err != nil || fresh.GitAccountID != nil {
		t.Fatalf("viewer persisted binding %+v %v", fresh, err)
	}
	tested := request(t, f, "POST", "/api/v1/git/accounts/test", `{"provider":"github","token":"fixture-token"}`, "")
	if tested.Code != 200 || !strings.Contains(tested.Body.String(), `"ok":false`) || !strings.Contains(tested.Body.String(), "bad credential") {
		t.Fatalf("failed probe %d %s", tested.Code, tested.Body.String())
	}
	accounts, err := f.store.ListAccounts(context.Background(), f.owner.ID)
	if err != nil || len(accounts) != 0 {
		t.Fatal("draft persisted")
	}
}
func TestProviderExtractionPrecedesCredentialAccess(t *testing.T) {
	f := fixtureHTTP(t)
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/acme/project.git")
	repo := register(t, f)
	// Source Query/Json rejection happens before provider_ctx can adopt/load a token.
	tests := []struct {
		method, path, body string
		status             int
		contains           string
	}{
		{"GET", "/prs?state=garbage", "", 400, "bad pr state"},
		{"HEAD", "/prs/merge", "", 400, ""},
		{"GET", "/prs/7/diff?summary=oops", "", 400, "Failed to deserialize query"},
		{"POST", "/prs/7/comments", `{"body":false}`, 422, "expected a string"},
		{"PATCH", "/prs/7", `{"title":false}`, 422, "expected a string"},
		{"POST", "/prs/7/merge", `{"strategy":"unsafe"}`, 422, "unknown variant"},
	}
	for _, test := range tests {
		got := request(t, f, test.method, "/api/v1/repos/"+repo.ID+test.path, test.body, "")
		if got.Code != test.status || !strings.Contains(got.Body.String(), test.contains) {
			t.Errorf("%s: %d %s", test.path, got.Code, got.Body.String())
		}
	}
}
