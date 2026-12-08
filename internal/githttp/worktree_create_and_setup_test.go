package githttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/auth"
	"otto/internal/gitservice"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeCreateWithIncludeAndGuardsNormalRoute(t *testing.T) {
	t.Parallel()
	f := fixtureHTTP(t)
	repo := register(t, f)

	if err := os.WriteFile(filepath.Join(f.root, "base.txt"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, ".gitignore"), []byte(".env.local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, ".worktreeinclude"), []byte(".env.local\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.root, ".env.local"), []byte("LOCAL=1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "base.txt", ".gitignore", ".worktreeinclude")
	fixtureGit(t, f.root, "commit", "-m", "init")

	res := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees", `{"branch":"feat/new-wt"}`, "")
	if res.Code != 200 {
		t.Fatalf("create worktree=%d %s", res.Code, res.Body.String())
	}
	var created struct {
		gitservice.WorktreeInfo
		Prepared gitservice.WorktreePrepared `json:"prepared"`
	}
	if err := json.Unmarshal(res.Body.Bytes(), &created); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(created.Path) })
	if created.Branch == nil || *created.Branch != "feat/new-wt" || created.Prepared.Copied != 1 {
		t.Fatalf("unexpected created worktree: %+v", created)
	}
	data, err := os.ReadFile(filepath.Join(created.Path, ".env.local"))
	if err != nil || string(data) != "LOCAL=1\n" {
		t.Fatalf("expected copied .env.local, got %q err=%v", string(data), err)
	}

	if dup := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees", `{"branch":"feat/new-wt"}`, ""); dup.Code != 409 {
		t.Fatalf("dup branch=%d %s", dup.Code, dup.Body.String())
	}
	if bad := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees", `{"branch":"-bad"}`, ""); bad.Code != 400 {
		t.Fatalf("bad branch=%d %s", bad.Code, bad.Body.String())
	}
	if denied := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees", `{"branch":"other-wt"}`, "other"); denied.Code != 403 && denied.Code != 404 {
		t.Fatalf("non-owner=%d %s", denied.Code, denied.Body.String())
	}
}

func TestWorktreeSetupPersonOnlyAndNDJSONStreamNormalRoute(t *testing.T) {
	t.Parallel()
	agentSessionID := "agent-session-fixture"
	f := fixtureHTTP(t, func(o *Options) {
		orig := o.Resolve
		o.Resolve = func(r *http.Request) (auth.Context, error) {
			a, err := orig(r)
			if err == nil && r.Header.Get("X-Fixture-Agent") == "1" {
				a.ManagedSessionID = &agentSessionID
			}
			return a, err
		}
	})
	repo := register(t, f)

	if err := os.WriteFile(filepath.Join(f.root, "base.txt"), []byte("base\n"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, f.root, "add", "base.txt")
	fixtureGit(t, f.root, "commit", "-m", "init")
	linked := filepath.Join(t.TempDir(), "wt-setup")
	fixtureGit(t, f.root, "worktree", "add", "-b", "setup-br", linked, "main")

	canonMain, _ := filepath.EvalSymlinks(f.root)
	if canonMain == "" {
		canonMain = f.root
	}
	if err := f.store.SetWorktreeSetup(context.Background(), canonMain, "echo-setup", "echo setup-ok"); err != nil {
		t.Fatal(err)
	}

	body, _ := json.Marshal(map[string]string{"path": linked})
	// Agent-session request is strictly rejected with 403 via policy.go -> RequestIsPerson.
	agentReq := httptest.NewRequest("POST", "/api/v1/repos/"+repo.ID+"/worktrees/setup", strings.NewReader(string(body)))
	agentReq.Header.Set("Content-Type", "application/json")
	agentReq.Header.Set("X-Fixture-Agent", "1")
	agentRec := httptest.NewRecorder()
	f.handler.ServeHTTP(agentRec, agentReq)
	if agentRec.Code != 403 {
		t.Fatalf("agent expected 403 got %d %s", agentRec.Code, agentRec.Body.String())
	}

	// Person request runs setup and streams NDJSON line + final result.
	personRec := request(t, f, "POST", "/api/v1/repos/"+repo.ID+"/worktrees/setup", string(body), "")
	if personRec.Code != 200 || !strings.HasPrefix(personRec.Header().Get("Content-Type"), "application/x-ndjson") {
		t.Fatalf("setup=%d ct=%s body=%s", personRec.Code, personRec.Header().Get("Content-Type"), personRec.Body.String())
	}
	if !strings.Contains(personRec.Body.String(), `"line":"setup-ok"`) || !strings.Contains(personRec.Body.String(), `"ok":true`) {
		t.Fatalf("unexpected ndjson body: %s", personRec.Body.String())
	}
}
