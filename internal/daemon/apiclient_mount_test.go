package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/access"
	"otto/internal/apiclient"
	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// Exercises only the real application handler with its single owned Store/auth
// and private host adapters. No second feature runtime, helper or installed CLI.
func TestIntegratedAPIClientMountedSourceRESTShapes(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	base := "/api/v1/workspaces/private/api-client/"
	routes := []struct{ method, path string }{
		{"GET", "collections"}, {"PATCH", "collections/x"}, {"GET", "collections/x/openapi"},
		{"GET", "requests"}, {"GET", "requests/summaries"}, {"GET", "requests/x"},
		{"GET", "environments"}, {"PATCH", "environments/x"}, {"POST", "environments/x/activate"},
		{"GET", "storage"}, {"POST", "storage/prune"}, {"GET", "history"}, {"GET", "history/summaries"}, {"GET", "history/x"},
		{"GET", "cookies"}, {"GET", "automations"}, {"PATCH", "automations/x"}, {"POST", "automations/x/run"}, {"GET", "automation-runs"}, {"GET", "automation-runs/x"}, {"POST", "automation-runs/x/cancel"},
		{"POST", "execute"}, {"GET", "overview"}, {"GET", "responses/x/raw"},
	}
	for _, route := range routes {
		t.Run(route.method+route.path, func(t *testing.T) { status(t, call(t, f.app.handler, route.method, base+route.path, "", "", nil), 401) })
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/api-client/import-curl", "", "", nil), 401)
	_, root := seedAccount(t, f, "api-mounted-routes-root", true)
	for _, tc := range []struct {
		tail string
		want int
	}{
		// Source cookies exists with GET/HEAD/DELETE; POST is a method fallback.
		{"cookies", 405},
		// These POST routes exist; missing automation/run IDs return entity 404.
		{"automations/x/run", 404}, {"automation-runs/x/cancel", 404},
		// Empty/trailing segments remain absent route shapes.
		{"collections/", 404}, {"collections//openapi", 404},
	} {
		status(t, call(t, f.app.handler, "POST", base+tc.tail, "", root, nil), tc.want)
	}
	// Saved execution now has its real route; source JSON extraction precedes lookup.
	status(t, call(t, f.app.handler, "POST", base+"requests/x/execute", "", root, nil), 415)
	// Mounted source JSON extractor rejects an empty request without a content type.
	status(t, call(t, f.app.handler, "POST", base+"grpc/describe", "", root, nil), 415)
	status(t, call(t, f.app.handler, "POST", base+"oauth2/token", "", root, nil), 415)
	status(t, call(t, f.app.handler, "PUT", base+"execute", "", root, nil), 405)
}
func TestIntegratedAPIClientRealSecretsBindingManagedAuthorityAndHistory(t *testing.T) {
	vault := secrets.NewFileStore(t.TempDir())
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = vault })
	owner, token := seedAccount(t, f, "api-mounted-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "API private fixture", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/api-client/"
	// Explicit workspace opt-in, exactly as source: tests never weaken the
	// daemon's default private-address refusal or inject an allow-all transport.
	if _, e = f.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true}}' WHERE id=?`, ws.ID); e != nil {
		t.Fatal(e)
	}
	var sends atomic.Int32
	const secret = "mounted-private-token"
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sends.Add(1)
		if r.Header.Get("Authorization") != "Bearer "+secret {
			t.Error("stored credential was not resolved")
		}
		w.Header().Set("Content-Type", "text/plain")
		io.WriteString(w, secret)
	}))
	defer peer.Close()
	create, _ := json.Marshal(map[string]any{"name": "Saved binding", "method": "GET", "url": peer.URL, "auth": map[string]any{"type": "bearer", "token": secret}})
	w := call(t, f.app.handler, "POST", base+"requests", string(create), token, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), secret) {
		t.Fatal("saved request disclosed credential", w.Body.String())
	}
	var saved apiclient.Request
	if e = json.Unmarshal(w.Body.Bytes(), &saved); e != nil {
		t.Fatal(e)
	}
	if saved.ID == "" {
		t.Fatal("request not persisted")
	}
	execute := func(token, target string, confirm bool) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]any{"method": "GET", "url": target, "auth": saved.Auth, "confirm_new_host": confirm})
		return call(t, f.app.handler, "POST", base+"execute", string(body), token, nil)
	}
	w = execute(token, peer.URL, false)
	status(t, w, 200)
	var response apiclient.Response
	if e = json.Unmarshal(w.Body.Bytes(), &response); e != nil || response.Body != secret || sends.Load() != 1 {
		t.Fatal(e, w.Body.String(), sends.Load())
	}
	session, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Mounted API agent", CWD: ws.RootPath, CreatedBy: owner.ID, Meta: json.RawMessage(`{"read_only":false}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), owner.ID, session.ID)
	if e != nil {
		t.Fatal(e)
	}
	w = execute(managed, peer.URL, false)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), secret) || !strings.Contains(w.Body.String(), apiclient.SecretMask) || sends.Load() != 2 {
		t.Fatal("managed output not scrubbed", w.Body.String(), sends.Load())
	}
	otherHost := strings.Replace(peer.URL, "127.0.0.1", "localhost", 1)
	status(t, execute(token, otherHost, false), 409)
	status(t, execute(managed, otherHost, true), 409)
	if sends.Load() != 2 {
		t.Fatal("unconfirmed/agent-confirmed credential reached new host", sends.Load())
	}
	status(t, execute(token, otherHost, true), 200)
	if sends.Load() != 3 {
		t.Fatal(sends.Load())
	}
	w = call(t, f.app.handler, "GET", base+"history", "", token, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), secret) {
		t.Fatal("history disclosed plaintext credential", w.Body.String())
	}
	rows, e := apiclient.NewRepository(f.store).ListHistory(context.Background(), ws.ID, apiclient.HistoryQuery{Limit: 20})
	if e != nil || len(rows) != 3 {
		t.Fatal("mounted execution history not shared", len(rows), e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, session.ID); e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "POST", base+"execute", "{", managed, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") || sends.Load() != 3 {
		t.Fatal(w.Body.String(), sends.Load())
	}
	w = call(t, f.app.handler, "HEAD", base+"collections", "", token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD leaked representation", w.Body.String())
	}
	// Feature and workspace axes remain independent for actual signed-in users.
	viewer, viewToken := seedAccount(t, f, "api-mounted-viewer", false)
	if e = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base+"collections", "", viewToken, nil), 403)
	if e = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base+"collections", "", viewToken, nil), 403)
	if e = workspaces.New(f.store).SetMember(context.Background(), ws.ID, viewer.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base+"collections", "", viewToken, nil), 200)
	status(t, call(t, f.app.handler, "POST", base+"execute", "{", viewToken, nil), 403)
	if e = f.app.grants.SetGrants(context.Background(), viewer.ID, []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	w = call(t, f.app.handler, "POST", base+"execute", "{", viewToken, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "editor") {
		t.Fatal(w.Body.String())
	}
}
