package mcphttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/secrets"
	"otto/internal/sessionmcp"
)

func legacyFixture(t *testing.T) (*fixture, *sessionmcp.Launchers, string) {
	t.Helper()
	f := newFixture(t)
	temp := t.TempDir()
	launchers := sessionmcp.NewLaunchers(sessionmcp.LauncherOptions{TempDir: temp, LookupEnv: func(string) (string, bool) { return "", false }, Executable: func() (string, error) { return "/fixture/ottod", nil }})
	h, err := NewLegacy(LegacyOptions{Options: f.handler.options, Launchers: launchers})
	if err != nil {
		t.Fatal(err)
	}
	f.handler = h
	return f, launchers, temp
}
func createLegacy(t *testing.T, f *fixture) mcp.LegacyServer {
	t.Helper()
	response := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp-servers", `{"name":" old ","command":" /outside/workspace/tool ","args":["a"],"env":{"PUBLIC":"value","TOKEN":"drop"},"secret_env":{"TOKEN":"synthetic-env"}}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var server mcp.LegacyServer
	if json.Unmarshal(response.Body.Bytes(), &server) != nil {
		t.Fatal("legacy row did not decode")
	}
	return server
}
func legacyGrant(t *testing.T, f *fixture, id, user string, operations ...string) {
	t.Helper()
	repo := access.NewResourceAccessRepo(f.store)
	policy, err := repo.GetLivePolicy(context.Background(), access.MCPServer, id)
	if err != nil {
		t.Fatal(err)
	}
	policy.Rules = append(policy.Rules, access.AccessRule{ID: "fixture-" + user, SubjectKind: access.SubjectUser, SubjectID: user, Effect: access.Allow, Operations: operations, GrantableOperations: []string{}})
	if _, err = repo.PutPolicy(context.Background(), policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
}
func TestSourceLegacyHTTPCreateAndReadProjection(t *testing.T) {
	t.Parallel()
	f, _, _ := legacyFixture(t)
	server := createLegacy(t, f)
	if server.Name != "old" || server.Command != "/outside/workspace/tool" || server.Enabled || len(server.SecretEnvKeys) != 1 || server.Env["TOKEN"] != "" || server.Env["PUBLIC"] != "value" || server.SecretRef == nil {
		t.Fatal("source legacy create projection differs")
	}
	if response := f.request(t, "editor", "POST", "/api/v1/workspaces/ws/mcp-servers", `{"name":"x","command":"x"}`); response.Code != 403 {
		t.Fatal("nonroot attached command", response.Code)
	}
	// Enforced saved servers still honor the Discover and Configure gates.
	policies := access.NewResourceAccessRepo(f.store)
	policy, err := policies.GetLivePolicy(t.Context(), access.MCPServer, server.ID)
	if err != nil {
		t.Fatal(err)
	}
	policy.Mode = access.Enforced
	if _, err := policies.PutPolicy(t.Context(), policy, policy.Revision, access.AccessActor{RealUserID: "root"}); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, "viewer", "GET", "/api/v1/workspaces/ws/mcp-servers", "")
	if response.Code != 200 || strings.TrimSpace(response.Body.String()) != "[]" {
		t.Fatal("undiscoverable legacy row leaked")
	}
	legacyGrant(t, f, server.ID, "viewer", "discover")
	response = f.request(t, "viewer", "GET", "/api/v1/workspaces/ws/mcp-servers", "")
	var rows []mcp.LegacyServer
	if json.Unmarshal(response.Body.Bytes(), &rows) != nil || len(rows) != 1 || rows[0].Command != "" || len(rows[0].Args) != 0 || len(rows[0].Env) != 0 || rows[0].SecretRef != nil || len(rows[0].SecretEnvKeys) != 0 {
		t.Fatal("legacy configure fields leaked")
	}
	response = f.request(t, "root", "GET", "/api/v1/mcp-servers/"+server.ID, "")
	if response.Code != 405 {
		t.Fatalf("invented legacy item GET %d", response.Code)
	}
}
func TestSourceLegacyHTTPGlobalAdminAndConditionalRoot(t *testing.T) {
	t.Parallel()
	f, _, _ := legacyFixture(t)
	server := createLegacy(t, f)
	legacyGrant(t, f, server.ID, "editor", "discover", "configure")
	for _, body := range []string{`{"name":"renamed"}`, `{"command":"/outside/workspace/tool","args":["a"],"env":{"PUBLIC":"value"}}`} {
		if response := f.request(t, "editor", "PATCH", "/api/v1/mcp-servers/"+server.ID, body); response.Code != 200 {
			t.Fatalf("source identical command/nonroot metadata save refused %d %s", response.Code, response.Body.String())
		}
	}
	for _, body := range []string{`{"command":"other"}`, `{"args":[]}`, `{"env":{}}`, `{"secret_env":{}}`} {
		if response := f.request(t, "editor", "PATCH", "/api/v1/mcp-servers/"+server.ID, body); response.Code != 403 {
			t.Fatalf("nonroot credential/command mutation accepted %d", response.Code)
		}
	}
	if _, err := f.store.Writer.Exec(`UPDATE user_feature_grants SET capability='edit' WHERE user_id='editor' AND feature='mcp'`); err != nil {
		t.Fatal(err)
	}
	// Reconstruct the handler to avoid an unrelated borrowed cache retaining a
	// prior capability. Source route policy requires Admin, not generic Edit.
	options := f.handler.options
	h, err := NewLegacy(LegacyOptions{Options: options, Launchers: f.handler.legacy.launchers})
	if err != nil {
		t.Fatal(err)
	}
	f.handler = h
	response := f.request(t, "editor", "PATCH", "/api/v1/mcp-servers/"+server.ID, `{"name":"denied"}`)
	if response.Code != 403 {
		t.Fatal("legacy mutation weakened from Admin to Edit")
	}
}
func TestSourceLegacyHTTPSecretsKeepSentinelAndPreserveHeaders(t *testing.T) {
	t.Parallel()
	f, _, _ := legacyFixture(t)
	server := createLegacy(t, f)
	if err := f.secrets.Put("mcp-"+server.ID, `{"headers":{"X-Key":"synthetic-header"},"env":{"TOKEN":"synthetic-env","OLD":"removed"}}`); err != nil {
		t.Fatal(err)
	}
	response := f.request(t, "root", "PATCH", "/api/v1/mcp-servers/"+server.ID, `{"env":{"TOKEN":"drop","NEW":"drop","PUBLIC":"next"},"secret_env":{"TOKEN":"","NEW":"synthetic-new","MISSING":""}}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	raw, _, _ := f.secrets.Get("mcp-" + server.ID)
	var blob map[string]map[string]string
	if json.Unmarshal([]byte(raw), &blob) != nil || blob["headers"]["X-Key"] != "synthetic-header" || blob["env"]["TOKEN"] != "synthetic-env" || blob["env"]["NEW"] != "synthetic-new" || len(blob["env"]) != 2 {
		t.Fatal("legacy shared blob replacement/keep sentinel changed")
	}
	row, err := mcprepo.NewLegacy(f.store).Get(context.Background(), server.ID)
	if err != nil || len(row.Env) != 1 || row.Env["PUBLIC"] != "next" || len(row.SecretEnvKeys) != 2 {
		t.Fatal("legacy plaintext-secret exclusivity changed")
	}
	if strings.Contains(response.Body.String(), "synthetic-") {
		t.Fatal("secret values returned")
	}
	response = f.request(t, "root", "PATCH", "/api/v1/mcp-servers/"+server.ID, `{"secret_env":{}}`)
	if response.Code != 200 {
		t.Fatal(response.Code)
	}
	raw, ok, _ := f.secrets.Get("mcp-" + server.ID)
	if !ok || !strings.Contains(raw, "synthetic-header") {
		t.Fatal("legacy cleared control-plane header secret")
	}
	if err = f.secrets.Put("mcp-"+server.ID, `{"env":{"TOKEN":"x"}}`); err != nil {
		t.Fatal(err)
	}
	response = f.request(t, "root", "PATCH", "/api/v1/mcp-servers/"+server.ID, `{"secret_env":{}}`)
	if response.Code != 200 {
		t.Fatal(response.Code)
	}
	_, ok, _ = f.secrets.Get("mcp-" + server.ID)
	if ok {
		t.Fatal("empty combined blob not deleted")
	}
}

type legacyFaultSecrets struct {
	base                      secrets.SecretStore
	getErr, putErr, deleteErr error
}

func (s legacyFaultSecrets) Get(key string) (string, bool, error) {
	if s.getErr != nil {
		return "", false, s.getErr
	}
	return s.base.Get(key)
}
func (s legacyFaultSecrets) Put(key, value string) error {
	if s.putErr != nil {
		return s.putErr
	}
	return s.base.Put(key, value)
}
func (s legacyFaultSecrets) Delete(key string) error {
	if s.deleteErr != nil {
		return s.deleteErr
	}
	return s.base.Delete(key)
}
func TestSourceLegacyHTTPReadBeforeWrite503AndFailedCreateLeavesNoRow(t *testing.T) {
	t.Parallel()
	for _, corrupt := range []bool{false, true} {
		t.Run(map[bool]string{false: "locked", true: "corrupt"}[corrupt], func(t *testing.T) {
			f, launchers, _ := legacyFixture(t)
			server := createLegacy(t, f)
			options := f.handler.options
			if corrupt {
				f.secrets.Put("mcp-"+server.ID, `broken`)
			} else {
				options.Secrets = legacyFaultSecrets{base: f.secrets, getErr: errors.New("fixture locked")}
			}
			h, err := NewLegacy(LegacyOptions{Options: options, Launchers: launchers})
			if err != nil {
				t.Fatal(err)
			}
			f.handler = h
			response := f.request(t, "root", "PATCH", "/api/v1/mcp-servers/"+server.ID, `{"name":"must-not-save","secret_env":{"TOKEN":"new"}}`)
			if response.Code != 503 || strings.TrimSpace(response.Body.String()) != `{"code":"keychain_unavailable","message":"Keychain unavailable"}` {
				t.Fatal(response.Code, response.Body.String())
			}
			row, err := mcprepo.NewLegacy(f.store).Get(context.Background(), server.ID)
			if err != nil || row.Name != "old" {
				t.Fatal("failed read changed row")
			}
		})
	}
	f, launchers, _ := legacyFixture(t)
	options := f.handler.options
	options.Secrets = legacyFaultSecrets{base: f.secrets, putErr: errors.New("fixture failed put")}
	h, err := NewLegacy(LegacyOptions{Options: options, Launchers: launchers})
	if err != nil {
		t.Fatal(err)
	}
	f.handler = h
	response := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp-servers", `{"name":"partial","command":"/outside/tool","enabled":true,"secret_env":{"TOKEN":"synthetic"}}`)
	if response.Code < 400 {
		t.Fatal("secret put failure fabricated success")
	}
	rows, err := mcprepo.NewLegacy(f.store).ListForWorkspace(t.Context(), "ws")
	if err != nil || len(rows) != 0 {
		t.Fatal("failed credential write left a Direct registration", err)
	}
}
func TestSourceLegacyHTTPRenameSweepsOnlyOldEnvWithoutRetirementPreview(t *testing.T) {
	t.Parallel()
	f, launchers, temp := legacyFixture(t)
	server := createLegacy(t, f)
	cwd := t.TempDir()
	users := []sessionmcp.ServerSpec{{Name: server.Name, Command: server.Command, Args: []string{}, Env: map[string]string{"TOKEN": "synthetic-launch-secret"}}, {Name: "other", Command: "other", Env: map[string]string{"TOKEN": "synthetic-other"}}}
	if _, err := launchers.Reconcile(context.Background(), cwd, sessionmcp.ManagedConfig{UserServers: &users}); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(cwd, ".mcp.json")
	if err := os.WriteFile(path, []byte(`untracked invalid user config`), 0600); err != nil {
		t.Fatal(err)
	}
	before, _ := filepath.Glob(filepath.Join(temp, "otto-mcp", "launch-*.env"))
	if len(before) != 2 {
		t.Fatal("fixture launch env count differs")
	}
	response := f.request(t, "root", "PATCH", "/api/v1/mcp-servers/"+server.ID, `{"name":"renamed"}`)
	if response.Code != 200 {
		t.Fatal("invented retirement preview refused source rename", response.Code, response.Body.String())
	}
	after, _ := filepath.Glob(filepath.Join(temp, "otto-mcp", "launch-*.env"))
	if len(after) != 1 {
		t.Fatal("old env not swept or unrelated env removed")
	}
	raw, _ := os.ReadFile(path)
	if string(raw) != `untracked invalid user config` {
		t.Fatal("legacy save rewrote user config")
	}
	options := f.handler.options
	options.Secrets = legacyFaultSecrets{base: f.secrets, deleteErr: errors.New("fixture delete refused")}
	h, err := NewLegacy(LegacyOptions{Options: options, Launchers: launchers})
	if err != nil {
		t.Fatal(err)
	}
	f.handler = h
	response = f.request(t, "root", "DELETE", "/api/v1/mcp-servers/"+server.ID, "")
	if response.Code != 204 {
		t.Fatal("source best-effort delete failed", response.Code)
	}
	if _, err = mcprepo.NewLegacy(f.store).Get(context.Background(), server.ID); err == nil {
		t.Fatal("legacy row not deleted")
	}
}
func TestSourceLegacyHTTPRejectsMissingActualLaunchersAndCallsGuard(t *testing.T) {
	t.Parallel()
	f, launchers, _ := legacyFixture(t)
	if _, err := NewLegacy(LegacyOptions{Options: f.handler.options}); err == nil {
		t.Fatal("invented fallback launcher accepted")
	}
	options := f.handler.options
	calls := 0
	options.Guard = func(_ *http.Request, _ auth.Context, pattern string) error {
		calls++
		if pattern != "/api/v1/workspaces/{id}/mcp-servers" {
			t.Error(pattern)
		}
		return errors.New("fixture guard denial")
	}
	h, err := NewLegacy(LegacyOptions{Options: options, Launchers: launchers})
	if err != nil {
		t.Fatal(err)
	}
	f.handler = h
	response := f.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp-servers", "")
	if response.Code < 400 || calls != 1 {
		t.Fatal("legacy bypassed actual guard")
	}
}

func TestSourceLegacyHTTPDTOBoundariesAndOptionalNull(t *testing.T) {
	t.Parallel()
	f, _, _ := legacyFixture(t)
	for _, tc := range []struct {
		body, contains string
		status         int
	}{
		{`{"command":"x"}`, "missing field `name`", 422},
		{`{"name":"x"}`, "missing field `command`", 422},
		{`{"name":"x","command":"x","env":null}`, "expected a map", 422},
		{`{"name":"x","command":"x","secret_env":{"K":1}}`, "expected a string", 422},
		{`{"name":"x","command":"x","enabled":null}`, "expected a boolean", 422},
		{`{"name":"x","command":"x","args":[1]}`, "expected a string", 422},
		{`{"name":" ","command":"x"}`, "mcp server name must not be empty", 400},
		{`{"name":"x","command":" "}`, "mcp server command must not be empty", 400},
		{`{"name":"x","command":"x","env":{"A-B":"x"}}`, "must be a shell variable name", 400},
	} {
		response := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp-servers", tc.body)
		if response.Code != tc.status || !strings.Contains(response.Body.String(), tc.contains) {
			t.Fatalf("source DTO status%d diagnostic%s", response.Code, response.Body.String())
		}
	}
	response := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp-servers", `["positional","/outside/tool",[],{},{}]`)
	if response.Code != 200 {
		t.Fatal("source positional/default DTO refused", response.Code, response.Body.String())
	}
	var server mcp.LegacyServer
	json.Unmarshal(response.Body.Bytes(), &server)
	response = f.request(t, "root", "PATCH", "/api/v1/mcp-servers/"+server.ID, `{"command":null,"args":null,"env":null,"secret_env":null,"enabled":null,"unknown":{"nested":true}}`)
	if response.Code != 200 {
		t.Fatal("source optional null/unknown DTO refused", response.Code, response.Body.String())
	}
	row, err := mcprepo.NewLegacy(f.store).Get(context.Background(), server.ID)
	if err != nil || row.Command != "/outside/tool" || row.Enabled {
		t.Fatal("null optional changed stored row")
	}
}

func TestSourceLegacyHTTPDuplicateCreateKeepsConflictWithUnavailableCredentials(t *testing.T) {
	t.Parallel()
	f, launchers, _ := legacyFixture(t)
	server := createLegacy(t, f)
	options := f.handler.options
	options.Secrets = legacyFaultSecrets{base: f.secrets, getErr: errors.New("fixture locked"), putErr: errors.New("fixture locked")}
	h, err := NewLegacy(LegacyOptions{Options: options, Launchers: launchers})
	if err != nil {
		t.Fatal(err)
	}
	f.handler = h
	response := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp-servers", `{"name":"old","command":"x","enabled":true,"secret_env":{"TOKEN":"synthetic-duplicate"}}`)
	if response.Code != http.StatusConflict {
		t.Fatal(response.Code, response.Body.String())
	}
	raw, found, err := f.secrets.Get(*server.SecretRef)
	if err != nil || !found || !strings.Contains(raw, "synthetic-env") || strings.Contains(raw, "synthetic-duplicate") {
		t.Fatal("duplicate Direct registration changed the original credential", err)
	}
}

type recordedLegacyCreateSecrets struct {
	secrets.SecretStore
	lastPut   string
	beforePut func() error
}

func (s *recordedLegacyCreateSecrets) Put(key, value string) error {
	if err := s.beforePut(); err != nil {
		return err
	}
	s.lastPut = key
	return s.SecretStore.Put(key, value)
}

func TestSourceLegacyHTTPCreateRollsBackOwnerPolicyOrCredentialMetadataFailure(t *testing.T) {
	t.Parallel()
	for _, fault := range []struct {
		name, trigger string
	}{
		{"policy", `CREATE TRIGGER fixture_fail_owner_policy BEFORE UPDATE ON resource_access_policies
			WHEN NEW.resource_kind='mcp_server' AND NEW.revision>1
			BEGIN SELECT RAISE(ABORT,'fixture policy unavailable'); END`},
		{"secret metadata", `CREATE TRIGGER fixture_fail_secret_meta BEFORE INSERT ON mcp_servers
			WHEN NEW.secret_ref IS NOT NULL
			BEGIN SELECT RAISE(ABORT,'fixture credential metadata unavailable'); END`},
	} {
		t.Run(fault.name, func(t *testing.T) {
			f, launchers, _ := legacyFixture(t)
			if _, err := f.store.Writer.Exec(fault.trigger); err != nil {
				t.Fatal(err)
			}
			secretWrites := &recordedLegacyCreateSecrets{SecretStore: f.secrets, beforePut: func() error {
				available, err := f.store.TryWithWrite(t.Context(), func(*sql.Tx) error { return nil })
				if err != nil {
					return err
				}
				if !available {
					return errors.New("fixture writer held during credential staging")
				}
				return nil
			}}
			options := f.handler.options
			options.Secrets = secretWrites
			h, err := NewLegacy(LegacyOptions{Options: options, Launchers: launchers})
			if err != nil {
				t.Fatal(err)
			}
			f.handler = h
			response := f.request(t, "root", "POST", "/api/v1/workspaces/ws/mcp-servers", `{"name":"partial-policy","command":"x","enabled":true,"secret_env":{"TOKEN":"synthetic"}}`)
			if response.Code < 400 {
				t.Fatal("failed Direct registration returned success")
			}
			rows, err := mcprepo.NewLegacy(f.store).ListForWorkspace(t.Context(), "ws")
			if err != nil || len(rows) != 0 {
				t.Fatal("failed transaction left a Direct registration", err)
			}
			if secretWrites.lastPut == "" {
				t.Fatal("SQLite writer was unavailable during credential staging")
			}
			if _, found, err := f.secrets.Get(secretWrites.lastPut); err != nil || found {
				t.Fatal("failed DB write left staged credentials", err)
			}
			var count int
			if err := f.store.Reader.QueryRowContext(t.Context(), `SELECT count(*) FROM resource_access_policies WHERE resource_kind='mcp_server'`).Scan(&count); err != nil || count != 0 {
				t.Fatal("failed transaction left a resource policy", err)
			}
		})
	}
}

type legacyBlockingSecrets struct {
	base    secrets.SecretStore
	entered chan struct{}
	release <-chan struct{}
}

func (s legacyBlockingSecrets) Get(key string) (string, bool, error) {
	close(s.entered)
	<-s.release
	return s.base.Get(key)
}
func (s legacyBlockingSecrets) Put(key, value string) error { return s.base.Put(key, value) }
func (s legacyBlockingSecrets) Delete(key string) error     { return s.base.Delete(key) }
func TestSourceLegacyHTTPSecretLockSpansReadThroughMetadataAcrossSurfaces(t *testing.T) {
	t.Parallel()
	f, launchers, _ := legacyFixture(t)
	server := createLegacy(t, f)
	control, err := New(f.handler.options)
	if err != nil {
		t.Fatal(err)
	}
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	defer releaseOnce.Do(func() { close(release) })
	options := f.handler.options
	options.Secrets = legacyBlockingSecrets{base: f.secrets, entered: entered, release: release}
	legacy, err := NewLegacy(LegacyOptions{Options: options, Launchers: launchers})
	if err != nil {
		t.Fatal(err)
	}
	send := func(handler *Handler, body, path string) *httptest.ResponseRecorder {
		request := httptest.NewRequest("PATCH", "http://fixture"+path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Authorization", "Bearer "+f.tokens["root"])
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		return response
	}
	legacyDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		legacyDone <- send(legacy, `{"secret_env":{"TOKEN":"synthetic-next"}}`, "/api/v1/mcp-servers/"+server.ID)
	}()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("legacy did not enter actual secret read")
	}
	controlDone := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		controlDone <- send(control, `{"secret_headers":{"X-Key":"synthetic-header"}}`, "/api/v1/mcp/servers/"+server.ID)
	}()
	select {
	case <-controlDone:
		t.Fatal("control-plane secret write bypassed shared held lock")
	case <-time.After(50 * time.Millisecond):
	}
	releaseOnce.Do(func() { close(release) })
	for _, done := range []chan *httptest.ResponseRecorder{legacyDone, controlDone} {
		select {
		case response := <-done:
			if response.Code != 200 {
				t.Fatal(response.Code, response.Body.String())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("shared secret update failed to join")
		}
	}
	raw, _, _ := f.secrets.Get("mcp-" + server.ID)
	var blob map[string]map[string]string
	if json.Unmarshal([]byte(raw), &blob) != nil || blob["env"]["TOKEN"] != "synthetic-next" || blob["headers"]["X-Key"] != "synthetic-header" {
		t.Fatal("one surface reverted the other's secret map")
	}
	row, err := mcprepo.NewRegistry(f.store).Get(context.Background(), server.ID)
	if err != nil || len(row.SecretEnvKeys) != 1 || len(row.SecretHeaderKeys) != 1 {
		t.Fatal("secret lock released before row metadata persistence")
	}
}
