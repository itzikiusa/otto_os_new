package daemon

import (
	"context"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/vault"
	"otto/internal/vaultdocs"
	"otto/internal/workspaces"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestIntegratedVaultDocsAllSourceRoutesAuthenticateBeforeExtraction(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	_ = token
	for _, b := range vaultdocs.HTTPBindings() {
		path := strings.NewReplacer("{ws}", ws, "{id}", "1", "{run_id}", "owned-missing", "{index}", "0", "{iteration}", "1").Replace(b.Pattern)
		status(t, call(t, f.app.handler, b.Method, path, "", "", nil), 401)
		status(t, call(t, f.app.handler, "BREW", path, "", "", nil), 401)
	}
}

func TestIntegratedVaultDocsShareStateHeadGrantsAndScratchOrder(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	vid, err := f.app.vault.engine.Store().CreateVault(ctx, ws, "owned", t.TempDir(), false)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws + "/vault/vaults/" + strconv.FormatInt(vid, 10) + "/docs-agents"
	status(t, call(t, f.app.handler, "GET", base+"/runs", "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", base+"/run", `{"prompt":"","agents":[{"provider":"fixture"}]}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", base+"/refine", `{"path":"missing.md","prompt":"owned"}`, token, nil), 404)
	status(t, call(t, f.app.handler, "GET", base+"/refine-session?path=missing.md", "", token, nil), 200)
	status(t, call(t, f.app.handler, "DELETE", base+"/refine-session?path=missing.md", "", token, nil), 200)
	run := vaultdocs.Run{ID: "private-mounted-docs", WorkspaceID: ws, VaultID: vid, Kind: "docs", State: "done_with_findings", Agents: []vaultdocs.Agent{}, Summarizer: vaultdocs.Summarizer{State: "skipped"}, Review: vaultdocs.DefaultReview(), Written: []string{}, StartedAt: "now"}
	if err = vaultdocs.NewRepository(f.store).Upsert(ctx, vaultdocs.RunToRow(run)); err != nil {
		t.Fatal(err)
	}
	path := "/api/v1/vault/docs-agents/runs/" + run.ID
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", path, "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", path+"/resolve", `{"outcome":"fixed"}`, token, nil), 200)
	row, err := vaultdocs.NewRepository(f.store).Get(ctx, run.ID)
	if err != nil || row == nil || row.State != "done" {
		t.Fatal(row, err)
	}
	u, viewToken := seedAccount(t, f, "vault-docs-view", false)
	if err = workspaces.New(f.store).SetMember(ctx, ws, u.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	if err = access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Product, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "GET", base+"/runs", "", viewToken, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", base+"/runs", "", viewToken, nil), 403)
	status(t, call(t, f.app.handler, "BREW", base+"/runs", "", viewToken, nil), 403)
	status(t, call(t, f.app.handler, "BREW", base+"/runs", "", token, nil), 405)
	mcp, err := auth.New(f.store).IssueMCPToken(ctx, u.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.app.handler, "GET", base+"/runs", "", mcp, nil), 403)
	scratch := "/api/v1/workspaces/scratch/vault/vaults/1/docs-agents/runs"
	status(t, call(t, f.app.handler, "GET", scratch, "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", scratch, "", mcp, nil), 404)
	status(t, call(t, f.app.handler, "GET", scratch, "", token, nil), 404)
	status(t, call(t, f.app.handler, "DELETE", path, "", token, nil), 204)
	if f.app.sessions.LiveCount() != 0 {
		t.Fatal("boundary qualification launched provider")
	}
}

func TestIntegratedVaultDocsCloseJoinsAcceptedBodyBeforeBorrowers(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	body := newUsageStalledBody()
	defer body.Close()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/vault/vaults/1/docs-agents/run", nil)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	req.Body = body
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not enter owned body")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("Close did not join accepted request")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("request outlived Close")
	}
	if err := f.store.Reader.Ping(); err != nil {
		t.Fatal("borrowed Store closed", err)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/vault/docs-agents/runs/owned", "", token, nil), 503)
}

func TestIntegratedVaultDocsBootClassifiesWithoutStartingProvider(t *testing.T) {
	ctx := context.Background()
	store, err := featureFixtureStore(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	u, err := identity.New(store).Create(ctx, "vault-recovery", "private", "owned", true)
	if err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(store).Create(ctx, "owned", t.TempDir(), u.ID)
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	vid, err := vault.NewStore(store).CreateVault(ctx, ws.ID, "owned", root, false)
	if err != nil {
		t.Fatal(err)
	}
	run := vaultdocs.Run{ID: "01KRECOVER00000000000000001", WorkspaceID: ws.ID, VaultID: vid, Kind: "docs", State: "running", Agents: []vaultdocs.Agent{{State: "pending"}, {State: "running"}}, Summarizer: vaultdocs.Summarizer{State: "pending"}, Review: vaultdocs.DefaultReview(), Written: []string{}, StartedAt: "now"}
	if err = vaultdocs.NewRepository(store).Upsert(ctx, vaultdocs.RunToRow(run)); err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(root, "_drafts", "docs-run-"+run.ID, "agent-1", "owned.md")
	if err = os.MkdirAll(filepath.Dir(draft), 0700); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(draft, []byte("owned"), 0600); err != nil {
		t.Fatal(err)
	}
	o := privateFixtureFacts(t)
	o.apiOrigin = "http://127.0.0.1:65535"
	o.Secrets = secrets.NewFileStore(t.TempDir())
	o.Kubernetes = privateKubernetesAdapters(t, o.Home)
	o.Usage = privateUsageAdapters(o.Home)
	app, err := newApplication(ctx, store, o)
	if err != nil {
		t.Fatal(err)
	}
	defer app.Close()
	row, err := vaultdocs.NewRepository(store).Get(ctx, run.ID)
	if err != nil || row == nil || row.State != "interrupted" {
		t.Fatal(row, err)
	}
	if _, err = os.Stat(draft); !os.IsNotExist(err) {
		t.Fatal("full run orphan was not moved", err)
	}
	if app.sessions.LiveCount() != 0 {
		t.Fatal("recovery replayed provider")
	}
}
