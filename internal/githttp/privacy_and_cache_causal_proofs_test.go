package githttp

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/gitservice"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type privacyCounterSink struct {
	mu      sync.Mutex
	enabled bool
	spans   []telemetry.SpanRecord
}

func (s *privacyCounterSink) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}

func (s *privacyCounterSink) Record(v telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enabled {
		s.spans = append(s.spans, v)
	}
}

func TestOverviewFanoutConsentOnEmitsSingleSpanConsentOffZeroSpans(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "a.txt"), []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "a.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	repo := register(t, f)

	sink := &privacyCounterSink{enabled: false}
	wrapped := telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink })

	// Consent OFF: 5-goroutine overview fan-out emits 0 retained spans.
	recOff := httptest.NewRecorder()
	wrapped.ServeHTTP(recOff, httptest.NewRequest("GET", "/api/v1/repos/"+repo.ID+"/overview", nil))
	if recOff.Code != 200 {
		t.Fatalf("overview off=%d %s", recOff.Code, recOff.Body.String())
	}
	sink.mu.Lock()
	if len(sink.spans) != 0 {
		t.Fatalf("consent-off retained %d spans: %+v", len(sink.spans), sink.spans)
	}
	sink.enabled = true
	sink.mu.Unlock()

	// Consent ON: 5-goroutine overview fan-out emits EXACTLY 1 retained server span.
	recOn := httptest.NewRecorder()
	wrapped.ServeHTTP(recOn, httptest.NewRequest("GET", "/api/v1/repos/"+repo.ID+"/overview", nil))
	if recOn.Code != 200 {
		t.Fatalf("overview on=%d %s", recOn.Code, recOn.Body.String())
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.spans) != 1 || sink.spans[0].Attributes["http.route"] != "/api/v1/repos/{id}/overview" {
		t.Fatalf("expected exactly 1 overview span, got %d: %+v", len(sink.spans), sink.spans)
	}
}

func TestTwoRepoOverviewCacheSeedAndFailedBranchIsolatesInvalidation(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	makeRepo := func(name string) gitservice.Repo {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, dir, "init", "-b", "main")
		fixtureGit(t, dir, "config", "user.name", "Fixture")
		fixtureGit(t, dir, "config", "user.email", "fixture@example.invalid")
		if err := os.WriteFile(filepath.Join(dir, "seed.txt"), []byte(name+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, dir, "add", "seed.txt")
		fixtureGit(t, dir, "commit", "-m", "base")
		body, _ := json.Marshal(map[string]string{"path": dir})
		return decodeRepo(t, request(t, f, "POST", "/api/v1/workspaces/"+f.workspace+"/repos", string(body), ""))
	}

	repoA := makeRepo("repo-alpha")
	repoB := makeRepo("repo-beta")

	// Warm both repos via GET /overview.
	if r := request(t, f, "GET", "/api/v1/repos/"+repoA.ID+"/overview", "", ""); r.Code != 200 {
		t.Fatalf("warm A=%d", r.Code)
	}
	if r := request(t, f, "GET", "/api/v1/repos/"+repoB.ID+"/overview", "", ""); r.Code != 200 {
		t.Fatalf("warm B=%d", r.Code)
	}

	// Failed branch creation on repoA (400) invalidates repoA via ServeHTTP deferred
	// write-invalidation while keeping repoB's warmed overview status cache hot.
	if bad := request(t, f, "POST", "/api/v1/repos/"+repoA.ID+"/branch", `{"name":"-invalid"}`, ""); bad.Code != 400 {
		t.Fatalf("bad branch A=%d %s", bad.Code, bad.Body.String())
	}
	afterA := request(t, f, "GET", "/api/v1/repos/"+repoA.ID+"/overview", "", "")
	afterB := request(t, f, "GET", "/api/v1/repos/"+repoB.ID+"/overview", "", "")
	if afterA.Code != 200 || afterA.Header().Get("x-otto-status-cache") != "miss" {
		t.Fatalf("expected repoA cache miss after failed write, got code=%d cache=%q", afterA.Code, afterA.Header().Get("x-otto-status-cache"))
	}
	if afterB.Code != 200 || afterB.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatalf("expected repoB cache hit untouched by repoA write, got code=%d cache=%q", afterB.Code, afterB.Header().Get("x-otto-status-cache"))
	}
}

func TestPRReactionMutationRetainedDiagnosticsUseStableTemplatesOnly(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/user":
			_, _ = w.Write([]byte(`{"id":101,"login":"alice"}`))
		case r.URL.Path == "/repos/org/demo/pulls/comments/99" && r.Method == "GET":
			w.WriteHeader(404)
		case r.URL.Path == "/repos/org/demo/issues/comments/99" && r.Method == "GET":
			_, _ = w.Write([]byte(`{"id":99,"issue_url":"https://api.github.com/repos/org/demo/issues/42"}`))
		case r.URL.Path == "/repos/org/demo/issues/comments/99/reactions" && r.Method == "POST":
			w.WriteHeader(201)
			_, _ = w.Write([]byte(`{"id":701,"content":"+1","user":{"id":101,"login":"alice"}}`))
		case r.URL.Path == "/repos/org/demo/issues/comments/99/reactions" && r.Method == "GET":
			_, _ = w.Write([]byte(`[{"id":701,"content":"+1","user":{"id":101,"login":"alice"}}]`))
		case r.URL.Path == "/repos/org/demo/issues/comments/99/reactions/701" && r.Method == "DELETE":
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)

	f := fixtureHTTP(t)
	f.handler.o.ProviderFactory = func(a gitservice.Account, token string) (gitservice.GitProvider, error) {
		return gitservice.NewGithub(token, gitservice.ProviderHTTPOptions{
			Client: &http.Client{Transport: providerTransport{srv.URL}},
			Cache:  gitservice.NewProviderPageCache(),
		}), nil
	}
	fixtureGit(t, f.root, "remote", "add", "origin", "https://github.com/org/demo.git")
	repo := register(t, f)
	acctBody, _ := json.Marshal(map[string]any{"provider": "github", "label": "GH", "username": "alice", "token": "synthetic-secret-token"})
	aRes := request(t, f, "POST", "/api/v1/git/accounts", string(acctBody), "")
	if aRes.Code != 200 {
		t.Fatalf("create gh acct=%d %s", aRes.Code, aRes.Body.String())
	}
	var acct gitservice.Account
	if err := json.Unmarshal(aRes.Body.Bytes(), &acct); err != nil {
		t.Fatal(err)
	}
	bindBody, _ := json.Marshal(map[string]any{"git_account_id": acct.ID})
	if bRes := request(t, f, "PATCH", "/api/v1/repos/"+repo.ID, string(bindBody), ""); bRes.Code != 200 {
		t.Fatalf("bind gh=%d %s", bRes.Code, bRes.Body.String())
	}

	sink := &privacyCounterSink{enabled: true}
	wrapped := telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink })

	putRec := httptest.NewRecorder()
	wrapped.ServeHTTP(putRec, httptest.NewRequest("PUT", "/api/v1/repos/"+repo.ID+"/prs/42/comments/99/reactions/thumbs_up", nil))
	if putRec.Code != 200 {
		t.Fatalf("PUT reaction=%d %s", putRec.Code, putRec.Body.String())
	}
	delRec := httptest.NewRecorder()
	wrapped.ServeHTTP(delRec, httptest.NewRequest("DELETE", "/api/v1/repos/"+repo.ID+"/prs/42/comments/99/reactions/thumbs_up", nil))
	if delRec.Code != 200 {
		t.Fatalf("DELETE reaction=%d %s", delRec.Code, delRec.Body.String())
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.spans) != 2 {
		t.Fatalf("expected 2 reaction spans, got %d", len(sink.spans))
	}
	wantTemplate := "/api/v1/repos/{id}/prs/{number}/comments/{cid}/reactions/{key}"
	for i, sp := range sink.spans {
		if sp.Attributes["http.route"] != wantTemplate {
			t.Fatalf("span[%d] route=%v want %q", i, sp.Attributes["http.route"], wantTemplate)
		}
		for k, v := range sp.Attributes {
			if txt, ok := v.(string); ok {
				for _, forbidden := range []string{repo.ID, acct.ID, "synthetic-secret-token", "thumbs_up", "alice", "/99/"} {
					if strings.Contains(txt, forbidden) {
						t.Fatalf("span[%d] attribute %s leaked %q in %q", i, k, forbidden, txt)
					}
				}
			}
		}
	}
}
