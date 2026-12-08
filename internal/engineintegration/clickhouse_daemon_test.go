//go:build otto_clickhouse_interop

package engineintegration

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/config"
	"otto/internal/connectionsrepo"
	"otto/internal/daemon"
	"otto/internal/hostguard"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/state"
)

// The profile has an empty executable search path. Use the real detector with a
// runner which reports those unavailable probes; no installed agent/user shell
// may be launched merely to exercise database HTTP integration.
type daemonInteropNoTools struct{}

func (daemonInteropNoTools) Run(context.Context, string, []string, bool) ([]byte, error) {
	return nil, os.ErrNotExist
}

type daemonInteropApp struct {
	server *daemon.Server
	client *http.Client
	config config.Config
	base   string
	stop   func()
}

func newDaemonInteropApp(t *testing.T, fixture *interopFixture, configure ...func(*daemon.BootOptions)) *daemonInteropApp {
	t.Helper()
	owned := t.TempDir()
	home := filepath.Join(owned, "home")
	emptyBin := filepath.Join(home, "private-empty-bin")
	if e := os.MkdirAll(emptyBin, 0700); e != nil {
		t.Fatal(e)
	}
	// An explicitly configured asset directory must exist. Keep this API-only
	// fixture empty rather than pointing boot at the developer's built UI.
	if e := os.Mkdir(filepath.Join(owned, "no-ui-assets"), 0700); e != nil {
		t.Fatal(e)
	}
	// These changes are test-scoped and restored. Boot paths that intentionally
	// retain the normal OS environment must still never see the real HOME/profile.
	for key, value := range map[string]string{
		"HOME": home, "USERPROFILE": home, "PATH": emptyBin, "SHELL": "/bin/sh",
		"AWS_SHARED_CREDENTIALS_FILE": filepath.Join(home, "aws", "credentials"),
		"AWS_CONFIG_FILE":             filepath.Join(home, "aws", "config"),
		"AWS_PROFILE":                 "", "AWS_DEFAULT_PROFILE": "", "AWS_ACCESS_KEY_ID": "",
		"AWS_SECRET_ACCESS_KEY": "", "AWS_SESSION_TOKEN": "", "AWS_ROLE_ARN": "",
		"AWS_WEB_IDENTITY_TOKEN_FILE": "", "AWS_EC2_METADATA_DISABLED": "true",
		"OTTO_UI_DIST_DIR": filepath.Join(owned, "no-ui-assets"),
	} {
		t.Setenv(key, value)
	}
	privateEnv := map[string]string{"HOME": home, "USERPROFILE": home, "PATH": emptyBin, "SHELL": "/bin/sh"}
	lookup := func(key string) (string, bool) { value, ok := privateEnv[key]; return value, ok }
	cfg := config.Config{DataDir: filepath.Join(owned, "profile"), LogDir: filepath.Join(owned, "logs"), Host: "127.0.0.1", Port: 0, SQLWorkerPath: fixture.owner.SQLWorker}
	options := daemon.BootOptions{
		Kubernetes:    isolatedKubernetesAdapters(home),
		Usage:         isolatedUsageAdapters(home),
		SQLWorkerPath: fixture.owner.SQLWorker,
		Home:          func() (string, bool) { return home, true },
		Secrets:       secrets.NewFileStore(filepath.Join(home, "private-secrets")),
		ProviderHost:  meta.Host{LookupEnv: lookup, ResolvesOnPath: func(string) bool { return false }},
		ToolDetector:  meta.NewDetector(daemonInteropNoTools{}, lookup),
		HostOptions:   hostguard.Options{LookupEnv: func(key string) string { return privateEnv[key] }, LocalHostname: func(context.Context) (string, error) { return "owned-clickhouse-interop", nil }},
		Logger:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		StartPlugins:  false,
	}
	for _, apply := range configure {
		apply(&options)
	}
	server, e := daemon.NewWithOptions(cfg, options)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Run(ctx); close(done) }()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			if e := waitDaemonInteropRun(done, func() {
				t.Error("owned application failed to join shutdown")
			}); e != nil {
				t.Errorf("owned application shutdown: %v", e)
			}
		})
	}
	t.Cleanup(stop)
	select {
	case <-server.Ready():
	case e := <-done:
		t.Fatalf("actual owned daemon failed boot: %v", e)
	case <-time.After(30 * time.Second):
		t.Fatal("actual owned daemon startup timeout")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 40 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return fmt.Errorf("daemon interop redirects forbidden") }}
	t.Cleanup(client.CloseIdleConnections)
	return &daemonInteropApp{server: server, client: client, config: cfg, base: "http://" + server.Address(), stop: stop}
}
func (a *daemonInteropApp) request(t *testing.T, method, path, token string, body any, want int) []byte {
	t.Helper()
	var encoded []byte
	var e error
	if body != nil {
		encoded, e = json.Marshal(body)
		if e != nil {
			t.Fatal(e)
		}
	}
	request, e := http.NewRequest(method, a.base+path, bytes.NewReader(encoded))
	if e != nil {
		t.Fatal(e)
	}
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		request.Header.Set("Authorization", "Bearer "+token)
	}
	response, e := a.client.Do(request)
	if e != nil {
		t.Fatalf("actual app %s %s: %v", method, path, e)
	}
	defer response.Body.Close()
	raw, e := io.ReadAll(io.LimitReader(response.Body, 8*1024*1024+1))
	if e != nil {
		t.Fatal(e)
	}
	if len(raw) > 8*1024*1024 {
		t.Fatal("small daemon fixture exceeded response diagnostic limit")
	}
	if response.StatusCode != want {
		t.Fatalf("actual app %s %s status%d expected%d response%s", method, path, response.StatusCode, want, raw)
	}
	return raw
}
func daemonInteropJSON(t *testing.T, raw []byte, target any) {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if e := decoder.Decode(target); e != nil {
		t.Fatalf("invalid actual API JSON: %v", e)
	}
	if decoder.Decode(new(any)) != io.EOF {
		t.Fatal("trailing actual API JSON")
	}
}

// Inspect only this test's fresh SQLite file through a read-only connection.
// Reuse the public policy repository without opening a second migration writer
// or replacing the real application's authorization context.
func assertDaemonInteropEnforcedOwner(t *testing.T, app *daemonInteropApp, connection, user string) {
	t.Helper()
	location := url.URL{Scheme: "file", Path: app.config.DBPath()}
	query := location.Query()
	query.Set("mode", "ro")
	query.Set("_query_only", "1")
	location.RawQuery = query.Encode()
	db, e := sql.Open("otto_state_sqlite3", location.String())
	if e != nil {
		t.Fatal(e)
	}
	defer db.Close()
	db.SetMaxOpenConns(1)
	policy, e := access.NewResourceAccessRepo(&state.Store{Reader: db}).GetPolicy(context.Background(), access.Connection, connection)
	if e != nil {
		t.Fatal(e)
	}
	if policy.Mode != access.Enforced || policy.Revision < 1 {
		t.Fatalf("new actual connection lost enforced default: %+v", policy)
	}
	ownerQuery := false
	for _, rule := range policy.Rules {
		if rule.SubjectKind == access.SubjectUser && rule.SubjectID == user && rule.Effect == access.Allow {
			for _, operation := range rule.Operations {
				if operation == "db_query" {
					ownerQuery = true
				}
			}
		}
	}
	if !ownerQuery {
		t.Fatal("actual connection creation did not initialize root owner policy")
	}
}

type daemonInteropResult struct {
	Columns []struct {
		Name     string  `json:"name"`
		TypeHint *string `json:"type_hint"`
	} `json:"columns"`
	Rows  [][]any `json:"rows"`
	Stats struct {
		RowCount uint64 `json:"row_count"`
	} `json:"stats"`
	Truncated      bool `json:"truncated"`
	CellsTruncated bool `json:"cells_truncated"`
	Errored        bool `json:"errored"`
}

// This gate exercises the actual daemon's onboarding, auth, workspace/connection
// routes, source Enforced owner policy, database runtime and public wire JSON.
// newInterop owns the real isolated engine; no direct driver Run is used here.
func TestClickHouseDaemonDecimalInterop(t *testing.T) {
	fixture := newInterop(t)
	tableID := fmt.Sprintf("daemon_decimal_%d", time.Now().UnixNano())
	table := tableName(fixture.owner.Database, tableID)
	fixture.post(t, "CREATE TABLE "+table+" (case_id UInt8,amount Decimal(18,6),nullable_amount Nullable(Decimal(18,6)),nested Array(Tuple(Decimal(18,6),Nullable(Decimal(18,6)))),event_date Date32,event_time DateTime64(6,'UTC')) ENGINE=Memory", nil)
	amounts := []string{"0.000001", "-0.000001", "999999999999.999999", "-999999999999.999999", "123456789012.345678", "0.000000"}
	for i, amount := range amounts {
		cast := func(text string) string { return "toDecimal64('" + text + "',6)" }
		nullable := "NULL"
		if i%2 == 1 {
			nullable = cast(amount)
		}
		insert := fmt.Sprintf("INSERT INTO %s VALUES (%d,%s,%s,[(%s,NULL),(%s,%s)],toDate32('1900-01-01'),toDateTime64('2299-12-31 23:59:59.999999',6,'UTC'))", table, i+1, cast(amount), nullable, cast(amount), cast("0.000001"), cast("0.000000"))
		fixture.post(t, insert, nil)
	}
	statement := "SELECT case_id,amount,nullable_amount,nested,event_date,event_time,toTypeName(amount) AS server_type,toString(amount) AS server_text FROM " + table + " ORDER BY case_id"
	// Independent server metadata is compared with the actual application wire,
	// while cell goldens below are explicit exact strings (never float coercion).
	oracle := fixture.oracle(t, statement)
	if len(oracle.Meta) != 8 || strings.ReplaceAll(oracle.Meta[1].Type, " ", "") != "Decimal(18,6)" {
		t.Fatalf("unexpected physical server decimal metadata %+v", oracle.Meta)
	}
	app := newDaemonInteropApp(t, fixture)
	defer app.stop()
	var login struct {
		Token string `json:"token"`
		User  struct {
			ID     string `json:"id"`
			IsRoot bool   `json:"is_root"`
		} `json:"user"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/onboarding/root", "", map[string]any{"password": "owned interop decimal password", "display_name": "Owned Decimal Interop"}, 200), &login)
	if login.Token == "" || login.User.ID == "" || !login.User.IsRoot {
		t.Fatal("actual onboarding did not produce root human token")
	}
	workspacePath := filepath.Join(app.config.DataDir, "private-workspace")
	var workspace struct {
		ID string `json:"id"`
	}
	daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces", login.Token, map[string]any{"name": "Owned Decimal Integration", "root_path": workspacePath}, 200), &workspace)
	if workspace.ID == "" {
		t.Fatal("actual workspace route returned no workspace")
	}
	for _, mode := range []string{"http", "native"} {
		t.Run(mode, func(t *testing.T) {
			port := fixture.owner.HTTPPort
			if mode == "native" {
				port = fixture.owner.NativePort
			}
			payload := map[string]any{"name": "Owned ClickHouse " + mode, "kind": "clickhouse", "params": map[string]any{"host": "127.0.0.1", "port": port, "user": "default", "database": fixture.owner.Database, "transport": mode, "tls": map[string]any{"mode": "disabled", "verify": true}}, "secret": nil, "first_command": nil, "environment": "dev", "read_only": false}
			var connection connectionsrepo.Connection
			daemonInteropJSON(t, app.request(t, "POST", "/api/v1/workspaces/"+workspace.ID+"/connections", login.Token, payload, 200), &connection)
			if connection.ID == "" || connection.CreatedBy != login.User.ID || connection.Kind != connectionsrepo.Clickhouse {
				t.Fatalf("actual connection creation DTO %+v", connection)
			}
			assertDaemonInteropEnforcedOwner(t, app, connection.ID, login.User.ID)
			base := "/api/v1/connections/" + connection.ID + "/db/"
			request := map[string]any{"statement": statement, "node": "db:" + fixture.owner.Database, "max_rows": 100, "timeout_ms": 15000}
			app.request(t, "POST", base+"query", "", request, 401)
			var result daemonInteropResult
			raw := app.request(t, "POST", base+"query", login.Token, request, 200)
			daemonInteropJSON(t, raw, &result)
			if result.Truncated || result.CellsTruncated || result.Errored || result.Stats.RowCount != uint64(len(amounts)) || len(result.Rows) != len(amounts) {
				t.Fatalf("actual daemon did not return full query: %s", raw)
			}
			if len(result.Columns) != len(oracle.Meta) {
				t.Fatalf("actual app omitted physical metadata: %+v", result.Columns)
			}
			for i, column := range result.Columns {
				if column.TypeHint == nil || column.Name != oracle.Meta[i].Name || *column.TypeHint != oracle.Meta[i].Type {
					t.Fatalf("actual app metadata%d got%+v server%+v", i, column, oracle.Meta[i])
				}
			}
			var expected [][]any
			for i, amount := range amounts {
				rendered := amount
				zero := "0.000000"
				if mode == "http" {
					rendered = serverDecimalValue(amount).(string)
					zero = "0"
				}
				var nullable any
				if i%2 == 1 {
					nullable = rendered
				}
				expected = append(expected, []any{json.Number(strconv.Itoa(i + 1)), rendered, nullable, []any{[]any{rendered, nil}, []any{"0.000001", zero}}, "1900-01-01", "2299-12-31 23:59:59.999999", oracle.Meta[1].Type, serverDecimalValue(amount)})
				value, ok := result.Rows[i][1].(string)
				if !ok || decimalCoefficient(t, value, 6) != decimalCoefficient(t, amount, 6) {
					t.Fatalf("actual API amount%d lost decimal coefficient/type: %T %#v", i, result.Rows[i][1], result.Rows[i][1])
				}
			}
			if !reflect.DeepEqual(result.Rows, expected) {
				t.Fatalf("actual %s daemon wire values differ\ngot=%#v\nwant=%#v", mode, result.Rows, expected)
			}
			var history []struct {
				Statement string  `json:"statement"`
				OK        bool    `json:"ok"`
				RowCount  int64   `json:"row_count"`
				UserID    *string `json:"user_id"`
				Error     *string `json:"error"`
			}
			daemonInteropJSON(t, app.request(t, "GET", base+"history?limit=10", login.Token, nil, 200), &history)
			recorded := false
			for _, entry := range history {
				if entry.Statement == statement && entry.OK && entry.RowCount == int64(len(amounts)) && entry.UserID != nil && *entry.UserID == login.User.ID && entry.Error == nil {
					recorded = true
				}
			}
			if !recorded {
				t.Fatalf("actual query/history ownership or row count absent: %+v", history)
			}
			var databases []struct {
				ID    string `json:"id"`
				Label string `json:"label"`
			}
			daemonInteropJSON(t, app.request(t, "GET", base+"schema", login.Token, nil, 200), &databases)
			found := false
			for _, node := range databases {
				if node.ID == "db:"+fixture.owner.Database && node.Label == fixture.owner.Database {
					found = true
				}
			}
			if !found {
				t.Fatalf("actual schema omitted owned database: %+v", databases)
			}
			var columns []struct {
				Label  string  `json:"label"`
				Detail *string `json:"detail"`
			}
			daemonInteropJSON(t, app.request(t, "POST", base+"schema/children", login.Token, map[string]any{"path": "db:" + fixture.owner.Database + "/table:" + tableID}, 200), &columns)
			decimalColumn := false
			nullableColumn := false
			for _, column := range columns {
				if column.Detail == nil {
					continue
				}
				ty := strings.ReplaceAll(*column.Detail, " ", "")
				if column.Label == "amount" && ty == "Decimal(18,6)" {
					decimalColumn = true
				}
				if column.Label == "nullable_amount" && ty == "Nullable(Decimal(18,6))" {
					nullableColumn = true
				}
			}
			if !decimalColumn || !nullableColumn {
				t.Fatalf("actual schema lost decimal/null metadata: %+v", columns)
			}
		})
	}
	app.stop()
}

// waitDaemonInteropRun never releases a profile while the original Server.Run
// remains live. The first source15s diagnostic still fails the test, but cannot
// authorize TempDir cleanup or process exit. The original -timeout=0 harness
// remains on this same stack through bounded wait chunks and one diagnostic.
func waitDaemonInteropRun(done <-chan error, stalled func()) error {
	timer := time.NewTimer(15 * time.Second)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		stalled()
	}
	for {
		timer.Reset(10 * time.Second)
		select {
		case err := <-done:
			return err
		case <-timer.C:
			time.Sleep(100 * time.Millisecond)
		}
	}
}
