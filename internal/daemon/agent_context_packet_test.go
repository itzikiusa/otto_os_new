package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestIntegratedAgentPacketsMissingRouteRed(t *testing.T) {
	t.Parallel()
	f, _, ws := workbenchActualFixture(t)
	for _, action := range []string{"preview", "send"} {
		status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/agents/missing/context-packet/"+action, `{}`, "", nil), 401)
	}
}
func TestIntegratedAgentPacketsActualSessionAndTypedContract(t *testing.T) {
	t.Parallel()
	f, token, ws := workbenchActualFixture(t)
	ctx := context.Background()
	a, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws, Kind: sessionmodel.Agent, Provider: "shell", CWD: t.TempDir(), CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws + "/agents/" + row.ID + "/context-packet/"
	for _, c := range []struct {
		method, tail, body, token string
		code                      int
	}{
		{"POST", "preview", `{"kind":"db","payload":{"password":"secret","z":1.0,"a":"世界"}}`, token, 200},
		{"POST", "preview", `["broker",null]`, token, 200},
		{"POST", "preview", `{"kind":{"api":null},"payload":true}`, token, 200},
		{"POST", "preview", `{"kind":"API","payload":{}}`, token, 422},
		{"POST", "preview", `{"Kind":"api","payload":{}}`, token, 422},
		{"POST", "preview", `{"kind":"api","Payload":{}}`, token, 422},
		{"POST", "preview", `{"kind":"api","kind":"db","payload":{}}`, token, 422},
		{"POST", "preview", `{"kind":"api","payload":1e400}`, token, 400},
		{"POST", "preview", `{}`, token, 422},
		{"POST", "send", `{"kind":"api","payload":null}`, token, 200},
		{"PURGE", "preview", `{}`, token, 405}, {"HEAD", "send", `{}`, token, 405},
		{"PURGE", "send", `{}`, "", 401}, {"POST", "preview", `{}`, "", 401},
	} {
		w := call(t, f.app.handler, c.method, base+c.tail, c.body, c.token, nil)
		status(t, w, c.code)
		if c.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal(w.Body.String())
		}
		if c.code == 200 && c.tail == "preview" && strings.Contains(c.body, "password") {
			if strings.Contains(w.Body.String(), `"secret"`) || !strings.Contains(w.Body.String(), `"password":"[redacted]"`) {
				t.Fatal(w.Body.String())
			}
		}
	}
	status(t, call(t, f.app.handler, "POST", strings.Replace(base, ws, "scratch", 1)+"preview", `{}`, token, nil), 404)
	w := call(t, f.app.handler, "POST", strings.Replace(base, ws, "foreign", 1)+"preview", `{"kind":"api","payload":null}`, token, nil)
	status(t, w, 404)
	if !strings.Contains(w.Body.String(), "session not found in workspace") {
		t.Fatal(w.Body.String())
	}
	if f.app.agentPackets.manager != f.app.sessions {
		t.Fatal("manager replaced")
	}
	f.app.agentPackets.Close()
	status(t, call(t, f.app.handler, "POST", base+"send", `{"kind":"api","payload":null}`, token, nil), 503)
	if _, e = f.app.sessions.Get(ctx, row.ID); e != nil {
		t.Fatal("borrowed manager closed", e)
	}
}
func TestAgentPacketSourcePrettyLabelsUTF8AndNumbers(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ kind, raw, want string }{
		{"api", `{"z":1.0,"a":"<>&世界\u2028"}`, "```context:api_response\n{\n  \"z\": 1.0,\n  \"a\": \"<>&世界\u2028\"\n}\n```"},
		{"db", `null`, "```context:db_result\nnull\n```"},
		{"broker", `[18446744073709551615,-0.0]`, "```context:broker_message\n[\n  18446744073709551615,\n  -0.0\n]\n```"},
	} {
		v, e := orderedjson.Decode([]byte(c.raw))
		if e != nil {
			t.Fatal(e)
		}
		s, e := agentPacketText(c.kind, v)
		if e != nil || s != c.want {
			t.Fatalf("%q want %q error %v", s, c.want, e)
		}
	}
}

type packetRecordingManager struct {
	agentPacketManager
	mu      sync.Mutex
	sent    chan []byte
	entered chan struct{}
	hold    bool
}

func (m *packetRecordingManager) Input(ctx context.Context, id string, b []byte) error {
	if m.entered != nil {
		close(m.entered)
	}
	if m.hold {
		<-ctx.Done()
		return ctx.Err()
	}
	m.sent <- append([]byte(nil), b...)
	return nil
}
func packetOwnedFixture(t *testing.T) (*bootFixture, string, string, string, *agentPacketRuntime, *packetRecordingManager) {
	t.Helper()
	f, token, ws := workbenchActualFixture(t)
	a, e := auth.New(f.store).Authenticate(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws, Kind: sessionmodel.Agent, Provider: "shell", CWD: t.TempDir(), CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	owner := f.app.agentPackets
	mock := &packetRecordingManager{agentPacketManager: owner.manager, sent: make(chan []byte, 4)}
	owner.manager = mock
	return f, token, ws, row.ID, owner, mock
}
func TestAgentPacketsDelayRedactReauthorizeAndOwnedClose(t *testing.T) {
	t.Parallel()
	f, token, ws, sid, owner, m := packetOwnedFixture(t)
	base := "/api/v1/workspaces/" + ws + "/agents/" + sid + "/context-packet/"
	body := `{"kind":"broker","payload":{"token":"never inject","message":"retained"}}`
	status(t, call(t, f.app.handler, "POST", base+"preview", body, token, nil), 200)
	select {
	case <-m.sent:
		t.Fatal("preview injected")
	default:
	}
	started := time.Now()
	status(t, call(t, f.app.handler, "POST", base+"send", body, token, nil), 200)
	select {
	case <-m.sent:
		t.Fatal("did not retain source settle delay")
	case <-time.After(700 * time.Millisecond):
	}
	select {
	case b := <-m.sent:
		if time.Since(started) < time.Second || strings.Contains(string(b), "never inject") || !strings.HasSuffix(string(b), "```\n") || !strings.Contains(string(b), `[redacted]`) {
			t.Fatal(string(b))
		}
	case <-time.After(3 * time.Second):
		t.Fatal("no delayed injection")
	}
	// No live PTY is needed: a blocked canonical input stand-in must be canceled
	// and joined by the owner before shared dependencies are released.
	m.entered = make(chan struct{})
	m.hold = true
	status(t, call(t, f.app.handler, "POST", base+"send", body, token, nil), 200)
	select {
	case <-m.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("input did not start")
	}
	done := make(chan struct{})
	go func() { owner.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("Close failed to cancel/join input")
	}
}
func TestAgentPacketsRechecksCurrentOwnerBeforeInput(t *testing.T) {
	t.Parallel()
	f, token, ws, sid, _, m := packetOwnedFixture(t)
	ctx := context.Background()
	a, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	// Root owner bypass is removed before the delayed recheck by using a
	// non-root creator whose membership is only editor.
	if _, e = f.store.Writer.Exec(`UPDATE users SET is_root=0 WHERE id=?`, a.EffectiveUser.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE workspace_members SET role='editor' WHERE workspace_id=? AND user_id=?`, ws, a.EffectiveUser.ID); e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.store).SetGrants(ctx, a.EffectiveUser.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/agents/"+sid+"/context-packet/send", `{"kind":"api","payload":42}`, token, nil), 200)
	other, _ := seedAccount(t, f, "packet-other", false)
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET created_by=? WHERE id=?`, other.ID, sid); e != nil {
		t.Fatal(e)
	}
	select {
	case b := <-m.sent:
		t.Fatalf("authority changed but injected %s", b)
	case <-time.After(1300 * time.Millisecond):
	}
}
func TestAgentPacketsCloseOriginalBodyIO(t *testing.T) {
	t.Parallel()
	f, token, ws, _, owner, _ := packetOwnedFixture(t)
	body := newUsageStalledBody()
	r := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/agents/missing/context-packet/preview", body)
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("Content-Type", "application/json")
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:1234"
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(time.Second):
		t.Fatal("body not admitted")
	}
	owner.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("body not closed/joined")
	}
}

func TestAgentPacketsFeatureOwnerAdminAndCredentialMatrix(t *testing.T) {
	t.Parallel()
	f, token, ws, sid, owner, _ := packetOwnedFixture(t)
	ctx := context.Background()
	root, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	editor, _ := seedAccount(t, f, "packet-editor", false)
	admin, _ := seedAccount(t, f, "packet-admin", false)
	view, _ := seedAccount(t, f, "packet-view", false)
	for _, c := range []struct {
		user identity.User
		role string
		cap  access.Capability
	}{{editor, "editor", access.Edit}, {admin, "admin", access.Edit}, {view, "admin", access.View}} {
		if _, e = f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,?)`, ws, c.user.ID, c.role); e != nil {
			t.Fatal(e)
		}
		if e = access.NewGrantsRepo(f.store).SetGrants(ctx, c.user.ID, []access.Grant{{Feature: access.Agents, Capability: c.cap}}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, sid); e != nil {
		t.Fatal(e)
	}
	request := func(actor auth.Context, method, body string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "/api/v1/workspaces/"+ws+"/agents/"+sid+"/context-packet/preview", strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, actor))
		w := httptest.NewRecorder()
		owner.http.ServeHTTP(w, r)
		return w
	}
	for _, c := range []struct {
		actor        auth.Context
		method, body string
		want         int
	}{
		{auth.Context{EffectiveUser: editor}, "POST", `{"kind":"api","payload":{}}`, 403},
		{auth.Context{EffectiveUser: admin}, "POST", `{"kind":"api","payload":{}}`, 200},
		{auth.Context{EffectiveUser: view}, "POST", `{}`, 403},
		{auth.Context{EffectiveUser: view}, "GET", `{}`, 403},
		{auth.Context{EffectiveUser: editor}, "PURGE", `{}`, 405},
		{auth.Context{EffectiveUser: editor}, "POST", `{}`, 422},
		{auth.Context{EffectiveUser: root.EffectiveUser, ManagedSessionID: &sid}, "POST", `{}`, 403},
		{auth.Context{EffectiveUser: root.EffectiveUser, Scope: &auth.SessionScope{OTPPending: true}}, "POST", `{}`, 403},
		{auth.Context{EffectiveUser: root.EffectiveUser, MCPOnly: true}, "POST", `{}`, 403},
		{auth.Context{EffectiveUser: root.EffectiveUser, Scope: &auth.SessionScope{}}, "POST", `{}`, 403},
	} {
		w := request(c.actor, c.method, c.body)
		status(t, w, c.want)
	}
	// A pending send is owned; Close cancels its source settle timer and joins it.
	start := time.Now()
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws+"/agents/"+sid+"/context-packet/send", `{"kind":"api","payload":null}`, token, nil), 200)
	owner.Close()
	if time.Since(start) > 800*time.Millisecond {
		t.Fatal("Close waited for canceled settle timer")
	}
}
