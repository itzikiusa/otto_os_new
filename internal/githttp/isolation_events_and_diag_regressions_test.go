package githttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/telemetry"
	"otto/internal/telemetryrequest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestColdAccountRotationPreservesOwnerSettingsAndOverviewCache(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	repo := register(t, f)

	// Warm status cache via GET /overview.
	ov1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/overview", "", "")
	if ov1.Code != 200 || ov1.Header().Get("x-otto-status-cache") != "miss" {
		t.Fatalf("warm overview=%d cache=%q %s", ov1.Code, ov1.Header().Get("x-otto-status-cache"), ov1.Body.String())
	}

	// Owner creates and rotates an account (/git/accounts/{id}) — not a /repos/{id} write,
	// so owner settings update without spuriously invalidating the repo status cache.
	cRes := request(t, f, "POST", "/api/v1/git/accounts", `{"provider":"github","label":"Cold","username":"owner","token":"tok-1"}`, "")
	if cRes.Code != 200 {
		t.Fatalf("create account=%d %s", cRes.Code, cRes.Body.String())
	}
	var acct gitservice.Account
	if err := json.Unmarshal(cRes.Body.Bytes(), &acct); err != nil {
		t.Fatal(err)
	}
	if rot := request(t, f, "PATCH", "/api/v1/git/accounts/"+acct.ID, `{"label":"Cold Rotated","token":"tok-2"}`, ""); rot.Code != 200 {
		t.Fatalf("rotate=%d %s", rot.Code, rot.Body.String())
	}
	// Peer still denied from mutating owner's account.
	if peer := request(t, f, "PATCH", "/api/v1/git/accounts/"+acct.ID, `{"label":"Hijack"}`, "other"); peer.Code != 403 {
		t.Fatalf("peer rotate=%d %s", peer.Code, peer.Body.String())
	}

	ov2 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/overview", "", "")
	if ov2.Code != 200 || ov2.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatalf("expected overview status cache hit after account rotation, got code=%d cache=%q", ov2.Code, ov2.Header().Get("x-otto-status-cache"))
	}
}

func TestStaleEventSubscriberDisconnectPreservesReplacementWorktreeOrder(t *testing.T) {
	t.Parallel()
	var feed func(gitservice.WatchBatch)
	stream := &httpFixtureWatch{}
	f := fixtureHTTP(t, func(o *Options) {
		o.WatchOpen = func(paths []string, callback func(gitservice.WatchBatch)) (gitservice.WatchStream, error) {
			feed = callback
			return stream, nil
		}
	})
	repo := register(t, f)
	if first := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", ""); first.Code != 200 || feed == nil {
		t.Fatalf("arm watcher=%d feed=%v", first.Code, feed != nil)
	}
	root, err := filepath.EvalSymlinks(f.root)
	if err != nil {
		t.Fatal(err)
	}

	staleSub := f.handler.o.Events.Subscribe()
	replacementSub := f.handler.o.Events.Subscribe()
	defer replacementSub.Close()

	// Disconnect stale subscriber mid-flight before publishing ordered worktree batches.
	staleSub.Close()
	for _, name := range []string{"step-1.txt", "step-2.txt"} {
		feed(gitservice.WatchBatch{Paths: []string{filepath.Join(root, name)}})
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	got := make([]string, 0, 2)
	for len(got) < 2 {
		ev, recvErr := replacementSub.Recv(ctx)
		if recvErr != nil {
			t.Fatalf("replacement recv=%v got=%v", recvErr, got)
		}
		var changed *events.RepoStatusChanged
		if ptrEv, ok := ev.(*events.RepoStatusChanged); ok {
			changed = ptrEv
		} else if valEv, ok := ev.(events.RepoStatusChanged); ok {
			changed = &valEv
		}
		if changed != nil && changed.RepoID == repo.ID && changed.Paths != nil && len(*changed.Paths) > 0 {
			got = append(got, (*changed.Paths)...)
		}
	}
	if got[0] != "step-1.txt" || got[1] != "step-2.txt" {
		t.Fatalf("replacement worktree order mismatch: got=%v", got)
	}
}

func TestSharedDisplayNameWorkspaceReposIsolateBranchUpdatesByRepoID(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)

	// Two distinct repos in separate parent dirs sharing identical basename "demo".
	dirA := filepath.Join(t.TempDir(), "demo")
	dirB := filepath.Join(t.TempDir(), "demo")
	for _, d := range []string{dirA, dirB} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, d, "init", "-b", "main")
		fixtureGit(t, d, "config", "user.name", "Fixture")
		fixtureGit(t, d, "config", "user.email", "fixture@example.invalid")
		if err := os.WriteFile(filepath.Join(d, "seed.txt"), []byte("seed\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, d, "add", "seed.txt")
		fixtureGit(t, d, "commit", "-m", "base")
	}

	reg := func(path string) gitservice.Repo {
		body, _ := json.Marshal(map[string]string{"path": path})
		return decodeRepo(t, request(t, f, "POST", "/api/v1/workspaces/"+f.workspace+"/repos", string(body), ""))
	}
	repoA := reg(dirA)
	repoB := reg(dirB)
	if repoA.ID == repoB.ID || repoA.Name != repoB.Name {
		t.Fatalf("expected distinct IDs with shared display name: A=%+v B=%+v", repoA, repoB)
	}

	// Mutate branch strictly on repoA; verify repoB remains untouched.
	if res := request(t, f, "POST", "/api/v1/repos/"+repoA.ID+"/branch", `{"name":"feat/only-a"}`, ""); res.Code != 200 {
		t.Fatalf("branch A=%d %s", res.Code, res.Body.String())
	}
	refsA := request(t, f, "GET", "/api/v1/repos/"+repoA.ID+"/refs", "", "")
	refsB := request(t, f, "GET", "/api/v1/repos/"+repoB.ID+"/refs", "", "")
	if !strings.Contains(refsA.Body.String(), "feat/only-a") {
		t.Fatalf("expected feat/only-a in repoA refs: %s", refsA.Body.String())
	}
	if strings.Contains(refsB.Body.String(), "feat/only-a") {
		t.Fatalf("cross-repo branch leakage into repoB: %s", refsB.Body.String())
	}
}

type toggleDiagSink struct {
	mu      sync.Mutex
	enabled bool
	spans   []telemetry.SpanRecord
}

func (s *toggleDiagSink) Enabled() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.enabled
}
func (s *toggleDiagSink) Record(v telemetry.SpanRecord) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.enabled {
		s.spans = append(s.spans, v)
	}
}

func TestFailedBranchPlanningConsentGatedDiagnosticsThenCleanActionNoLeak(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	repo := register(t, f)

	sink := &toggleDiagSink{enabled: false}
	wrapped := telemetryrequest.Wrap(f.handler, func() telemetry.SpanSink { return sink })

	// Consent OFF: failed invalid branch attempt records zero spans.
	badReq := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/branch?token=secret-tok", strings.NewReader(`{"name":"-illegal"}`))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	wrapped.ServeHTTP(badRec, badReq)
	if badRec.Code != 400 {
		t.Fatalf("expected 400 for option-like branch, got %d %s", badRec.Code, badRec.Body.String())
	}
	sink.mu.Lock()
	if len(sink.spans) != 0 {
		t.Fatalf("consent-off recorded spans: %+v", sink.spans)
	}
	sink.enabled = true
	sink.mu.Unlock()

	// Consent ON: failed branch attempt followed by clean branch creation records bounded templates with zero secret/path leakage.
	badReq2 := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/branch?token=secret-tok", strings.NewReader(`{"name":"-illegal"}`))
	badReq2.Header.Set("Content-Type", "application/json")
	wrapped.ServeHTTP(httptest.NewRecorder(), badReq2)

	okReq := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/branch", strings.NewReader(`{"name":"feat/clean-branch"}`))
	okReq.Header.Set("Content-Type", "application/json")
	okRec := httptest.NewRecorder()
	wrapped.ServeHTTP(okRec, okReq)
	if okRec.Code != 200 {
		t.Fatalf("clean branch=%d %s", okRec.Code, okRec.Body.String())
	}

	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.spans) != 2 {
		t.Fatalf("expected 2 consent-on spans, got %d: %+v", len(sink.spans), sink.spans)
	}
	for i, sp := range sink.spans {
		if sp.Attributes["http.route"] != "/api/v1/repos/{id}/branch" {
			t.Fatalf("span[%d] route=%v", i, sp.Attributes["http.route"])
		}
		for k, v := range sp.Attributes {
			if txt, ok := v.(string); ok && (strings.Contains(txt, "secret-tok") || strings.Contains(txt, f.root) || strings.Contains(txt, repo.ID)) {
				t.Fatalf("span[%d] leaked metadata in %s=%q", i, k, txt)
			}
		}
	}
}
