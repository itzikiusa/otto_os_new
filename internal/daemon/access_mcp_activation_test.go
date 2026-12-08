package daemon

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/accesshttp"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/sessionmcp"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

type actualMCPActivationFixture struct {
	f                                   *bootFixture
	token, path, root, historical, name string
	old, next                           access.AccessPolicy
}

func newActualMCPActivationFixture(t *testing.T) actualMCPActivationFixture {
	t.Helper()
	f, _, _ := workbenchActualFixture(t)
	ctx := context.Background()
	u, token := seedAccount(t, f, "mcp-activation-owner", true)
	root, historical := t.TempDir(), t.TempDir()
	workspace, e := workspaces.New(f.store).Create(ctx, "MCP activation", root, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	server, e := mcprepo.NewLegacy(f.store).Create(ctx, mcp.NewLegacyServer{WorkspaceID: workspace.ID, Name: "private-retirement", Command: "never-executed", Args: []string{}, Env: map[string]string{}, Enabled: true, CreatedBy: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	// A persisted historical cwd outside the workspace is a source authority,
	// even though this private fixture never starts any session or executable.
	if _, e = sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Unlaunched history", CWD: historical, CreatedBy: u.ID, Meta: json.RawMessage(`{}`)}); e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.store)
	p, e := repo.GetPolicy(ctx, access.MCPServer, server.ID)
	if e != nil {
		t.Fatal(e)
	}
	if p.Mode != access.Enforced {
		t.Fatal("source new-resource default changed", p)
	}
	// Source migration 0119 governs NEW resources. This regression covers
	// historical direct launchers: source mcp_servers.rs tests explicitly seed
	// Legacy using the actual repository before exercising direct distribution.
	p.Mode = access.Legacy
	p, e = repo.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: u.ID})
	if e != nil || p.Mode != access.Legacy {
		t.Fatal("could not seed source historical direct-launcher policy", p, e)
	}
	next := p
	next.Mode = access.Enforced
	return actualMCPActivationFixture{f: f, token: token, path: "/api/v1/access/mcp_server/" + server.ID, root: root, historical: historical, name: server.Name, old: p, next: next}
}

func (f actualMCPActivationFixture) policyBody(t *testing.T, token *string) string {
	t.Helper()
	v := map[string]any{"policy": f.next}
	if token != nil {
		v["preview_token"] = *token
	}
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	return string(b)
}
func (f actualMCPActivationFixture) preview(t *testing.T) accesshttp.AccessPreview {
	t.Helper()
	w := call(t, f.f.app.handler, "POST", f.path+"/preview", f.policyBody(t, nil), f.token, nil)
	status(t, w, 200)
	var p accesshttp.AccessPreview
	if e := json.Unmarshal(w.Body.Bytes(), &p); e != nil {
		t.Fatal(e)
	}
	return p
}
func mcpActivationLauncher(t *testing.T, cwd, name string, tracked bool) (string, []byte) {
	t.Helper()
	v := map[string]any{"mcpServers": map[string]any{name: map[string]any{"command": "never-executed"}, "unrelated": map[string]any{"command": "also-never-executed"}}, "ottoManagedServers": []string{"unrelated"}, "untouched": "private-value"}
	if tracked {
		v["ottoManagedServers"] = []string{name, "unrelated"}
	}
	b, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(cwd, ".mcp.json")
	if e = os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	return path, b
}
func assertMCPActivationPolicyUnchanged(t *testing.T, f actualMCPActivationFixture) {
	t.Helper()
	p, e := access.NewResourceAccessRepo(f.f.store).GetPolicy(context.Background(), access.MCPServer, f.old.ResourceID)
	if e != nil {
		t.Fatal(e)
	}
	want, _ := json.Marshal(f.old)
	got, _ := json.Marshal(p)
	if string(got) != string(want) {
		t.Fatal("failed retirement changed policy", string(got), string(want))
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	lease, e := sessionmcp.ActivationGate().Read(ctx)
	if e != nil {
		t.Fatal("activation writer leaked", e)
	}
	lease.Release()
}

func TestIntegratedMCPAccessActivationRetiresActualWorkspaceAndHistoricalLaunchers(t *testing.T) {
	f := newActualMCPActivationFixture(t)
	paths := []string{}
	before := [][]byte{}
	for _, cwd := range []string{f.root, f.historical} {
		path, b := mcpActivationLauncher(t, cwd, f.name, true)
		paths = append(paths, path)
		before = append(before, b)
	}
	preview := f.preview(t)
	if len(preview.Issues) != 0 {
		t.Fatal("actual production retirement host must be bound", preview.Issues)
	}
	for i, path := range paths {
		b, e := os.ReadFile(path)
		if e != nil || string(b) != string(before[i]) {
			t.Fatal("preview wrote launcher", path, e)
		}
	}
	status(t, call(t, f.f.app.handler, "PUT", f.path, f.policyBody(t, &preview.Token), f.token, nil), 200)
	for _, path := range paths {
		b, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		var v struct {
			Servers   map[string]json.RawMessage `json:"mcpServers"`
			Managed   []string                   `json:"ottoManagedServers"`
			Untouched string                     `json:"untouched"`
		}
		if e := json.Unmarshal(b, &v); e != nil {
			t.Fatal(e)
		}
		if len(v.Servers) != 1 || v.Servers["unrelated"] == nil || len(v.Managed) != 1 || v.Managed[0] != "unrelated" || v.Untouched != "private-value" {
			t.Fatal("retirement changed unrelated entries or left direct server", path, string(b))
		}
	}
	p, e := access.NewResourceAccessRepo(f.f.store).GetPolicy(context.Background(), access.MCPServer, f.old.ResourceID)
	if e != nil || p.Mode != access.Enforced || p.Revision != f.old.Revision+1 {
		t.Fatal("successful activation not persisted", p, e)
	}
}

func TestIntegratedMCPAccessActivationRejectsUntrackedLauncherBeforePolicyCommit(t *testing.T) {
	f := newActualMCPActivationFixture(t)
	path, before := mcpActivationLauncher(t, f.historical, f.name, false)
	preview := f.preview(t)
	if len(preview.Issues) != 1 || !strings.Contains(preview.Issues[0], "untracked direct MCP entry") {
		t.Fatal("expected source retirement barrier", preview.Issues)
	}
	w := call(t, f.f.app.handler, "PUT", f.path, f.policyBody(t, &preview.Token), f.token, nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "untracked direct MCP entry") {
		t.Fatal(w.Body.String())
	}
	got, e := os.ReadFile(path)
	if e != nil || string(got) != string(before) {
		t.Fatal("refused retirement wrote user configuration", e)
	}
	assertMCPActivationPolicyUnchanged(t, f)
}

func TestIntegratedMCPAccessActivationRechecksChangedLauncherAfterPreview(t *testing.T) {
	f := newActualMCPActivationFixture(t)
	_, _ = mcpActivationLauncher(t, f.historical, f.name, true)
	preview := f.preview(t)
	if len(preview.Issues) != 0 {
		t.Fatal(preview.Issues)
	}
	path, before := mcpActivationLauncher(t, f.historical, f.name, false)
	w := call(t, f.f.app.handler, "PUT", f.path, f.policyBody(t, &preview.Token), f.token, nil)
	// Source preview token hashes policy/changes, not transient issues. A
	// changed launcher is revalidated and rejected as Invalid, not stale-token.
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "untracked direct MCP entry") {
		t.Fatal(w.Body.String())
	}
	got, e := os.ReadFile(path)
	if e != nil || string(got) != string(before) {
		t.Fatal("stale preview wrote launcher", e)
	}
	assertMCPActivationPolicyUnchanged(t, f)
}
