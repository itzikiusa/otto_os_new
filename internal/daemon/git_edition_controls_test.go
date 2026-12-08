package daemon

import (
	"context"
	"database/sql"
	"encoding/json"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// integratedExistingRelease opens an actual 0.7.10 release-profile SQLite DB
// (including real release_migrations/0216_ide_run_config_and_projects.sql) via
// production state.OpenExistingProfile without injecting any dummy schema.
func integratedExistingRelease(t *testing.T, home string, configure func(*BootOptions)) (*bootFixture, string) {
	t.Helper()
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "git-edition-release.db")
	ledger := seedMCPReleaseProfile(t, path, func(*sql.Tx) error { return nil })
	store, err := state.OpenExistingProfile(ctx, path, state.ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	options := privateFixtureFacts(t)
	options.Home = func() (string, bool) { return home, true }
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = listener.Close() })
	options.apiOrigin = "http://" + listener.Addr().String()
	options.Kubernetes = privateKubernetesAdapters(t, options.Home)
	options.Usage = privateUsageAdapters(options.Home)
	if configure != nil {
		configure(&options)
	}
	app, err := newApplication(ctx, store, options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	return &bootFixture{app: app, store: store, options: options}, ledger
}

func TestGitEditionBuildSelectionContract(t *testing.T) {
	t.Parallel()
	if builtinGitDisabled(BootOptions{}) != builtinGitEditionDisabled {
		t.Fatalf("default BootOptions must follow compile-time edition flag (%v)", builtinGitEditionDisabled)
	}
	if !builtinGitDisabled(BootOptions{DisableBuiltinGit: true}) {
		t.Fatal("DisableBuiltinGit=true must disable built-in Git regardless of build tag")
	}
}

func TestGitEditionDefaultEnabledMountsBuiltinGitAndPreservesNonGitRoutes(t *testing.T) {
	if builtinGitEditionDisabled {
		t.Skip("default built-in Git positive control skipped under -tags otto_git_plugin_only")
	}
	ctx := context.Background()
	home := t.TempDir()
	f, ledger := integratedExistingRelease(t, home, nil)
	if f.app.git == nil {
		t.Fatal("default build must mount built-in githttp handler")
	}
	owner, token := seedAccount(t, f, "git-edition-default", true)
	wsDir := filepath.Join(home, "ws-default")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Default WS", wsDir, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, http.MethodGet, "/api/v1/git/accounts", "", token, nil), http.StatusOK)
	status(t, call(t, f.app.handler, http.MethodGet, "/api/v1/git/repos", "", token, nil), http.StatusOK)
	status(t, call(t, f.app.handler, http.MethodGet, "/api/v1/ide/projects", "", token, nil), http.StatusOK)
	status(t, call(t, f.app.handler, http.MethodGet, "/api/v1/workspaces/"+ws.ID+"/mcp/proof-pack", "", token, nil), http.StatusOK)
	if got := mcpReleaseLedgerWitness(t, f.store.Reader); got != ledger {
		t.Fatal("default Git edition boot altered the preceding release migration ledger")
	}
}

func TestGitEditionDisabledRuntimeFailsClosedAndPreservesNonGitRoutesAndSavedState(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	wsDir := filepath.Join(home, "ws-disabled")
	if err := os.MkdirAll(wsDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wsFile := filepath.Join(wsDir, "README.md")
	if err := os.WriteFile(wsFile, []byte("workspace-preserved\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	f, ledger := integratedExistingRelease(t, home, func(o *BootOptions) {
		o.DisableBuiltinGit = true
	})
	if f.app.git != nil {
		t.Fatal("disabled built-in Git edition must not construct githttp handler")
	}

	owner, token := seedAccount(t, f, "git-edition-disabled", false)
	if err := f.app.grants.SetGrants(ctx, owner.ID, []access.Grant{
		{Feature: access.Agents, Capability: access.Edit},
		{Feature: access.Git, Capability: access.Edit},
		{Feature: access.Mcp, Capability: access.Admin},
		{Feature: access.Workflows, Capability: access.Edit},
	}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Disabled Git WS", wsDir, owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	savedRepoID := "repo-saved-edition"
	if _, err := f.store.Writer.ExecContext(ctx, `
		INSERT INTO repos (id, workspace_id, name, path, remote_url, provider, git_account_id, created_at)
		VALUES (?, ?, 'saved-repo', ?, NULL, NULL, NULL, '2026-12-06T00:00:00.000Z')`,
		savedRepoID, ws.ID, wsDir); err != nil {
		t.Fatal(err)
	}
	canonWS, err := filepath.EvalSymlinks(wsDir)
	if err != nil {
		canonWS = wsDir
	}
	foldersJSON, _ := json.Marshal([]string{canonWS})
	if _, err := f.store.Writer.ExecContext(ctx, `
		INSERT INTO ide_named_projects (id, owner_user_id, name, primary_root, folders_json, pinned, updated_at)
		VALUES ('proj-saved', ?, 'Saved Project', ?, ?, 1, '2026-12-06T00:00:00.000Z')`,
		owner.ID, canonWS, string(foldersJSON)); err != nil {
		t.Fatal(err)
	}

	// Negative controls: direct built-in Git HTTP endpoints fail closed with typed 503.
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/git/accounts"},
		{http.MethodGet, "/api/v1/git/repos"},
		{http.MethodGet, "/api/v1/repos/" + savedRepoID + "/status"},
		{http.MethodPost, "/api/v1/workspaces/" + ws.ID + "/repos"},
	} {
		res := call(t, f.app.handler, tc.method, tc.path, "", token, nil)
		status(t, res, http.StatusServiceUnavailable)
		if !strings.Contains(res.Body.String(), "built-in git runtime is disabled in this edition") {
			t.Fatalf("%s %s unexpected disabled body: %s", tc.method, tc.path, res.Body.String())
		}
	}

	// Negative control (MCP boundary): repo_id proof-pack fails closed with typed 409 Conflict.
	mcpRepo := call(t, f.app.handler, http.MethodGet, "/api/v1/workspaces/"+ws.ID+"/mcp/proof-pack?repo_id="+savedRepoID, "", token, nil)
	status(t, mcpRepo, http.StatusConflict)
	if !strings.Contains(mcpRepo.Body.String(), "git runtime is not installed") {
		t.Fatalf("unexpected neutral MCP repo proof-pack response: %s", mcpRepo.Body.String())
	}

	// Negative control (Backup boundary): /api/v1/state/git/status fails closed neutrally (non-200).
	_, rootToken := seedAccount(t, f, "git-edition-root", true)
	backupGit := call(t, f.app.handler, http.MethodPost, "/api/v1/state/git/status", `{"repo_path":"`+canonWS+`"}`, rootToken, nil)
	if backupGit.Code == http.StatusOK {
		t.Fatalf("expected neutral backup git sync refusal, got 200 %s", backupGit.Body.String())
	}

	// Negative/observability control (Capabilities boundary): /api/v1/capabilities reports disabled built-in Git.
	caps := call(t, f.app.handler, http.MethodGet, "/api/v1/capabilities", "", rootToken, nil)
	status(t, caps, http.StatusOK)
	if !strings.Contains(caps.Body.String(), "Built-in Git runtime is disabled in this edition.") {
		t.Fatalf("expected disabled Git capability notice, got %s", caps.Body.String())
	}

	// Positive controls under disabled Git: non-Git routes stay 100% functional.
	mcpBare := call(t, f.app.handler, http.MethodGet, "/api/v1/workspaces/"+ws.ID+"/mcp/proof-pack", "", token, nil)
	status(t, mcpBare, http.StatusOK)
	if mcpBare.Body.String() != `{"assembled_by":"otto.get_proof_pack"}` {
		t.Fatalf("bare proof-pack regressed under disabled Git: %s", mcpBare.Body.String())
	}

	ideList := call(t, f.app.handler, http.MethodGet, "/api/v1/ide/projects", "", token, nil)
	status(t, ideList, http.StatusOK)
	if !strings.Contains(ideList.Body.String(), "proj-saved") {
		t.Fatalf("saved IDE project missing under disabled Git: %s", ideList.Body.String())
	}

	ideReadURL := "/api/v1/ide/fs/file?" + url.Values{"kind": {"local"}, "root": {canonWS}, "path": {"README.md"}, "workspace_id": {ws.ID}}.Encode()
	ideFile := call(t, f.app.handler, http.MethodGet, ideReadURL, "", token, nil)
	status(t, ideFile, http.StatusOK)
	if !strings.Contains(ideFile.Body.String(), "workspace-preserved") {
		t.Fatalf("workspace IDE file read regressed under disabled Git: %s", ideFile.Body.String())
	}

	// Proof config route owned by dispatchProof must NOT be hijacked by disabled dispatchGit (503).
	proofCfg := call(t, f.app.handler, http.MethodGet, "/api/v1/repos/"+savedRepoID+"/proof-config", "", rootToken, nil)
	if proofCfg.Code == http.StatusServiceUnavailable {
		t.Fatalf("dispatchGit hijacked non-Git proof-config route: %d %s", proofCfg.Code, proofCfg.Body.String())
	}

	// Saved SQLite state (saved repos row and preceding release migration ledger) must remain 100% intact.
	var gotRepoID, gotRepoName string
	if err := f.store.Reader.QueryRowContext(ctx, `SELECT id, name FROM repos WHERE id = ?`, savedRepoID).Scan(&gotRepoID, &gotRepoName); err != nil || gotRepoID != savedRepoID || gotRepoName != "saved-repo" {
		t.Fatalf("saved repos row lost or altered under disabled Git: id=%q name=%q err=%v", gotRepoID, gotRepoName, err)
	}
	if got := mcpReleaseLedgerWitness(t, f.store.Reader); got != ledger {
		t.Fatal("disabled Git edition boot altered the preceding release migration ledger")
	}
}
