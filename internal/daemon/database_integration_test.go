package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/connectionsrepo"
	"otto/internal/dbdrivers/testwire"
	"otto/internal/hostguard"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/sqlast"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func databaseWorkerFixture(t *testing.T) string {
	t.Helper()
	// go test runs from internal/daemon, including when built with -trimpath.
	path, err := filepath.Abs(filepath.Join("..", "..", ".cache", "rust", "sql-ast", "debug", "otto-sql-ast"))
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(path); err != nil || !st.Mode().IsRegular() {
		t.Fatalf("explicit actual syntax worker unavailable %s: %v", path, err)
	}
	return path
}

type databaseHeldQuery struct{ started, stopped chan struct{} }

func databaseRedisPeer(t *testing.T) (*testwire.Server, *atomic.Int32, *databaseHeldQuery) {
	t.Helper()
	reads := &atomic.Int32{}
	held := &databaseHeldQuery{make(chan struct{}), make(chan struct{})}
	peer := testwire.Listen(t, func(c net.Conn) {
		r := bufio.NewReader(c)
		db := "0"
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			if !strings.HasPrefix(line, "*") {
				return
			}
			n, err := strconv.Atoi(strings.TrimSpace(line[1:]))
			if err != nil || n < 1 || n > 128 {
				return
			}
			args := make([]string, n)
			for i := range args {
				line, err = r.ReadString('\n')
				if err != nil || !strings.HasPrefix(line, "$") {
					return
				}
				size, err := strconv.Atoi(strings.TrimSpace(line[1:]))
				if err != nil || size < 0 || size > 1<<20 {
					return
				}
				b := make([]byte, size+2)
				if _, err = io.ReadFull(r, b); err != nil {
					return
				}
				args[i] = string(b[:size])
			}
			response := "-ERR unsupported private fixture command\r\n"
			bulk := func(s string) string { return fmt.Sprintf("$%d\r\n%s\r\n", len(s), s) }
			switch strings.ToUpper(args[0]) {
			case "PING":
				response = "+PONG\r\n"
			case "CLIENT", "AUTH", "SET":
				response = "+OK\r\n"
			case "SELECT":
				db = args[1]
				response = "+OK\r\n"
			case "GET":
				if len(args) > 1 && args[1] == "hold" {
					close(held.started)
					var b [1]byte
					_, _ = c.Read(b[:])
					close(held.stopped)
					return
				}
				reads.Add(1)
				response = bulk("private-db" + db + "-value")
			case "INFO":
				response = bulk("redis_version:8.0.1\r\ndb0:keys=1,expires=0\r\ndb3:keys=1,expires=0\r\n")
			}
			if _, err := io.WriteString(c, response); err != nil {
				return
			}
		}
	})
	return peer, reads, held
}

type databaseFixture struct {
	boot                           *bootFixture
	runtime                        *databaseRuntime
	handler                        http.Handler
	owner                          identity.User
	token, viewerToken, connection string
	reads                          *atomic.Int32
	held                           *databaseHeldQuery
}

func composedDatabaseFixture(t *testing.T) *databaseFixture {
	t.Helper()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.SQLWorkerPath = databaseWorkerFixture(t)
	})
	root, token := seedAccount(t, f, "database-root", true)
	viewer, viewerToken := seedAccount(t, f, "database-viewer", false)
	ctx := context.Background()
	if err := access.NewGrantsRepo(f.store).SetGrants(ctx, viewer.ID, []access.Grant{{Feature: access.Database, Capability: access.View}}); err != nil {
		t.Fatal(err)
	}
	ws, err := workspaces.New(f.store).Create(ctx, "Private database", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.store).SetMember(ctx, ws.ID, viewer.ID, workspaces.Viewer); err != nil {
		t.Fatal(err)
	}
	peer, reads, held := databaseRedisPeer(t)
	params := json.RawMessage(fmt.Sprintf(`{"host":"127.0.0.1","port":%d}`, peer.Port()))
	connection, err := connectionsrepo.New(f.store).Create(ctx, connectionsrepo.NewConnection{WorkspaceID: &ws.ID, Name: "owned Redis protocol peer", Kind: connectionsrepo.Redis, Params: params, CreatedBy: root.ID})
	if err != nil {
		t.Fatal(err)
	}
	// This fixture explicitly models a source legacy connection. New rows stay
	// enforced with empty rules by default; never weaken that production default.
	currentPolicy, err := access.NewResourceAccessRepo(f.store).GetPolicy(ctx, access.Connection, connection.ID)
	if err != nil {
		t.Fatal(err)
	}
	if currentPolicy.Mode != access.Enforced {
		t.Fatal("new connection lost enforced default", currentPolicy)
	}
	if _, err := access.NewResourceAccessRepo(f.store).PutPolicy(ctx, access.LegacyPolicy(access.Connection, connection.ID), currentPolicy.Revision, access.AccessActor{RealUserID: root.ID}); err != nil {
		t.Fatal(err)
	}
	policy := authRoutePolicy{store: f.store, grants: f.app.grants}
	runtime, err := composeDatabase(ctx, f.store, auth.New(f.store), policy, f.options)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	hostOptions := f.options.HostOptions
	hostOptions.Settings = decodedSettings{repo: settings.New(f.store)}
	// The same owned hostguard encloses dispatch; this fixture uses literal local
	// authority and never supplies alternate identity, policy or native drivers.
	guard := hostguard.New(hostOptions)
	handler := guard.CORS(guard.Middleware(dispatchDatabase(http.NotFoundHandler(), runtime)))
	if _, err := runtime.syntax.Parse(ctx, sqlast.Generic, "SELECT 1"); err != nil {
		t.Fatal("actual syntax worker", err)
	}
	return &databaseFixture{f, runtime, handler, root, token, viewerToken, connection.ID, reads, held}
}
func TestDaemonDatabaseConcreteRedisAuthQueryMetadataHistory(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	base := "/api/v1/connections/" + f.connection + "/db/"
	status(t, call(t, f.handler, "GET", base+"capabilities", "", "", nil), 401)
	w := call(t, f.handler, "GET", base+"capabilities", "", f.viewerToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"engine":"redis"`) {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.handler, "HEAD", base+"capabilities", "", f.viewerToken, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD body")
	}
	status(t, call(t, f.handler, "POST", base+"query", `{"statement":"GET key"}`, f.viewerToken, nil), 403)
	w = call(t, f.handler, "POST", base+"query", `{"statement":"GET key","node":"kdb:003"}`, f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "private-db3-value") {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.handler, "GET", base+"schema", "", f.viewerToken, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "kdb:3") {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.handler, "GET", base+"history", "", f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "GET key") {
		t.Fatal("real query history", w.Body.String())
	}
	w = call(t, f.handler, "POST", base+"nl-to-sql", `{"question":"show keys"}`, f.token, nil)
	status(t, w, 400)
	if !strings.Contains(w.Body.String(), "NL-to-SQL is not configured") {
		t.Fatal(w.Body.String())
	}
	w = call(t, f.handler, "BREW", base+"capabilities", "", f.token, nil)
	status(t, w, 405)
	if w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Header())
	}
	if f.reads.Load() != 1 {
		t.Fatal("unexpected native reads", f.reads.Load())
	}
}

func TestDaemonDatabaseCloseCancelsActualNativeQueryBeforeParser(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		response <- call(t, f.handler, "POST", "/api/v1/connections/"+f.connection+"/db/query", `{"statement":"GET hold"}`, f.token, nil)
	}()
	select {
	case <-f.held.started:
	case <-time.After(3 * time.Second):
		t.Fatal("native query not sent to actual peer")
	}
	done := make(chan error, 1)
	go func() { done <- f.runtime.Close() }()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("native query/operation ownership not joined")
	}
	select {
	case <-f.held.stopped:
	case <-time.After(time.Second):
		t.Fatal("native peer connection survived close")
	}
	select {
	case w := <-response:
		if w.Code == 200 {
			t.Fatal("canceled held query falsely succeeded", w.Body.String())
		}
	case <-time.After(time.Second):
		t.Fatal("HTTP query survived close")
	}
	if _, err := f.runtime.syntax.Parse(context.Background(), sqlast.Generic, "SELECT 1"); !errors.Is(err, sqlast.ErrClosed) {
		t.Fatal("parser survived joined service close", err)
	}
	if err := f.boot.store.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("borrowed store closed", err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/connections/"+f.connection+"/db/capabilities", "", f.token, nil), 409)
}

func TestDaemonDatabaseLocalExportPreservesHumanOutsideWorkspaceAuthority(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	ctx := context.Background()
	c, err := connectionsrepo.New(f.boot.store).Get(ctx, f.connection)
	if err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside-workspace.csv")
	body, _ := json.Marshal(map[string]any{"statement": "GET key", "format": "csv", "local_path": outside})
	w := call(t, f.handler, "POST", "/api/v1/connections/"+c.ID+"/db/export-to-path", string(body), f.token, nil)
	status(t, w, 200)
	b, err := os.ReadFile(outside)
	if err != nil || !strings.Contains(string(b), "private-db0-value") {
		t.Fatalf("source outside-workspace export %s %v %s", b, err, w.Body.String())
	}
	if err := access.NewGrantsRepo(f.boot.store).SetGrants(ctx, f.owner.ID, []access.Grant{{Feature: access.Database, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: *c.WorkspaceID, Kind: sessionmodel.Agent, Provider: "claude", Title: "DB managed authority", CWD: t.TempDir(), CreatedBy: f.owner.ID, Meta: json.RawMessage(`{"read_only":false}`)})
	if err != nil {
		t.Fatal(err)
	}
	managed, _, err := auth.New(f.boot.store).IssueSessionAPIToken(ctx, f.owner.ID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	agentPath := filepath.Join(t.TempDir(), "root-owned-agent-export.csv")
	body, _ = json.Marshal(map[string]any{"statement": "GET key", "format": "csv", "local_path": agentPath})
	// Source require_local_path_access uses fresh current_user.is_root directly,
	// not root_authority. Keep this existing root-owned credential carveout.
	w = call(t, f.handler, "POST", "/api/v1/connections/"+c.ID+"/db/export-to-path", string(body), managed, nil)
	status(t, w, 200)
	if b, err := os.ReadFile(agentPath); err != nil || !strings.Contains(string(b), "private-db0-value") {
		t.Fatal(string(b), err)
	}
	nonroot, nonrootToken := seedAccount(t, f.boot, "database-human-editor", false)
	if err := access.NewGrantsRepo(f.boot.store).SetGrants(ctx, nonroot.ID, []access.Grant{{Feature: access.Database, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	if err := workspaces.New(f.boot.store).SetMember(ctx, *c.WorkspaceID, nonroot.ID, workspaces.Editor); err != nil {
		t.Fatal(err)
	}
	denied := filepath.Join(t.TempDir(), "nonroot-must-not-write.csv")
	body, _ = json.Marshal(map[string]any{"statement": "GET key", "format": "csv", "local_path": denied})
	before := f.reads.Load()
	w = call(t, f.handler, "POST", "/api/v1/connections/"+c.ID+"/db/export-to-path", string(body), nonrootToken, nil)
	status(t, w, 403)
	if _, err := os.Stat(denied); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("nonroot wrote local output", err)
	}
	if f.reads.Load() != before {
		t.Fatal("denied local export executed native query")
	}
	if _, err := f.boot.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, row.ID); err != nil {
		t.Fatal(err)
	}
	w = call(t, f.handler, "POST", "/api/v1/connections/"+c.ID+"/db/query", `{"statement":"GET key"}`, managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal("central managed guard bypassed", w.Body.String())
	}
	mcp, err := auth.New(f.boot.store).IssueMCPToken(ctx, f.owner.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/connections/"+c.ID+"/db/capabilities", "", mcp, nil), 403)
}
func TestDatabaseWorkerLocationHasNoDevelopmentFallback(t *testing.T) {
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got, err := databaseWorkerPath(BootOptions{})
	if err != nil || got != filepath.Join(filepath.Dir(executable), "otto-sql-ast") {
		t.Fatal(got, err)
	}
	explicit := filepath.Join(t.TempDir(), "actual-selected-worker")
	got, err = databaseWorkerPath(BootOptions{SQLWorkerPath: explicit})
	if err != nil || got != explicit {
		t.Fatal(got, err)
	}
	if _, err := databaseWorkerPath(BootOptions{SQLWorkerPath: ".cache/worker"}); err == nil {
		t.Fatal("relative worker path accepted")
	}
}

func TestDaemonDatabaseConfirmedWriteUsesActualBoundedAudit(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	ctx := context.Background()
	if _, err := f.boot.store.Writer.Exec(`UPDATE connections SET read_only=1 WHERE id=?`, f.connection); err != nil {
		t.Fatal(err)
	}
	statement := "SET private-key " + strings.Repeat("x", 600)
	body, _ := json.Marshal(map[string]any{"statement": statement, "confirm_write": true})
	w := call(t, f.handler, "POST", "/api/v1/connections/"+f.connection+"/db/query", string(body), f.token, nil)
	status(t, w, 200)
	deadline := time.Now().Add(2 * time.Second)
	for {
		var user, detail string
		err := f.boot.store.Reader.QueryRowContext(ctx, `SELECT user_id,detail FROM audit_log WHERE action='db.write_confirmed' ORDER BY ts DESC LIMIT 1`).Scan(&user, &detail)
		if err == nil {
			var payload map[string]any
			if err := json.Unmarshal([]byte(detail), &payload); err != nil {
				t.Fatal(err)
			}
			if user != f.owner.ID || payload["statement"] != string([]rune(statement)[:512]) || payload["environment"] != "dev" {
				t.Fatal(user, payload)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual confirmed-write audit missing", err)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDaemonDatabaseEscapedIDsAndInvalidUTF8UseSourceExtractor(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	ctx := context.Background()
	_, err := f.boot.store.Writer.Exec(`INSERT INTO connections(id,workspace_id,name,kind,params_json,environment,read_only,created_by,created_at) SELECT 'literal/id',workspace_id,name,kind,params_json,environment,read_only,created_by,created_at FROM connections WHERE id=?`, f.connection)
	if err != nil {
		t.Fatal(err)
	}
	w := call(t, f.handler, "GET", "/api/v1/connections/literal%2Fid/db/capabilities", "", f.token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"engine":"redis"`) {
		t.Fatal(w.Body.String())
	}
	// A literal encoded percent remains a percent after one decode, so this must
	// not turn into the existing slash-ID resource on a second pass.
	status(t, call(t, f.handler, "GET", "/api/v1/connections/literal%252Fid/db/capabilities", "", f.token, nil), 404)
	if _, err := connectionsrepo.New(f.boot.store).Get(ctx, "literal/id"); err != nil {
		t.Fatal(err)
	}
	w = call(t, f.handler, "GET", "/api/v1/connections/%FF/db/capabilities", "", f.token, nil)
	status(t, w, 400)
	message := "Invalid URL: Invalid UTF-8 in `id`"
	if w.Body.String() != message || w.Header().Get("Content-Type") != "text/plain; charset=utf-8" {
		t.Fatal(w.Header(), w.Body.String())
	}
	w = call(t, f.handler, "HEAD", "/api/v1/connections/%FF/db/capabilities", "", f.token, nil)
	status(t, w, 400)
	if w.Body.Len() != 0 || w.Header().Get("Content-Length") != strconv.Itoa(len(message)) {
		t.Fatal("HEAD extractor", w.Header(), w.Body.String())
	}
	status(t, call(t, f.handler, "GET", "/api/v1/connections/%FF/db/capabilities", "", "", nil), 401)
}

func TestDaemonDatabaseAll35CoreRouteFamiliesAreAuthenticated(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	routes := []struct{ method, path string }{
		{"POST", "/db/multi-run/plan"}, {"GET", "/db/multi-runs"}, {"GET", "/db/multi-runs/missing"}, {"GET", "/db/multi-runs/missing/items/0"}, {"POST", "/db/multi-runs/missing/cancel"},
		{"POST", "/connections/unsaved/db/test"}, {"POST", "/connections/missing/db/export"}, {"POST", "/connections/missing/db/export-to-path"}, {"POST", "/connections/missing/db/import"},
		{"POST", "/connections/missing/db/test"}, {"GET", "/connections/missing/db/capabilities"}, {"GET", "/connections/missing/db/schema"}, {"POST", "/connections/missing/db/schema/children"}, {"POST", "/connections/missing/db/search-objects"}, {"POST", "/connections/missing/db/object"}, {"POST", "/connections/missing/db/schema-graph"},
		{"POST", "/connections/missing/db/query"}, {"POST", "/connections/missing/db/query-plan"}, {"POST", "/connections/missing/db/mcp-query"}, {"POST", "/connections/missing/db/cancel"}, {"POST", "/connections/missing/db/close"}, {"POST", "/connections/missing/db/query-status"}, {"POST", "/connections/missing/db/completion"}, {"POST", "/connections/missing/db/completion/refresh"}, {"POST", "/connections/missing/db/nl-to-sql"}, {"GET", "/connections/missing/db/history"}, {"GET", "/connections/missing/db/history/missing"},
		{"GET", "/workspaces/missing/db/saved-queries"}, {"PATCH", "/db/saved-queries/missing"}, {"GET", "/workspaces/missing/db/dashboards"}, {"GET", "/db/dashboards/missing"}, {"GET", "/workspaces/missing/db/widgets"}, {"PATCH", "/db/widgets/missing"}, {"POST", "/db/widgets/missing/run"}, {"GET", "/db/mongosh"},
	}
	if len(routes) != 35 {
		t.Fatal(len(routes))
	}
	for _, r := range routes {
		w := call(t, f.handler, r.method, "/api/v1"+r.path, "", "", nil)
		if w.Code != 401 || w.Header().Get("Content-Type") != "application/json" {
			t.Fatalf("%s %s: %d %s", r.method, r.path, w.Code, w.Body.String())
		}
	}
	if f.reads.Load() != 0 {
		t.Fatal("unauthenticated routes touched actual database peer")
	}
}

func TestDaemonDatabaseReadOnlyAgentKeepsSourceReadPOSTExceptions(t *testing.T) {
	t.Parallel()
	f := composedDatabaseFixture(t)
	ctx := context.Background()
	c, err := connectionsrepo.New(f.boot.store).Get(ctx, f.connection)
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.boot.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: *c.WorkspaceID, Kind: sessionmodel.Agent, Provider: "claude", Title: "readonly DB source policy", CWD: t.TempDir(), CreatedBy: f.owner.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := auth.New(f.boot.store).IssueSessionAPIToken(ctx, f.owner.ID, row.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/connections/" + c.ID + "/db/"
	status(t, call(t, f.handler, "POST", base+"query", `{"statement":"GET key"}`, token, nil), 403)
	w := call(t, f.handler, "POST", base+"mcp-query", `{"statement":"GET key"}`, token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), "private-db0-value") {
		t.Fatal(w.Body.String())
	}
	for _, action := range []string{"schema/children", "object"} {
		w = call(t, f.handler, "POST", base+action, `{"path":"invalid"}`, token, nil)
		status(t, w, 400)
		if !strings.Contains(w.Body.String(), "redis:") {
			t.Fatalf("source introspection did not reach native path validation: %s", w.Body.String())
		}
	}
	for _, action := range []string{"test", "query-plan", "search-objects", "schema-graph", "completion/refresh"} {
		w = call(t, f.handler, "POST", base+action, `{}`, token, nil)
		status(t, w, 403)
		if !strings.Contains(w.Body.String(), "this agent session is read-only") {
			t.Fatal(action, w.Body.String())
		}
	}
}
