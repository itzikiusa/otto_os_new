package githttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func TestPostCheckoutConsecutiveWritesStatusCacheLifecycle(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	repo := register(t, f)

	// Write #1: POST /checkout seeds status cache with new branch.
	co := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/checkout", `{"branch":"feat/cache-seq","create":true}`, "")
	if co.Code != 200 {
		t.Fatalf("checkout=%d %s", co.Code, co.Body.String())
	}
	st1 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if st1.Code != 200 || st1.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatalf("post-checkout status expected hit, got code=%d cache=%q", st1.Code, st1.Header().Get("x-otto-status-cache"))
	}

	// Write #2 (consecutive): edit + POST /stage immediately re-seeds cache with staged change.
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("v2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	stg := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/stage", `{"paths":["seed.txt"]}`, "")
	if stg.Code != 200 {
		t.Fatalf("stage=%d %s", stg.Code, stg.Body.String())
	}
	st2 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if st2.Code != 200 || st2.Header().Get("x-otto-status-cache") != "hit" {
		t.Fatalf("post-stage status expected hit, got code=%d cache=%q", st2.Code, st2.Header().Get("x-otto-status-cache"))
	}
	var parsed gitservice.RepoStatus
	if err := json.Unmarshal(st2.Body.Bytes(), &parsed); err != nil {
		t.Fatal(err)
	}
	if parsed.Branch != "feat/cache-seq" || len(parsed.Changes) != 1 || !parsed.Changes[0].Staged {
		t.Fatalf("expected seeded staged status after consecutive writes, got %+v", parsed)
	}

	// Write #3 (failed 400): must invalidate cache (miss), never leaving stale hit.
	if bad := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/branch", `{"name":"-bad"}`, ""); bad.Code != 400 {
		t.Fatalf("bad branch=%d", bad.Code)
	}
	st3 := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status", "", "")
	if st3.Code != 200 || st3.Header().Get("x-otto-status-cache") != "miss" {
		t.Fatalf("post-failed-write status expected miss, got code=%d cache=%q", st3.Code, st3.Header().Get("x-otto-status-cache"))
	}
}

func TestCanceledLocalBareFetchLeavesNoLingeringRepoStateOrDescriptors(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	bare := filepath.Join(t.TempDir(), "isolated-origin.git")
	if err := os.MkdirAll(bare, 0o700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, bare, "init", "--bare", "-b", "main")
	if err := os.WriteFile(filepath.Join(f.root, "seed.txt"), []byte("seed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "seed.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	fixtureGit(t, f.root, "remote", "add", "origin", bare)
	fixtureGit(t, f.root, "push", "-u", "origin", "main")
	repo := register(t, f)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/fetch", nil).WithContext(ctx)
	rec := httptest.NewRecorder()
	f.handler.ServeHTTP(rec, req)

	// Verify no index.lock remains and ordinary subsequent GET /status succeeds cleanly.
	if _, err := os.Stat(filepath.Join(f.root, ".git", "index.lock")); !os.IsNotExist(err) {
		t.Fatalf("unexpected lingering .git/index.lock after canceled fetch: %v", err)
	}
	if st := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status?fresh=true", "", ""); st.Code != 200 {
		t.Fatalf("status after canceled fetch=%d %s", st.Code, st.Body.String())
	}
}

func TestWorktreeSetupNoProviderSuccessAndCancellationContract(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)
	if err := os.WriteFile(filepath.Join(f.root, "base.txt"), []byte("base\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "base.txt")
	fixtureGit(t, f.root, "commit", "-m", "base")
	linked := filepath.Join(t.TempDir(), "wt-noprov")
	fixtureGit(t, f.root, "worktree", "add", "-b", "noprov-br", linked, "main")

	canonMain, _ := filepath.EvalSymlinks(f.root)
	if canonMain == "" {
		canonMain = f.root
	}
	if err := f.store.SetWorktreeSetup(context.Background(), canonMain, "local-echo", "echo no-provider-ok"); err != nil {
		t.Fatal(err)
	}
	body, _ := json.Marshal(map[string]string{"path": linked})

	// 1. No git account / provider bound: person-initiated setup succeeds with NDJSON stream.
	rec := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees/setup", string(body), "")
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"line":"no-provider-ok"`) || !strings.Contains(rec.Body.String(), `"ok":true`) {
		t.Fatalf("no-provider setup=%d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Pre-canceled request context exits cleanly without panic or corrupting repo state.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	cReq := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/worktrees/setup", strings.NewReader(string(body))).WithContext(ctx)
	cReq.Header.Set("Content-Type", "application/json")
	cRec := httptest.NewRecorder()
	f.handler.ServeHTTP(cRec, cReq)
	if st := request(t, f, "GET", "/api/v1/repos/"+repo.ID+"/status?fresh=true", "", ""); st.Code != 200 {
		t.Fatalf("status after canceled setup=%d %s", st.Code, st.Body.String())
	}
}
