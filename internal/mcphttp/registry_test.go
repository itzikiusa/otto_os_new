package mcphttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/state"
	"strings"
	"sync"
	"testing"
)

type fixtureSecrets struct {
	mu     sync.Mutex
	values map[string]string
}

func (s *fixtureSecrets) Get(k string) (string, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.values[k]
	return v, ok, nil
}
func (s *fixtureSecrets) Put(k, v string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[k] = v
	return nil
}
func (s *fixtureSecrets) Delete(k string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, k)
	return nil
}

type fixture struct {
	store   *state.Store
	handler *Handler
	tokens  map[string]string
	secrets *fixtureSecrets
}

func newFixture(t *testing.T) *fixture {
	return newFixtureWithCatalog(t, nil, nil)
}

func newFixtureWithCatalog(t *testing.T, project func(context.Context, []byte) ([]byte, bool), prepare func()) *fixture {
	t.Helper()
	ctx := context.Background()
	f := &fixture{tokens: map[string]string{}, secrets: &fixtureSecrets{values: map[string]string{}}}
	var err error
	f.store, err = mcpFeatureFixtures.Clone(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { f.store.Close() })
	for _, id := range []string{"root", "editor", "viewer", "outsider"} {
		if _, err = f.store.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?,'synthetic',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "root"); err != nil {
			t.Fatal(err)
		}
	}
	for _, q := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','fixture','/outside','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','editor','editor'),('ws','viewer','viewer')`, `INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('editor','mcp','admin'),('viewer','mcp','view'),('outsider','mcp','admin')`} {
		if _, err = f.store.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	repo := auth.New(f.store)
	for _, id := range []string{"root", "editor", "viewer", "outsider"} {
		token, _, err := repo.IssueAPIToken(ctx, id, nil)
		if err != nil {
			t.Fatal(err)
		}
		f.tokens[id] = token
	}
	f.mount(t, project, prepare)
	return f
}

func (f *fixture) mount(t *testing.T, project func(context.Context, []byte) ([]byte, bool), prepare func()) {
	t.Helper()
	ctx := context.Background()
	repo := auth.New(f.store)
	service, err := mcp.NewService(ctx, mcp.ServiceOptions{Store: f.store, Registry: mcprepo.NewRegistry(f.store), Tools: mcprepo.NewTools(f.store), Approvals: mcprepo.NewApprovals(f.store), Policies: mcprepo.NewPolicies(f.store), Allowlist: mcprepo.NewAllowlist(f.store), CallLog: mcprepo.NewCallLog(f.store), Secrets: f.secrets, ProjectProviderCatalog: project})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(service.Close)
	f.handler, err = New(Options{PrepareProviderCatalog: prepare, Store: f.store, Service: service, Secrets: f.secrets, Resolve: func(r *http.Request) (auth.Context, error) {
		return repo.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if err != nil {
		t.Fatal(err)
	}
}
func (f *fixture) request(t *testing.T, user, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, "http://fixture"+path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	response := httptest.NewRecorder()
	f.handler.ServeHTTP(response, req)
	return response
}
func createServer(t *testing.T, f *fixture) mcp.ServerDetail {
	t.Helper()
	response := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp/servers", `{"name":"fixture","command":"/outside/any/workspace/tool","secret_env":{"TOKEN":"synthetic-env"},"secret_headers":{"X-Key":"synthetic-header"}}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var value mcp.ServerDetail
	if err := json.Unmarshal(response.Body.Bytes(), &value); err != nil {
		t.Fatal(err)
	}
	return value
}
func TestSourceRegistryHTTPRealAuthOwnerAndSecretMaps(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	if server.Enabled || !server.HasSecret || len(server.SecretEnvKeys) != 1 || server.Command != "/outside/any/workspace/tool" {
		t.Fatal(server)
	}
	if response := f.request(t, "editor", "POST", "/api/v1/workspaces/ws/mcp/servers", `{"name":"other","command":"/outside/tool"}`); response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
	response := f.request(t, "root", "PATCH", "/api/v1/mcp/servers/"+server.ID, `{"secret_env":{"NEW":"synthetic-new"}}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	raw, ok, err := f.secrets.Get("mcp-" + server.ID)
	if err != nil || !ok {
		t.Fatal(err)
	}
	var blob map[string]map[string]string
	if err = json.Unmarshal([]byte(raw), &blob); err != nil || len(blob["env"]) != 1 || blob["env"]["NEW"] != "synthetic-new" || blob["headers"]["X-Key"] != "synthetic-header" {
		t.Fatal("omitted secret header map lost", err)
	}
	if strings.Contains(response.Body.String(), "synthetic-new") || strings.Contains(response.Body.String(), "synthetic-header") {
		t.Fatal("secret value returned")
	}
	// Supplying both maps is the source recovery path even for a corrupt blob.
	if err = f.secrets.Put("mcp-"+server.ID, "malformed"); err != nil {
		t.Fatal(err)
	}
	response = f.request(t, "root", "PATCH", "/api/v1/mcp/servers/"+server.ID, `{"secret_env":{},"secret_headers":{}}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	if err = json.Unmarshal(response.Body.Bytes(), &server); err != nil || !server.HasSecret {
		t.Fatal("control-plane empty maps retain source blob reference", err)
	}
}
func TestSourceRegistryHTTPVisibilityHidesConfigurationAndIDOR(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	ctx := context.Background()
	response := f.request(t, "viewer", "GET", "/api/v1/workspaces/ws/mcp/servers", "")
	if response.Code != 200 || strings.TrimSpace(response.Body.String()) != "[]" {
		t.Fatal(response.Code, response.Body.String())
	}
	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetLivePolicy(ctx, access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "view", SubjectKind: access.SubjectUser, SubjectID: "viewer", Effect: access.Allow, Operations: []string{"discover", "invoke"}, GrantableOperations: []string{}})
	if _, err = repo.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
	response = f.request(t, "viewer", "GET", "/api/v1/workspaces/ws/mcp/servers", "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var rows []mcp.ServerDetail
	if err = json.Unmarshal(response.Body.Bytes(), &rows); err != nil || len(rows) != 1 || rows[0].Command != "" || rows[0].URL != nil || rows[0].HasSecret || len(rows[0].SecretEnvKeys) != 0 || rows[0].HealthError != nil {
		t.Fatal("public projection leaked configuration", err)
	}
	response = f.request(t, "outsider", "GET", "/api/v1/mcp/servers/"+server.ID, "")
	if response.Code != 403 {
		t.Fatal("cross-workspace IDOR", response.Code, response.Body.String())
	}
	response = f.request(t, "viewer", "GET", "/api/v1/mcp/policies", "")
	if response.Code != 403 {
		t.Fatal("source policy reads require MCPAdmin", response.Code, response.Body.String())
	}
	response = f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp/servers", `{"name":"n","command":"x","env":{"A-B":"invalid"}}`)
	if response.Code != 400 {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestSourceHTTPInvokeUsesOnlyReachableWorkspace(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	ctx := context.Background()
	registry := mcprepo.NewRegistry(f.store)
	if hasScope, err := registry.HasWorkspaceScope(ctx); err != nil || !hasScope {
		t.Fatal("the mounted source fixture requires the adopted workspace scope schema", err)
	}
	on := true
	if _, err := registry.Update(ctx, server.ID, mcprepo.ServerPatch{Enabled: &on}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('other','other','/outside/other','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	if err := mcprepo.NewTools(f.store).UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{{Name: "read_items", RiskLabel: "read", InjectionRisk: "low", InputSchema: map[string]any{}, Annotations: map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	if err := mcprepo.NewAllowlist(f.store).ReplaceForWorkspace(ctx, "ws", []mcp.NewAllowlistEntry{{ServerID: server.ID, Mode: "deny"}}, "root"); err != nil {
		t.Fatal(err)
	}
	serverPath := "/api/v1/mcp/servers/" + server.ID
	invoke := serverPath + "/tools/read_items/invoke"
	for _, body := range []string{`{"dry_run":true}`, `{"dry_run":true,"workspace_id":"ws"}`} {
		response := f.request(t, "root", "POST", invoke, body)
		var outcome mcp.InvokeOutcome
		if err := json.Unmarshal(response.Body.Bytes(), &outcome); err != nil || response.Code != 200 ||
			outcome.Executed || outcome.Decision != "denied" || outcome.Reason == nil || *outcome.Reason != "workspace allowlist denies this tool" {
			t.Fatal("home workspace allowlist was bypassed", response.Code, response.Body.String(), err)
		}
	}
	assertAudit := func(wantShared int) {
		t.Helper()
		var total, home, shared int
		err := f.store.Reader.QueryRowContext(ctx, `SELECT count(*),
			count(CASE WHEN workspace_id='ws' AND decision='denied' THEN 1 END),
			count(CASE WHEN workspace_id='other' AND decision='dry_run' THEN 1 END)
			FROM mcp_call_log WHERE server_id=? AND tool='read_items'`, server.ID).Scan(&total, &home, &shared)
		if err != nil || total != 2+wantShared || home != 2 || shared != wantShared || f.handler.options.Service.PooledClients() != 0 {
			t.Fatal("CP9 attributed work outside the admitted workspace or opened a provider", total, home, shared, err)
		}
	}
	const explicitOther = `{"dry_run":true,"workspace_id":"other"}`
	rejectOther := func() {
		t.Helper()
		response := f.request(t, "root", "POST", invoke, explicitOther)
		if response.Code != 403 || !strings.Contains(response.Body.String(), "this MCP server is not available in that workspace") {
			t.Fatal("unavailable workspace bypassed admission", response.Code, response.Body.String())
		}
	}
	rejectOther()
	assertAudit(0)
	editShare := func(body string) {
		t.Helper()
		response := f.request(t, "root", "PATCH", serverPath, body)
		if response.Code != 200 {
			t.Fatal("owner could not update server reach", response.Code, response.Body.String())
		}
	}
	editShare(`{"shared_workspace_ids":["other"]}`)
	response := f.request(t, "root", "POST", invoke, explicitOther)
	var outcome mcp.InvokeOutcome
	if err := json.Unmarshal(response.Body.Bytes(), &outcome); err != nil || response.Code != 200 ||
		outcome.Executed || outcome.Decision != "dry_run" || !outcome.DryRun {
		t.Fatal("explicit share did not use the destination workspace instead of the home deny", response.Code, response.Body.String(), err)
	}
	assertAudit(1)
	editShare(`{"shared_workspace_ids":[]}`)
	rejectOther()
	assertAudit(1)
}

// The shipped Settings form submits transport:"sse". Keep the wire kind and
// existing credential reference when the paused row is reopened from SQLite.
func TestSourceRegistryHTTPLegacySSESaveShareAndReopen(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	ctx := context.Background()
	const library = "/api/v1/workspaces/ws/mcp/servers"
	const endpoint = "http://127.0.0.1:1/fixture-events"
	const create = `{"name":"Legacy event stream","transport":"sse","url":"` + endpoint + `","headers":{"X-Fixture":"plain"},"secret_headers":{"X-Fixture-Secret":"inert-sse-sentinel"},"enabled":false}`
	response := f.request(t, "root", http.MethodPost, library, create)
	var saved mcp.ServerDetail
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &saved) != nil ||
		saved.ID == "" || saved.Transport != "sse" || saved.URL == nil || *saved.URL != endpoint ||
		saved.Enabled || !saved.HasSecret || strings.Contains(response.Body.String(), "inert-sse-sentinel") {
		t.Fatalf("CP2 did not save a paused SSE server, status=%d", response.Code)
	}
	if response = f.request(t, "editor", http.MethodPost, library, create); response.Code != http.StatusForbidden {
		t.Fatalf("non-owner SSE create status=%d", response.Code)
	}
	if response = f.request(t, "root", http.MethodPost, library, `{"name":"Missing URL","transport":"sse"}`); response.Code != http.StatusBadRequest ||
		!strings.Contains(response.Body.String(), "sse server requires a url") {
		t.Fatalf("SSE URL validation status=%d", response.Code)
	}
	path := "/api/v1/mcp/servers/" + saved.ID
	for _, query := range []string{
		`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('shared','shared fixture','/fixture/shared','2026-01-01T00:00:00Z')`,
		`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('shared','outsider','viewer')`,
	} {
		if _, err := f.store.Writer.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	if response = f.request(t, "outsider", http.MethodGet, path, ""); response.Code != http.StatusForbidden {
		t.Fatalf("unshared SSE detail status=%d", response.Code)
	}
	if response = f.request(t, "root", http.MethodPatch, path, `{"shared_workspace_ids":["shared"],"enabled":false}`); response.Code != http.StatusOK {
		t.Fatalf("owner SSE share status=%d", response.Code)
	}
	resources := access.NewResourceAccessRepo(f.store)
	policy, err := resources.GetLivePolicy(ctx, access.MCPServer, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{
		ID: "fixture-discover", SubjectKind: access.SubjectUser, SubjectID: "outsider",
		Effect: access.Allow, Operations: []string{"discover"}, GrantableOperations: []string{},
	})
	if _, err = resources.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}

	for _, change := range []struct {
		body    string
		enabled bool
	}{{`{"enabled":true}`, true}, {`{"enabled":false}`, false}} {
		reply := f.request(t, "root", http.MethodPatch, path, change.body)
		var updated mcp.ServerDetail
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &updated) != nil ||
			updated.ID != saved.ID || updated.Transport != "sse" || updated.Enabled != change.enabled ||
			f.handler.options.Service.PooledClients() != 0 {
			t.Fatalf("SSE toggle changed saved identity or started transport, status=%d", reply.Code)
		}
	}

	// Open the identical fixture, with saved HTTP tokens, through a fresh
	// store, service and handler. The fixture secret store stays independent.
	var seq int
	var schema, dbPath string
	if err = f.store.Reader.QueryRowContext(ctx, "PRAGMA database_list").Scan(&seq, &schema, &dbPath); err != nil ||
		schema != "main" || dbPath == "" {
		t.Fatal("could not locate the disposable saved database", err)
	}
	f.handler.options.Service.Close()
	if err = f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.store, err = state.Open(ctx, dbPath)
	if err != nil {
		t.Fatal(err)
	}
	f.mount(t, nil, nil)
	assertDetail := func(user string, shared bool) {
		t.Helper()
		reply := f.request(t, user, http.MethodGet, path, "")
		var detail struct {
			Server mcp.ServerDetail `json:"server"`
		}
		if reply.Code != http.StatusOK || json.Unmarshal(reply.Body.Bytes(), &detail) != nil ||
			detail.Server.ID != saved.ID || detail.Server.Enabled || detail.Server.Transport != "sse" ||
			strings.Contains(reply.Body.String(), "inert-sse-sentinel") {
			t.Fatalf("saved SSE row did not reopen for %s, status=%d", user, reply.Code)
		}
		server := detail.Server
		if shared {
			if server.URL != nil || server.HasSecret || len(server.Headers) != 0 || len(server.SecretHeaderKeys) != 0 {
				t.Fatal("shared SSE view exposed home configuration")
			}
		} else if server.URL == nil || *server.URL != endpoint || !server.HasSecret ||
			server.Headers["X-Fixture"] != "plain" || len(server.SecretHeaderKeys) != 1 ||
			server.SecretHeaderKeys[0] != "X-Fixture-Secret" || len(server.SharedWorkspaceIDs) != 1 ||
			server.SharedWorkspaceIDs[0] != "shared" {
			t.Fatal("owner SSE settings or share changed on reopen")
		}
	}
	assertDetail("root", false)
	assertDetail("outsider", true)
	// Guard against even an accidental dial in these negative probes. Both
	// provider operations must reject or return disabled before secret lookup.
	f.secrets.mu.Lock()
	credential, found := f.secrets.values["mcp-"+saved.ID]
	delete(f.secrets.values, "mcp-"+saved.ID)
	f.secrets.mu.Unlock()
	if !found {
		t.Fatal("fixture credential missing before no-dispatch controls")
	}
	t.Cleanup(func() { _ = f.secrets.Put("mcp-"+saved.ID, credential) })
	if response = f.request(t, "outsider", http.MethodPost, path+"/discover", ""); response.Code != http.StatusForbidden {
		t.Fatalf("shared Viewer SSE discovery status=%d", response.Code)
	}
	if response = f.request(t, "root", http.MethodPost, path+"/health", ""); response.Code != http.StatusOK ||
		!strings.Contains(response.Body.String(), `"health_status":"disabled"`) || f.handler.options.Service.PooledClients() != 0 {
		t.Fatalf("paused SSE row opened a provider or reported non-disabled, status=%d", response.Code)
	}
	var ref string
	if err := f.store.Reader.QueryRowContext(ctx, "SELECT secret_ref FROM mcp_servers WHERE id=?", saved.ID).Scan(&ref); err != nil ||
		ref != "mcp-"+saved.ID {
		t.Fatal("saved SQLite header reference changed", err)
	}
	if !strings.Contains(credential, "inert-sse-sentinel") {
		t.Fatal("existing saved header content was lost")
	}
}

func TestMountedServerDeleteKeepsSavedSecretIfRegistryRejects(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	server := createServer(t, f)
	path := "/api/v1/mcp/servers/" + server.ID
	ref := "mcp-" + server.ID
	original, found, err := f.secrets.Get(ref)
	if err != nil || !found || original == "" {
		t.Fatal("synthetic saved credential missing")
	}
	ctx := context.Background()
	tools := mcprepo.NewTools(f.store)
	if err := tools.UpsertDiscovered(ctx, server.ID, []mcp.DiscoveredTool{{Name: "inert", RiskLabel: "read",
		InjectionRisk: "low", InputSchema: map[string]any{}, Annotations: map[string]any{}}}); err != nil {
		t.Fatal(err)
	}
	if response := f.request(t, "viewer", http.MethodDelete, path, ""); response.Code != http.StatusForbidden {
		t.Fatalf("unconfigured caller delete status=%d", response.Code)
	}
	if _, err := f.store.Writer.Exec(`CREATE TRIGGER fixture_reject_mcp_delete
		BEFORE DELETE ON mcp_servers BEGIN SELECT RAISE(ABORT, 'fixture refused server deletion'); END`); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, "root", http.MethodDelete, path, "")
	if response.Code != http.StatusInternalServerError || !strings.Contains(response.Body.String(), "fixture refused server deletion") {
		t.Fatalf("mounted delete did not reach the SQLite fault, status=%d", response.Code)
	}
	if current, stillFound, err := f.secrets.Get(ref); err != nil || !stillFound || current != original {
		t.Fatal("a rejected server deletion removed its original synthetic credential")
	}
	response = f.request(t, "root", http.MethodGet, path, "")
	var detail struct {
		Server mcp.ServerDetail `json:"server"`
		Tools  []mcp.Tool       `json:"tools"`
	}
	if response.Code != http.StatusOK || json.Unmarshal(response.Body.Bytes(), &detail) != nil ||
		detail.Server.ID != server.ID || !detail.Server.HasSecret || len(detail.Tools) != 1 ||
		detail.Tools[0].Name != "inert" || strings.Contains(response.Body.String(), "synthetic-header") {
		t.Fatal("failed delete changed the visible saved server or tool")
	}
	if _, err := f.store.Writer.Exec("DROP TRIGGER fixture_reject_mcp_delete"); err != nil {
		t.Fatal(err)
	}
	if response = f.request(t, "root", http.MethodDelete, path, ""); response.Code != http.StatusNoContent {
		t.Fatalf("ordinary delete did not recover after fault removal, status=%d", response.Code)
	}
	if _, stillFound, err := f.secrets.Get(ref); err != nil || stillFound {
		t.Fatal("successful deletion did not remove the synthetic credential")
	}
	if response = f.request(t, "root", http.MethodGet, path, ""); response.Code != http.StatusNotFound {
		t.Fatalf("deleted server detail status=%d", response.Code)
	}
	if rows, err := tools.ListForServer(ctx, server.ID); err != nil || len(rows) != 0 {
		t.Fatal("successful deletion did not retire the saved tool", err)
	}
}
