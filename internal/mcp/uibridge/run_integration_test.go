package uibridge_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectioncmd"
	"otto/internal/connectionshttp"
	"otto/internal/connectionsrepo"
	"otto/internal/events"
	"otto/internal/mcp/agentrefs"
	"otto/internal/mcp/selfcall"
	"otto/internal/mcp/uibridge"
	"otto/internal/mcphttp"
	"otto/internal/netguard"
	"otto/internal/orderedjson"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sourcehttp"
	"otto/internal/state"
	"otto/internal/websocket"
	"otto/internal/workspacehttp"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	ws "github.com/gorilla/websocket"
)

type runOwners struct{ repo *sessionsrepo.Repo }

func (o runOwners) SessionOwner(ctx context.Context, id string) (*string, error) {
	s, e := o.repo.Get(ctx, id)
	if e != nil {
		return nil, e
	}
	return &s.CreatedBy, nil
}

type runObserved struct {
	token, path string
	credential  auth.Context
	body        []byte
	err         error
}
type runFixture struct {
	observed            chan runObserved
	store               *state.Store
	authority           *auth.Repo
	manager             *sessionmanager.Manager
	bridge              *uibridge.Bridge
	bus                 *events.Bus
	service             *uibridge.RunService
	server              *httptest.Server
	person, managed     string
	caller              auth.Context
	factories, cleanups atomic.Int32
}

func newRunFixture(t *testing.T) *runFixture {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "ui-run.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u','u','synthetic','U',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','Workspace','/outside','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','u','editor')`, `INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('u','agents','edit')`, `INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('s','ws','agent','shell','Fixture','idle','/outside','u','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{"client_id":"dev"}')`} {
		if _, e := store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	bus, e := events.NewBus(64)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	manager := sessionmanager.New(sessionsrepo.New(store), bus, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Isolated: true})
	authority := auth.New(store)
	person, _, e := authority.IssueAPIToken(ctx, "u", nil)
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := authority.IssueSessionAPIToken(ctx, "u", "s")
	if e != nil {
		t.Fatal(e)
	}
	credential, e := authority.Authenticate(ctx, managed)
	if e != nil {
		t.Fatal(e)
	}
	bridge, e := uibridge.New(uibridge.Options{BootID: "actual-run-fixture", BootRestore: func() *uibridge.BootRestore { return &uibridge.BootRestore{KeptRunning: 1} }})
	if e != nil {
		t.Fatal(e)
	}
	resolve := func(r *http.Request) (auth.Context, error) {
		return authority.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}
	guard := func(r *http.Request, _ auth.Context, _ string) error { return r.Context().Err() }
	ui, e := mcphttp.NewUI(mcphttp.UIOptions{Store: store, Bridge: bridge, Sessions: manager, Resolve: resolve, Guard: guard})
	if e != nil {
		t.Fatal(e)
	}
	workspace, e := workspacehttp.New(workspacehttp.Options{Repo: workspaces.New(store), Resolve: resolve, Policy: workspacehttp.NewPolicy(store, workspacehttp.RequestGuard(guard)), Home: func() (string, bool) { return t.TempDir(), true }})
	if e != nil {
		t.Fatal(e)
	}
	connections, e := connectionshttp.New(connectionshttp.Options{Repo: connectionsrepo.New(store), Secrets: secrets.NewFileStore(t.TempDir()), Policy: connectionshttp.NewPolicy(store), Resolve: resolve, Validate: connectioncmd.Validate})
	if e != nil {
		t.Fatal(e)
	}
	observed := make(chan runObserved, 16)
	sockets, e := websocket.NewEvents(websocket.EventsConfig{Authenticator: authority, Roles: access.NewRoleChecker(store), Owners: runOwners{sessionsrepo.New(store)}, Bus: bus, BootID: "actual-run-fixture", UIBridge: bridge})
	if e != nil {
		t.Fatal(e)
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/v1/connections/") && r.Method == "POST" && r.Header.Get("X-Otto-Agent") == "mcp-outward" {
			raw, e := io.ReadAll(r.Body)
			r.Body.Close()
			r.Body = io.NopCloser(bytes.NewReader(raw))
			token := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
			credential, authError := authority.Authenticate(r.Context(), token)
			if e != nil {
				authError = e
			}
			observed <- runObserved{token: token, path: r.URL.Path, credential: credential, body: raw, err: authError}
		}
		if r.URL.Path == "/ws/events" {
			sockets.ServeHTTP(w, r)
		} else if ui.Handles(r) {
			ui.ServeHTTP(w, r)
		} else if strings.HasSuffix(r.URL.Path, "/connections") || strings.HasPrefix(r.URL.Path, "/api/v1/connections/") {
			connections.ServeHTTP(w, r)
		} else if strings.HasPrefix(r.URL.Path, "/api/v1/workspaces") {
			workspace.ServeHTTP(w, r)
		} else {
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(sockets.Close)
	cache, e := selfcall.New(ctx, selfcall.Options{Store: store, Auth: authority})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(cache.Close)
	pool, e := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: time.Minute})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.CloseIdleConnections)
	refs, e := agentrefs.NewService(agentrefs.Options{Cache: cache, Client: &http.Client{Transport: pool, CheckRedirect: netguard.SourceRedirectPolicy}, BaseURL: server.URL, Sessions: manager})
	if e != nil {
		t.Fatal(e)
	}
	f := &runFixture{store: store, authority: authority, manager: manager, bridge: bridge, bus: bus, server: server, person: person, managed: managed, caller: credential, observed: observed}
	factory := func(timeout time.Duration) (*http.Client, func(), error) {
		f.factories.Add(1)
		p, e := sourcehttp.New(sourcehttp.ConnectionFactory(&http.Transport{DisableCompression: true}), sourcehttp.Options{IdleTimeout: 90 * time.Second})
		if e != nil {
			return nil, nil, e
		}
		return &http.Client{Transport: p, Timeout: timeout, CheckRedirect: netguard.SourceRedirectPolicy}, func() { f.cleanups.Add(1); p.CloseIdleConnections() }, nil
	}
	f.service, e = uibridge.NewRunService(uibridge.RunOptions{Bridge: bridge, Sessions: manager, Refs: refs, Auth: authority, Events: bus, BaseURL: server.URL, NewHeadlessClient: factory})
	if e != nil {
		t.Fatal(e)
	}
	return f
}
func runValue(t *testing.T, s string) any {
	t.Helper()
	v, e := orderedjson.Decode([]byte(s))
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func (f *runFixture) post(t *testing.T, path string, value any, conn string) int {
	t.Helper()
	raw, e := orderedjson.Marshal(value)
	if e != nil {
		t.Fatal(e)
	}
	r, e := http.NewRequest("POST", f.server.URL+"/api/v1"+path, strings.NewReader(string(raw)))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+f.person)
	if conn != "" {
		r.Header.Set("X-Otto-Ui-Conn", conn)
	}
	resp, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		t.Fatalf("human UI API %s got%d %s", path, resp.StatusCode, body)
	}
	return resp.StatusCode
}
func (f *runFixture) window(t *testing.T, module string) (*ws.Conn, string) {
	t.Helper()
	d := ws.Dialer{Subprotocols: []string{"otto-bearer", f.person}}
	c, _, e := d.Dial("ws"+strings.TrimPrefix(f.server.URL, "http")+"/ws/events", nil)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { c.Close() })
	if e := c.WriteJSON(map[string]any{"type": "hello", "client_id": "dev", "window_id": "window", "pane": "main", "module": module, "capabilities": []string{"open", "state", "db_run_query"}}); e != nil {
		t.Fatal(e)
	}
	ack := socketRead(t, c)
	if ack["type"] != "hello_ack" {
		t.Fatal("not real registry ack")
	}
	return c, ack["conn_id"].(string)
}
func socketRead(t *testing.T, c *ws.Conn) map[string]any {
	t.Helper()
	c.SetReadDeadline(time.Now().Add(3 * time.Second))
	var v map[string]any
	if e := c.ReadJSON(&v); e != nil {
		t.Fatal(e)
	}
	return v
}

type runResult struct {
	value any
	err   error
}

func assertUI(t *testing.T, e error, code, contains string) {
	t.Helper()
	var ui uibridge.UIError
	if !errors.As(e, &ui) || ui.Code != code || !strings.Contains(ui.Message, contains) {
		t.Fatalf("got%v want%s containing%q", e, code, contains)
	}
}
func TestRunServiceActualGrantHTTPAndTargetWebSocketRoundTrip(t *testing.T) {
	f := newRunFixture(t)
	socket, conn := f.window(t, "connections")
	sub := f.bus.Subscribe()
	defer sub.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan runResult, 1)
	go func() {
		v, e := f.service.Run(ctx, f.caller, "ui_db_run_query", map[string]any{"tab_id": "t"})
		done <- runResult{v, e}
	}()
	for {
		event, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if request, ok := event.(events.UiControlRequested); ok {
			if request.UserID != "u" || request.SessionID != "s" || request.Command != "db_run_query" {
				t.Fatal("request authority or catalog metadata wrong")
			}
			break
		}
	}
	if f.post(t, "/sessions/s/ui-control", map[string]any{"enabled": true}, "") != 200 {
		t.Fatal("grant")
	}
	command := socketRead(t, socket)
	for command["type"] != "ui_command" {
		if command["type"] != "ui_control_requested" && command["type"] != "session_meta_updated" {
			t.Fatalf("unexpected owner event: %v", command["type"])
		}
		command = socketRead(t, socket)
	}
	if command["type"] != "ui_command" || command["command"] != "db_run_query" {
		t.Fatal(command)
	}
	rows := make([]any, 251)
	for i := range rows {
		rows[i] = []any{i}
	}
	reply := map[string]any{"ok": true, "result": map[string]any{"rows": rows, "password": "synthetic-only"}}
	if f.post(t, "/ui/commands/"+command["id"].(string)+"/result", reply, conn) != 204 {
		t.Fatal("reply")
	}
	select {
	case out := <-done:
		if out.err != nil {
			t.Fatal(out.err)
		}
		v := out.value.(*orderedjson.Object)
		visible, _ := v.Get("ui_visible")
		items, _ := v.Get("rows")
		count, _ := v.Get("rows_truncated")
		password, _ := v.Get("password")
		if visible != true || len(items.([]any)) != 200 || count != 251 || password != "[redacted]" {
			t.Fatal("source result shaping lost")
		}
	case <-ctx.Done():
		t.Fatal("agent UI call not completed")
	}
	if f.factories.Load() != 0 {
		t.Fatal("direct visible call invented a headless token/client")
	}
}
func TestRunServiceSourceValidationAndNoWindowGrantOrdering(t *testing.T) {
	f := newRunFixture(t)
	ctx := context.Background()
	_, e := f.service.Run(ctx, f.caller, "ui_nope", nil)
	assertUI(t, e, "not_found", "unknown UI command")
	person, e := f.authority.Authenticate(ctx, f.person)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.service.Run(ctx, person, "ui_state", nil)
	assertUI(t, e, "forbidden", "no session")
	_, e = f.service.Run(ctx, f.caller, "ui_db_run_query", runValue(t, `{"sql":"x"}`))
	assertUI(t, e, "invalid_args", "unknown argument 'sql'")
	_, e = f.service.Run(ctx, f.caller, "ui_state", nil)
	assertUI(t, e, "pending_grant", "no Otto window is open")
	f.post(t, "/sessions/s/ui-control", map[string]any{"enabled": true}, "")
	v, e := f.service.Run(ctx, f.caller, "ui_state", nil)
	if e != nil {
		t.Fatal(e)
	}
	object := v.(*orderedjson.Object)
	visible, _ := object.Get("ui_visible")
	docs, _ := object.Get("documents")
	if visible != false || len(docs.([]any)) != 0 {
		t.Fatal("actual headless presence wrong")
	}
	_, e = f.service.Run(ctx, f.caller, "ui_db_run_query", runValue(t, `{"tab_id":"only-in-window"}`))
	assertUI(t, e, "no_ui_client", "connection_id")
	f.post(t, "/sessions/s/ui-control", map[string]any{"enabled": false}, "")
	_, e = f.service.Run(ctx, f.caller, "ui_state", nil)
	assertUI(t, e, "pending_grant", "declined or stopped")
	if f.factories.Load() != 0 {
		t.Fatal("nonexecuting branch minted HTTP capability")
	}
}
func TestRunServiceActualGrantDenialAndCallerCancellation(t *testing.T) {
	for _, deny := range []bool{true, false} {
		t.Run(map[bool]string{true: "denied", false: "caller-canceled"}[deny], func(t *testing.T) {
			f := newRunFixture(t)
			f.window(t, "connections")
			sub := f.bus.Subscribe()
			defer sub.Close()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan error, 1)
			go func() { _, e := f.service.Run(ctx, f.caller, "ui_state", nil); done <- e }()
			wait, cancelWait := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancelWait()
			for {
				event, e := sub.Recv(wait)
				if e != nil {
					t.Fatal(e)
				}
				if _, ok := event.(events.UiControlRequested); ok {
					break
				}
			}
			if deny {
				f.post(t, "/sessions/s/ui-control", map[string]any{"enabled": false}, "")
			} else {
				cancel()
			}
			select {
			case e := <-done:
				if deny {
					assertUI(t, e, "pending_grant", "declined it")
				} else if !errors.Is(e, context.Canceled) {
					t.Fatal(e)
				}
			case <-wait.Done():
				t.Fatal("grant waiter did not terminate")
			}
		})
	}
}

func seedRunConnection(t *testing.T, f *runFixture, name string) connectionsrepo.Connection {
	t.Helper()
	_, e := f.store.Writer.Exec(`INSERT OR IGNORE INTO user_feature_grants(user_id,feature,capability) VALUES('u','connections','view')`)
	if e != nil {
		t.Fatal(e)
	}
	workspace := "ws"
	c, e := connectionsrepo.New(f.store).Create(context.Background(), connectionsrepo.NewConnection{WorkspaceID: &workspace, Name: name, Kind: connectionsrepo.Postgres, Params: json.RawMessage(`{"host":"fixture.invalid","port":5432,"user":"u"}`), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = access.NewResourceAccessRepo(f.store).InitializeOwnerPolicy(context.Background(), access.Connection, c.ID, "u", []string{"discover", "configure", "db_query"}, nil, access.AccessActor{RealUserID: "u"})
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func TestRunServiceActualDirectoryAndHeadlessNativeFailureUsesFreshOwnerToken(t *testing.T) {
	f := newRunFixture(t)
	connection := seedRunConnection(t, f, "İstanbul database")
	f.post(t, "/sessions/s/ui-control", map[string]any{"enabled": true}, "")
	v, e := f.service.Run(context.Background(), f.caller, "ui_db_list_connections", runValue(t, `{"query":"i̇stanbul"}`))
	if e != nil {
		t.Fatal(e)
	}
	items, _ := v.(*orderedjson.Object).Get("items")
	if len(items.([]any)) != 1 {
		raw, _ := orderedjson.Marshal(v)
		t.Fatalf("source Unicode case expansion filter lost actual row: %s", raw)
	}
	tokens := map[string]bool{}
	for i := 0; i < 2; i++ {
		_, e = f.service.Run(context.Background(), f.caller, "ui_db_run_query", runValue(t, `{"connection_id":"İstanbul database","statement":"  SELECT synthetic  ","database":" fixture "}`))
		assertUI(t, e, "not_found", "404 Not Found")
		observation := <-f.observed
		if observation.err != nil || observation.credential.EffectiveUser.ID != "u" || observation.credential.ManagedSessionID != nil || observation.credential.MCPOnly || observation.credential.MCPSessionID != nil {
			t.Fatal("headless did not use actual person authority")
		}
		if observation.path != "/api/v1/connections/"+connection.ID+"/db/mcp-query" {
			t.Fatal("friendly reference was not resolved before dispatch")
		}
		body := runValue(t, string(observation.body)).(*orderedjson.Object)
		statement, _ := body.Get("statement")
		node, _ := body.Get("node")
		limit, _ := body.Get("max_rows")
		if statement != "  SELECT synthetic  " || node != "db: fixture " || limit != json.Number("200") {
			t.Fatal("headless request changed source fields")
		}
		if tokens[observation.token] {
			t.Fatal("headless self-call reused cached token")
		}
		tokens[observation.token] = true
		if _, e := f.authority.Authenticate(context.Background(), observation.token); e == nil {
			t.Fatal("owned UI token remained usable after response")
		}
	}
	if f.factories.Load() != 2 || f.cleanups.Load() != 2 {
		t.Fatal("headless client ownership not paired per call")
	}
}
func TestRunServiceActualReferenceAuthorizationFailurePrecedesWindowDispatch(t *testing.T) {
	f := newRunFixture(t)
	seedRunConnection(t, f, "Private fixture")
	f.post(t, "/sessions/s/ui-control", map[string]any{"enabled": true}, "")
	f.window(t, "connections")
	if _, e := f.store.Writer.Exec(`DELETE FROM workspace_members WHERE user_id='u'`); e != nil {
		t.Fatal(e)
	}
	_, e := f.service.Run(context.Background(), f.caller, "ui_db_run_query", runValue(t, `{"connection_id":"Private fixture","statement":"SELECT synthetic"}`))
	assertUI(t, e, "not_found", "connection")
	if f.factories.Load() != 0 {
		t.Fatal("reference denial reached headless execution")
	}
}
func TestRunServiceActualOpenReadinessAndOpenFailure(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "opened-ready", true: "open-failed"}[fail], func(t *testing.T) {
			f := newRunFixture(t)
			f.post(t, "/sessions/s/ui-control", map[string]any{"enabled": true}, "")
			shell, conn := f.window(t, "home")
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			done := make(chan runResult, 1)
			go func() {
				v, e := f.service.Run(ctx, f.caller, "ui_db_run_query", runValue(t, `{"tab_id":"t"}`))
				done <- runResult{v, e}
			}()
			open := socketRead(t, shell)
			if open["type"] != "ui_command" || open["command"] != "open" {
				t.Fatal("did not issue source open command")
			}
			args := open["args"].(map[string]any)
			if args["module"] != "connections" || args["route"] != "database" || args["placement"] != "side" {
				t.Fatal("open source target changed", args)
			}
			reply := map[string]any{"ok": true, "result": nil}
			if fail {
				reply = map[string]any{"ok": false, "error": map[string]any{"code": "forbidden", "message": "fixture user declined open"}}
			}
			f.post(t, "/ui/commands/"+open["id"].(string)+"/result", reply, conn)
			if !fail {
				view, viewConn := f.window(t, "connections")
				command := socketRead(t, view)
				if command["command"] != "db_run_query" {
					t.Fatal("command never reached newly ready document")
				}
				f.post(t, "/ui/commands/"+command["id"].(string)+"/result", map[string]any{"ok": true, "result": map[string]any{"ready": true}}, viewConn)
			}
			select {
			case result := <-done:
				if fail {
					assertUI(t, result.err, "forbidden", "declined open")
				} else if result.err != nil {
					t.Fatal(result.err)
				}
			case <-ctx.Done():
				t.Fatal("open/ready did not join")
			}
			if f.factories.Load() != 0 {
				t.Fatal("open path silently fell back headless")
			}
		})
	}
}

func TestRunServiceSessionAndPinAuthorityPrecedesGrant(t *testing.T) {
	f := newRunFixture(t)
	missing := "missing"
	credential := f.caller
	credential.ManagedSessionID = &missing
	_, e := f.service.Run(context.Background(), credential, "ui_state", nil)
	assertUI(t, e, "not_found", "calling session no longer exists")
	credential = f.caller
	credential.EffectiveUser.ID = "someone-else"
	_, e = f.service.Run(context.Background(), credential, "ui_state", nil)
	assertUI(t, e, "forbidden", "session owner's own")
	credential = f.caller
	other := "different-workspace"
	credential.MCPScope = &auth.MCPScope{WorkspaceID: &other}
	credential.MCPSessionID = &missing
	_, e = f.service.Run(context.Background(), credential, "ui_state", nil)
	assertUI(t, e, "forbidden", "scoped to workspace 'different-workspace'")
	// Managed session wins over the conflicting MCP session, as source UI requires.
	workspace := "ws"
	credential.MCPScope.WorkspaceID = &workspace
	_, e = f.service.Run(context.Background(), credential, "ui_state", nil)
	assertUI(t, e, "pending_grant", "no Otto window is open")
	if f.factories.Load() != 0 {
		t.Fatal("authority/grant refusal issued a headless HTTP capability")
	}
}
