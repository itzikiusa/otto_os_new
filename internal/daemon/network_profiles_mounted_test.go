package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/sessionnetwork"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func TestNetworkProfileMountedSourceCRUDAndMethodAdmission(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	var creator string
	if e := f.store.Reader.QueryRowContext(context.Background(), "SELECT id FROM users WHERE username=?", "repo-rules-root").Scan(&creator); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.ExecContext(context.Background(), "INSERT INTO connections(id,workspace_id,name,kind,params_json,created_by,created_at) VALUES('network-crud-ssh',?,'Office','ssh','{}',?,'2026-01-01T00:00:00Z')", ws, creator); e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/network-profiles"
	for _, method := range []string{"GET", "POST", "PURGE"} {
		status(t, call(t, f.app.handler, method, path, "", "", nil), 401)
	}
	status(t, call(t, f.app.handler, "PURGE", path, "", token, nil), 405)
	input := `{"name":"Office","ssh_connection_id":"network-crud-ssh","endpoints":[{"name":"db","remote_host":"db.internal","remote_port":5432}]}`
	response := call(t, f.app.handler, "POST", path, input, token, nil)
	status(t, response, 200)
	var profile sessionnetwork.Profile
	if e := json.Unmarshal(response.Body.Bytes(), &profile); e != nil {
		t.Fatal(e)
	}
	if profile.Name != "Office" || profile.Archived || profile.WorkspaceID != ws || profile.Version != 1 || profile.CreatedBy != creator || len(profile.Endpoints) != 1 {
		t.Fatal(profile)
	}
	one := "/api/v1/network-profiles/" + profile.ID
	status(t, call(t, f.app.handler, "GET", one, "", token, nil), 200)
	list := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, list, 200)
	var profiles []sessionnetwork.Profile
	if e := json.Unmarshal(list.Body.Bytes(), &profiles); e != nil || len(profiles) != 1 {
		t.Fatal(profiles, e)
	}
	update := `{"name":"Revised","ssh_connection_id":"network-crud-ssh","endpoints":[["db","other.internal",5433]],"version":1}`
	response = call(t, f.app.handler, "PUT", one, update, token, nil)
	status(t, response, 200)
	if e := json.Unmarshal(response.Body.Bytes(), &profile); e != nil || profile.Version != 2 || profile.Name != "Revised" {
		t.Fatal(profile, e)
	}
	status(t, call(t, f.app.handler, "PUT", one, update, token, nil), 409)
	status(t, call(t, f.app.handler, "DELETE", one, "", token, nil), 405)
	status(t, call(t, f.app.handler, "POST", path, `{"Name":"wrongcase","ssh_connection_id":"network-crud-ssh","endpoints":[]}`, token, nil), 422)
	status(t, call(t, f.app.handler, "POST", path, `["Positional","network-crud-ssh",[["db","localhost",5432]]]`, token, nil), 200)
	status(t, call(t, f.app.handler, "PUT", one, `{"name":"bad","ssh_connection_id":"network-crud-ssh","endpoints":[],"Version":2}`, token, nil), 422)
	f.app.manualHTTP.Close()
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 503)
}

func TestNetworkProfileMountedLegacyAndEnforcedVisibility(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	ctx := context.Background()
	user, userToken := seedAccount(t, f, "network-profile-viewer", false)
	if e := workspaces.New(f.store).SetMember(ctx, ws, user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e := f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.ExecContext(ctx, "INSERT INTO connections(id,workspace_id,name,kind,params_json,created_by,created_at) VALUES('network-visibility-ssh',?,'Private SSH','ssh','{}',?,'2026-01-01T00:00:00Z')", ws, user.ID); e != nil {
		t.Fatal(e)
	}
	input := sessionnetwork.ProfileInput{Name: "Private", SSHConnectionID: "network-visibility-ssh", Endpoints: []sessionnetwork.Endpoint{{Name: "db", RemoteHost: "localhost", RemotePort: 5432}}}
	profile, e := sessionnetwork.NewRepo(f.store).Create(ctx, ws, user.ID, input)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws + "/network-profiles"
	one := "/api/v1/network-profiles/" + profile.ID
	checkList := func(want int) {
		t.Helper()
		r := call(t, f.app.handler, "GET", path, "", userToken, nil)
		status(t, r, 200)
		var profiles []sessionnetwork.Profile
		if e := json.Unmarshal(r.Body.Bytes(), &profiles); e != nil || len(profiles) != want {
			t.Fatal(profiles, e)
		}
	}
	checkList(0)
	status(t, call(t, f.app.handler, "GET", one, "", userToken, nil), 403)
	policies := access.NewResourceAccessRepo(f.store)
	policy, e := policies.GetPolicy(ctx, access.Connection, input.SSHConnectionID)
	if e != nil {
		t.Fatal(e)
	}
	policy.Mode = access.Legacy
	policy, e = policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: user.ID})
	if e != nil {
		t.Fatal(e)
	}
	checkList(0)
	status(t, call(t, f.app.handler, "GET", one, "", userToken, nil), 403)
	if e = f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Connections, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	checkList(1)
	status(t, call(t, f.app.handler, "GET", one, "", userToken, nil), 200)
	// HEAD retains source feature middleware's write-classification for globals,
	// then executes the ordinary Viewer leaf and suppresses representation bytes.
	head := call(t, f.app.handler, "HEAD", one, "", userToken, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD emitted body", head.Body.String())
	}
	status(t, call(t, f.app.handler, "PUT", one, `{"name":"x","ssh_connection_id":"network-visibility-ssh","endpoints":[["db","localhost",5432]],"version":1}`, userToken, nil), 403)
	policy.Mode = access.Enforced
	policy.Rules = []access.AccessRule{{ID: "network-visibility-allow", SubjectKind: access.SubjectUser, SubjectID: user.ID, Effect: access.Allow, Operations: []string{"discover", "shell"}, GrantableOperations: []string{}}}
	policy, e = policies.PutPolicy(ctx, policy, policy.Revision, access.AccessActor{RealUserID: user.ID})
	if e != nil {
		t.Fatal(e)
	}
	if e = f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	checkList(1)
	status(t, call(t, f.app.handler, "GET", one, "", userToken, nil), 200)
	status(t, call(t, f.app.handler, "HEAD", one, "", userToken, nil), 403)
	// Unsupported methods authenticate/feature-check without looking up IDs or bodies.
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/network-profiles/missing", "", userToken, nil), 403)
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/network-profiles/missing", "", token, nil), 405)
}
func TestNetworkProfileMountedCloseJoinsOriginalRequestIO(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	held := &independentHeldBody{started: make(chan struct{}), release: make(chan struct{}), data: strings.NewReader(`{"name":"Private","ssh_connection_id":"unused","endpoints":[]}`)}
	defer held.Close()
	req := httptest.NewRequest("POST", "/api/v1/workspaces/"+ws+"/network-profiles", nil)
	req.Body = held
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:32123"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	response := httptest.NewRecorder()
	done := make(chan struct{})
	go func() { defer close(done); f.app.handler.ServeHTTP(response, req) }()
	select {
	case <-held.started:
	case <-time.After(time.Second):
		t.Fatal("mounted handler never admitted request body")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		held.Close()
		<-closed
		t.Fatal("close did not interrupt original body")
	}
	if !held.closed.Load() {
		t.Fatal("close did not fence original body callback")
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("close returned without joining handler")
	}
	if response.Code == 200 {
		t.Fatal("mutation succeeded after close", response.Body.String())
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed store closed", e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws+"/network-profiles", "", token, nil), 503)
}

func TestNetworkProfileMountedCredentialRejectionsDoNotConsumeBody(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	actor, e := auth.New(f.store).Authenticate(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name    string
		a       auth.Context
		message string
	}{
		{"mcp", func() auth.Context { a := actor; a.MCPOnly = true; return a }(), "mcp-restricted"},
		{"managed-readonly", func() auth.Context { a := actor; id := "missing-readonly"; a.ManagedSessionID = &id; return a }(), "read-only"},
		{"pending-share", func() auth.Context {
			a := actor
			a.Scope = &auth.SessionScope{SessionID: "private", OTPPending: true}
			return a
		}(), "email-OTP"},
		{"share", func() auth.Context { a := actor; a.Scope = &auth.SessionScope{SessionID: "private"}; return a }(), "single session"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, method := range []string{"POST", "PURGE"} {
				body := newUsageStalledBody()
				defer body.Close()
				r := httptest.NewRequest(method, "/api/v1/workspaces/"+ws+"/network-profiles", nil)
				r.Body = body
				r.Host = "localhost"
				r.RemoteAddr = "127.0.0.1:32123"
				r.Header.Set("Content-Type", "application/json")
				r = r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, tc.a))
				w := httptest.NewRecorder()
				f.app.handler.ServeHTTP(w, r)
				if w.Code != 403 || !strings.Contains(w.Body.String(), tc.message) {
					t.Fatal(w.Code, w.Body.String())
				}
				usageBodyUntouched(t, body)
			}
		})
	}
}
func TestNetworkProfileMountedWireStringsAndStrictExtraction(t *testing.T) {
	f, token, ws := repoRulesPrivateFixture(t)
	path := "/api/v1/workspaces/" + ws + "/network-profiles"
	var creator string
	if e := f.store.Reader.QueryRowContext(context.Background(), "SELECT id FROM users WHERE username='repo-rules-root'").Scan(&creator); e != nil {
		t.Fatal(e)
	}
	if _, e := f.store.Writer.ExecContext(context.Background(), "INSERT INTO connections(id,workspace_id,name,kind,params_json,created_by,created_at) VALUES('network-wire-ssh',?,'SSH','ssh','{}',?,'2026-01-01T00:00:00Z')", ws, creator); e != nil {
		t.Fatal(e)
	}
	r := call(t, f.app.handler, "POST", path, `{"name":"<safe>&\u2028tail","ssh_connection_id":"network-wire-ssh","endpoints":[["db","localhost",5432]]}`, token, nil)
	status(t, r, 200)
	if !strings.Contains(r.Body.String(), "<safe>&\u2028tail") {
		t.Fatal("source response string escaped", r.Body.String())
	}
	for _, body := range []string{`{"name":"x","name":"y","ssh_connection_id":"network-wire-ssh","endpoints":[]}`, `{"name":"x","ssh_connection_id":"network-wire-ssh","endpoints":[["db","localhost",65536]]}`, `{"name":"x","ssh_connection_id":"network-wire-ssh","endpoints":[["db","localhost",-1]]}`, `{"name":"x","ssh_connection_id":"network-wire-ssh","endpoints":[["db","localhost",5432]],"archived":null}`} {
		status(t, call(t, f.app.handler, "POST", path, body, token, nil), 422)
	}
	status(t, call(t, f.app.handler, "POST", path, `{`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", path, `{}`, token, func(r *http.Request) { r.Header.Del("Content-Type") }), 415)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/scratch/network-profiles", "", token, nil), 404)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/%FF/network-profiles", "", token, nil), 400)
}

func TestNetworkProfileSourceOriginalSevenValidationAssertions(t *testing.T) {
	original := func() sessionnetwork.ProfileInput {
		var p sessionnetwork.ProfileInput
		if e := json.Unmarshal([]byte(`{"name":"Office","ssh_connection_id":"ssh","endpoints":[{"name":"database","remote_host":"db.internal","remote_port":5432,"host_env":"PGHOST","port_env":"PGPORT"}]}`), &p); e != nil {
			t.Fatal(e)
		}
		return p
	}
	p := original()
	if e := p.Validate(); e != nil {
		t.Fatal("original valid", e)
	}
	path := "PATH"
	p.Endpoints[0].HostEnv = &path
	if p.Validate() == nil {
		t.Fatal("original PATH mapping accepted")
	}
	dbhost := "DB_HOST"
	p.Endpoints[0].HostEnv = &dbhost
	p.Endpoints[0].RemoteHost = "db:5432:other"
	if p.Validate() == nil {
		t.Fatal("original colon host accepted")
	}
	p.Endpoints[0].RemoteHost = "[2001:db8::1]"
	if e := p.Validate(); e != nil {
		t.Fatal("original bracketed IPv6", e)
	}
	p = original()
	p.Endpoints = append(p.Endpoints, p.Endpoints[0])
	p.Endpoints[1].Name = "DATABASE"
	if p.Validate() == nil {
		t.Fatal("original case-insensitive duplicate accepted")
	}
	p.Endpoints[1].Name = "other"
	if p.Validate() == nil {
		t.Fatal("original duplicate env accepted")
	}
	p.Endpoints = p.Endpoints[:1]
	p.Endpoints[0].RemotePort = 0
	if p.Validate() == nil {
		t.Fatal("original zero port accepted")
	}
}
