package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmcp"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	transport "otto/internal/websocket"
)

type mcpFoundationFixture struct {
	store      *state.Store
	bus        *events.Bus
	manager    *sessionmanager.Manager
	foundation *mcpFoundation
	home, dir  string
}

func newMCPFoundationFixture(t *testing.T) *mcpFoundationFixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	store, err := featureFixtureStore(ctx, dir)
	if err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(events.DefaultCapacity)
	if err != nil {
		store.Close()
		t.Fatal(err)
	}
	home := t.TempDir()
	for _, query := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('foundation-owner','foundation-owner','synthetic','Owner',1,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('foundation-ws','Foundation','/outside/workspace','2026-01-01T00:00:00Z')`} {
		if _, err = store.Writer.Exec(query); err != nil {
			bus.Close()
			store.Close()
			t.Fatal(err)
		}
	}
	registry := meta.NewRegistry(nil, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(store), bus, registry, sessionmanager.Options{DataDir: dir, Home: home, IngestBase: "http://127.0.0.1:1", Isolated: true, Auth: auth.New(store)})
	foundation, err := newMCPFoundation(ctx, mcpFoundationOptions{Store: store, Events: bus, BootID: processBootID})
	if err != nil {
		bus.Close()
		store.Close()
		t.Fatal(err)
	}
	f := &mcpFoundationFixture{store, bus, manager, foundation, home, dir}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		manager.ShutdownForRestart(ctx)
		foundation.Close()
		bus.Close()
		store.Close()
	})
	return f
}
func (f *mcpFoundationFixture) row(t *testing.T, meta string) sessionmodel.Session {
	t.Helper()
	row, err := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: "foundation-ws", Kind: sessionmodel.Agent, Provider: "claude", Title: "Fixture", CWD: f.home, CreatedBy: "foundation-owner", Meta: json.RawMessage(meta)})
	if err != nil {
		t.Fatal(err)
	}
	return row
}
func TestMCPFoundationActualRestoreCheckpointAndCopy(t *testing.T) {
	f := newMCPFoundationFixture(t)
	row := f.row(t, `{}`)
	if f.foundation.bootRestore() != nil {
		t.Fatal("summary fabricated before actual recovery")
	}
	summary, err := f.foundation.restoreSessions(context.Background(), f.manager)
	if err != nil {
		t.Fatal(err)
	}
	if summary.Suspended != 1 || summary.KeptRunning != 0 {
		t.Fatal("actual dormant row not restored")
	}
	after, err := sessionsrepo.New(f.store).Get(context.Background(), row.ID)
	if err != nil || after.Status != sessionmodel.Reconnectable {
		t.Fatal("checkpoint did not follow actual RestoreAll effects")
	}
	snapshot := f.foundation.bootRestore()
	if snapshot == nil || snapshot.Suspended != 1 {
		t.Fatal("actual summary not published")
	}
	snapshot.Suspended = 999
	if f.foundation.bootRestore().Suspended != 1 {
		t.Fatal("borrowed snapshot mutation changed boot metadata")
	}
	// Source transport's first successful recorded summary wins. A later real
	// RestoreAll pass has no new suspended rows but cannot rewrite that checkpoint.
	_, err = f.foundation.restoreSessions(context.Background(), f.manager)
	if err != nil || f.foundation.bootRestore().Suspended != 1 {
		t.Fatal("source first successful checkpoint replaced")
	}
}
func TestMCPFoundationActualRecoveryFailureLeavesNoSnapshot(t *testing.T) {
	f := newMCPFoundationFixture(t)
	f.row(t, `{}`)
	if _, err := f.store.Writer.Exec(`CREATE TRIGGER fixture_recovery_failure BEFORE UPDATE OF status ON sessions BEGIN SELECT RAISE(ABORT,'fixture recovery failed'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.foundation.restoreSessions(context.Background(), f.manager); err == nil || f.foundation.bootRestore() != nil {
		t.Fatal("failed actual restore published fake summary")
	}
}
func TestMCPFoundationManagedReadOnlySourceAllowlistAndSIDOrder(t *testing.T) {
	f := newMCPFoundationFixture(t)
	readOnly := f.row(t, `{"read_only":true}`)
	mutable := f.row(t, `{"read_only":false}`)
	for _, tc := range []struct {
		method, template string
		managed, mcp     *string
		denied           bool
	}{
		{"POST", "/api/v1/mcp/otto-tools/invoke", &readOnly.ID, nil, false},
		{"POST", "/api/v1/workspaces/{id}/mcp-servers", &readOnly.ID, &mutable.ID, true},
		{"POST", "/api/v1/workspaces/{id}/mcp-servers", &mutable.ID, &readOnly.ID, false},
		{"GET", "/api/v1/mcp/servers/{id}", &readOnly.ID, nil, false},
		{"POST", "/api/v1/mcp/servers/{id}", nil, nil, false},
	} {
		r := httptest.NewRequest(tc.method, "http://owned/api/v1/mcp/servers/x", nil)
		err := f.foundation.managedWrite(r, auth.Context{ManagedSessionID: tc.managed, MCPSessionID: tc.mcp}, tc.template)
		if (err != nil) != tc.denied {
			t.Fatalf("source readonly method%s template%s denied%v err%v", tc.method, tc.template, tc.denied, err)
		}
	}
	missing := "missing"
	r := httptest.NewRequest("POST", "http://owned/api/v1/mcp/servers/x", nil)
	if f.foundation.managedWrite(r, auth.Context{ManagedSessionID: &missing}, "/api/v1/mcp/servers/{id}") == nil {
		t.Fatal("unreadable source session failed open")
	}
	corrupt := f.row(t, `{}`)
	if _, err := f.store.Writer.Exec(`UPDATE sessions SET created_at='invalid-source-timestamp' WHERE id=?`, corrupt.ID); err != nil {
		t.Fatal(err)
	}
	if f.foundation.managedWrite(r, auth.Context{ManagedSessionID: &corrupt.ID}, "/api/v1/mcp/servers/{id}") == nil {
		t.Fatal("corrupt source row failed open")
	}
}
func TestMCPFoundationActualApprovalScopesDoNotCrossClosedApps(t *testing.T) {
	a, b := newMCPFoundationFixture(t), newMCPFoundationFixture(t)
	subA, subB := a.bus.Subscribe(), b.bus.Subscribe()
	defer subA.Close()
	defer subB.Close()
	create := func(f *mcpFoundationFixture) {
		t.Helper()
		if _, err := mcprepo.NewApprovals(f.store).Create(context.Background(), mcp.NewApproval{Kind: "tool_call", Title: "synthetic approval", ArgsRedactedJSON: "{}"}); err != nil {
			t.Fatal(err)
		}
	}
	create(a)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	event, err := subA.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := event.(events.McpApprovalChanged); !ok {
		t.Fatal("actual approval did not reach own event bus")
	}
	if _, err = subB.TryRecv(); !errors.Is(err, events.ErrEmpty) {
		t.Fatal("approval crossed app stores")
	}
	a.foundation.Close()
	a.bus.Close()
	create(b)
	event, err = subB.Recv(ctx)
	if err != nil {
		t.Fatal("closed first app captured later approval", err)
	}
	if _, ok := event.(events.McpApprovalChanged); !ok {
		t.Fatal("wrong scoped event")
	}
}
func TestMCPFoundationSameBridgeActualAuthenticatedEventSocket(t *testing.T) {
	f := newMCPFoundationFixture(t)
	f.row(t, `{}`)
	if _, err := f.foundation.restoreSessions(context.Background(), f.manager); err != nil {
		t.Fatal(err)
	}
	tokens := auth.New(f.store)
	token, _, err := tokens.IssueAPIToken(context.Background(), "foundation-owner", nil)
	if err != nil {
		t.Fatal(err)
	}
	sockets, err := transport.NewEvents(transport.EventsConfig{Authenticator: tokens, Roles: access.NewRoleChecker(f.store), Owners: sessionOwners{sessionsrepo.New(f.store)}, Bus: f.bus, BootID: processBootID, UIBridge: f.foundation.bridge})
	if err != nil {
		t.Fatal(err)
	}
	defer sockets.Close()
	server := httptest.NewServer(sockets)
	defer server.Close()
	dialer := ws.Dialer{Subprotocols: []string{"otto-bearer", token}}
	conn, _, err := dialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(time.Second))
	if err = conn.WriteJSON(map[string]any{"type": "hello", "client_id": "owned", "window_id": "main", "pane": "main"}); err != nil {
		t.Fatal(err)
	}
	var ack map[string]any
	if err = conn.ReadJSON(&ack); err != nil {
		t.Fatal(err)
	}
	restore, _ := ack["boot_restore"].(map[string]any)
	if ack["type"] != "hello_ack" || ack["boot_id"] != processBootID || restore["suspended"] != float64(1) || !f.foundation.bridge.UserHasDocs("foundation-owner") {
		t.Fatal("events socket did not use exact shared bridge/recovery metadata")
	}
}
func TestMCPFoundationPostManagerBindsConcreteDependenciesAndCapturedFacts(t *testing.T) {
	f := newMCPFoundationFixture(t)
	artifacts := designhall.NewStore(f.store)
	launchers := sessionmcp.NewLaunchers(sessionmcp.LauncherOptions{TempDir: f.home, LookupEnv: capturedMCPLookup([]string{}, f.home), Executable: func() (string, error) { return "", errors.New("fixture helper unavailable") }})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("construction made fake selfcall") }))
	defer peer.Close()
	environment := []string{"HOME=/ambient/ignored", "PATH=/private/owned/bin"}
	options, err := f.foundation.hostOptions(mcpFoundationHostOptions{Manager: f.manager, Artifacts: artifacts, LegacyLaunchers: launchers, Home: f.home, BaseURL: peer.URL, Version: "owned-version", Environment: environment, Guard: f.foundation.managedWrite})
	if err != nil {
		t.Fatal(err)
	}
	if options.UIBridge != f.foundation.bridge || options.AgentPolicy != f.foundation.agents || options.Artifacts != artifacts || options.LegacyLaunchers != launchers || options.Repositories == nil || options.Home != f.home {
		t.Fatal("postmanager bound another capability graph")
	}
	environment[1] = "PATH=/mutated"
	if options.Environment[1] != "PATH=/private/owned/bin" {
		t.Fatal("host environment was not captured")
	}
	if _, err = f.foundation.hostOptions(mcpFoundationHostOptions{Artifacts: artifacts, LegacyLaunchers: launchers, Home: f.home, BaseURL: peer.URL, Version: "v", Environment: []string{}, Guard: f.foundation.managedWrite}); err == nil {
		t.Fatal("missing actual manager accepted")
	}
	if _, err = newMCPFoundation(context.Background(), mcpFoundationOptions{Store: f.store, Events: f.bus}); err == nil {
		t.Fatal("fake empty boot ID accepted")
	}
	if _, err = newMCPFoundation(context.Background(), mcpFoundationOptions{Events: f.bus, BootID: processBootID}); err == nil {
		t.Fatal("missing source store accepted")
	}
	f.foundation.Close()
	if _, err = f.foundation.restoreSessions(context.Background(), f.manager); err == nil {
		t.Fatal("closed foundation reentered restore")
	}
}
