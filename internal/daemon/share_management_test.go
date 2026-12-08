package daemon

import (
	"context"
	"encoding/json"
	"net"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/secrets"
	"otto/internal/secretshttp"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/sharemanagement"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

type shareHostView struct {
	port uint16
	live bool
}

func (v *shareHostView) LivePort() (uint16, bool) { return v.port, v.live }
func TestDaemonShareManagementActualGraphAuthRevocationPostureAndSecrets(t *testing.T) {
	ctx := context.Background()
	legacy := &credentialFixture{}
	selected, control := ownedCredentialBundleWithOptions(t.TempDir(), secrets.Options{Mode: "file", Backend: &credentialMemoryBackend{values: map[string]string{}}}, legacy)
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = selected })
	user, token := seedAccount(t, f, "private-share-owner", true)
	ws, e := workspaces.New(f.store).Create(ctx, "private sharing", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", CWD: t.TempDir(), CreatedBy: user.ID, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	r, e := composeShareManagement(ctx, f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.sessions, f.app.eventBus, f.app.automation, f.options, shareManagementHostOptions{Control: control, Transport: &shareHostView{7701, true}, PrimaryLANIP: func() net.IP { return net.ParseIP("192.168.1.20") }})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := dispatchShareManagement(f.app.handler, r)
	base := "/api/v1/sessions/" + row.ID
	status(t, call(t, h, "GET", base+"/shares", "", "", nil), 401)
	w := call(t, h, "POST", base+"/share", `{"role":"viewer"}`, token, nil)
	status(t, w, 200)
	var minted sharemanagement.CreateShareResponse
	if e = json.Unmarshal(w.Body.Bytes(), &minted); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, h, "GET", "/api/v1/auth/shares", "", token, nil), 200)
	ev := f.app.sessions.EvictSignal(row.ID)
	defer ev.Close()
	status(t, call(t, h, "DELETE", "/api/v1/auth/shares/"+minted.Info.ID, "", token, nil), 204)
	if _, e = auth.New(f.store).Authenticate(ctx, minted.Token); e == nil {
		t.Fatal("actual revoked token still works")
	}
	agent, _, e := auth.New(f.store).IssueSessionAPIToken(ctx, user.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, h, "POST", "/api/v1/admin/secrets/reset-store", `{"confirm":"bad"}`, "", nil), 401)
	agentBad := call(t, h, "POST", "/api/v1/admin/secrets/reset-store", `{"confirm":"bad"}`, agent, nil)
	status(t, agentBad, 403)
	if !strings.Contains(agentBad.Body.String(), "cannot reveal or mint credentials") {
		t.Fatal("source class must precede JSON", agentBad.Body.String())
	}
	w = call(t, h, "GET", "/api/v1/admin/secrets/status", "", agent, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "cannot reveal or mint credentials") {
		t.Fatal(w.Body.String())
	}
	status(t, call(t, h, "GET", "/api/v1/security-posture", "", agent, nil), 200)
	w = call(t, h, "GET", "/api/v1/security-posture", "", token, nil)
	status(t, w, 200)
	if !strings.Contains(w.Body.String(), `"network_listener_port":7701`) {
		t.Fatal(w.Body.String())
	}
	if e = selected.Put("owned-fixture", "private-value"); e != nil {
		t.Fatal(e)
	}
	w = call(t, h, "GET", "/api/v1/admin/secrets/status", "", token, nil)
	status(t, w, 200)
	if strings.Contains(w.Body.String(), "owned-fixture") || strings.Contains(w.Body.String(), "private-value") {
		t.Fatal("secret exposed")
	}
	status(t, call(t, h, "POST", "/api/v1/admin/secrets/secure", `{"confirm":false}`, token, nil), 400)
	status(t, call(t, h, "POST", "/api/v1/admin/secrets/secure", `{"confirm":true}`, token, nil), 200)
	if control.Status().Mode != secrets.Encrypted {
		t.Fatal("actual selected control not migrated")
	}
	var n int
	if e = f.store.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE action='secrets.secure'`).Scan(&n); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	r.Close()
	status(t, call(t, h, "GET", "/api/v1/admin/secrets/status", "", token, nil), 503)
	closedHead := call(t, h, "HEAD", "/api/v1/admin/secrets/status", "", token, nil)
	status(t, closedHead, 503)
	if closedHead.Body.Len() != 0 {
		t.Fatal("closed HEAD returned body", closedHead.Body.String())
	}
	if e = f.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	if legacy.puts != 0 || legacy.deletes != 0 {
		t.Fatal("compatibility source mutated")
	}
}
func TestDaemonShareManagementNilControlAndForeignControl(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	_, token := seedAccount(t, f, "private-share-no-control", true)
	compose := func(c secretshttp.ManagedStore) (*shareManagementRuntime, error) {
		return composeShareManagement(context.Background(), f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.sessions, f.app.eventBus, f.app.automation, f.options, shareManagementHostOptions{Control: c})
	}
	r, e := compose(nil)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := dispatchShareManagement(f.app.handler, r)
	w := call(t, h, "GET", "/api/v1/admin/secrets/status", "", token, nil)
	status(t, w, 404)
	if !strings.Contains(w.Body.String(), "no managed secret store") {
		t.Fatal(w.Body.String())
	}
	_, foreign := ownedCredentialBundleWithOptions(t.TempDir(), secrets.Options{Mode: "file", Backend: &credentialMemoryBackend{values: map[string]string{}}}, &credentialFixture{})
	if r, e := compose(foreign); e == nil || r != nil {
		if r != nil {
			r.Close()
		}
		t.Fatal("foreign control accepted")
	}
}

func TestDaemonShareManagementSecretJSONExtractorPrecedesHandlerRootCheck(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	user, token := seedAccount(t, f, "private-granted-secret-reader", false)
	if e := f.app.grants.SetGrants(context.Background(), user.ID, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	r, e := composeShareManagement(context.Background(), f.store, auth.New(f.store), authRoutePolicy{store: f.store, grants: f.app.grants}, f.app.sessions, f.app.eventBus, f.app.automation, f.options, shareManagementHostOptions{})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	h := dispatchShareManagement(f.app.handler, r)
	for _, path := range []string{"/api/v1/admin/secrets/secure", "/api/v1/admin/secrets/reset-store"} {
		w := call(t, h, "POST", path, `{"confirm":"bad"}`, token, nil)
		if w.Code != 422 {
			t.Fatalf("source Axum JSON before handler require_root: %s status%d %s", path, w.Code, w.Body.String())
		}
	}
}
