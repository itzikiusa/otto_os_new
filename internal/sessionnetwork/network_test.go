package sessionnetwork

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sshplan"
	"otto/internal/state"
	"otto/internal/workspaces"
)

func pointer(s string) *string { return &s }
func input() ProfileInput {
	return ProfileInput{Name: " Office ", SSHConnectionID: "ssh", Endpoints: []Endpoint{{Name: "db", RemoteHost: "db.internal", RemotePort: 5432, HostEnv: pointer("PGHOST"), PortEnv: pointer("PGPORT")}}}
}
func fixture(t *testing.T) (*state.Store, identity.User, workspaces.Workspace, *Repo) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	u, e := identity.New(s).Create(ctx, "network-user", "hash", "Network User", false)
	if e != nil {
		t.Fatal(e)
	}
	w, e := workspaces.New(s).Create(ctx, "Workspace", "/tmp", u.ID)
	if e != nil {
		t.Fatal(e)
	}
	_, e = s.Writer.ExecContext(ctx, `INSERT INTO connections(id,workspace_id,name,kind,params_json,created_by,created_at) VALUES('ssh',?,'Office','ssh','{"host":"office","user":"user"}',?,'2026-01-01T00:00:00Z')`, w.ID, u.ID)
	if e != nil {
		t.Fatal(e)
	}
	return s, u, w, NewRepo(s)
}
func kind(t *testing.T, e error, want core.Kind) {
	t.Helper()
	var v core.Error
	if !errors.As(e, &v) || v.Kind != want {
		t.Fatalf("error %v want %v", e, want)
	}
}

func TestProfileValidationExactMappingsAndHostRules(t *testing.T) {
	p := input()
	if e := p.Validate(); e != nil {
		t.Fatal(e)
	}
	for _, host := range []string{"db.internal", "127.0.0.1", "_service", "[2001:db8::1]"} {
		if !ValidHost(host) {
			t.Fatal(host)
		}
	}
	for _, host := range []string{"", "-host", "2001:db8::1", "[::1%lo0]", "db:5432:other", "x y", strings.Repeat("a", 254)} {
		if ValidHost(host) {
			t.Fatal(host)
		}
	}
	for _, bad := range []string{"PATH", "OTTO_DB_HOST", "LD_DB_HOST", "DYLD_DB_HOST", "lower_HOST", "DB_PORT"} {
		p := input()
		p.Endpoints[0].HostEnv = &bad
		if p.Validate() == nil {
			t.Fatal("mapping accepted", bad)
		}
	}
	for _, mutate := range []func(*ProfileInput){func(p *ProfileInput) { p.Name = " " }, func(p *ProfileInput) { p.SSHConnectionID = " " }, func(p *ProfileInput) { p.Endpoints = nil }, func(p *ProfileInput) { p.Endpoints[0].RemotePort = 0 }, func(p *ProfileInput) { e := p.Endpoints[0]; e.Name = "DB"; p.Endpoints = append(p.Endpoints, e) }, func(p *ProfileInput) { e := p.Endpoints[0]; e.Name = "other"; p.Endpoints = append(p.Endpoints, e) }} {
		p := input()
		mutate(&p)
		kind(t, p.Validate(), core.Invalid)
	}
	for _, raw := range []string{`{"name":"db","remote_host":"host","remote_port":65536}`, `{"name":"db","remote_host":"host","remote_port":null}`, `{"name":"db","remote_host":"host","remote_port":1,"name":"other"}`, `{"name":"\ud800","remote_host":"host","remote_port":1}`} {
		var e Endpoint
		if json.Unmarshal([]byte(raw), &e) == nil {
			t.Fatal("serde invalid accepted", raw)
		}
	}
	var endpoint Endpoint
	if e := json.Unmarshal([]byte(`["db","host",5432]`), &endpoint); e != nil {
		t.Fatal("source positional endpoint", e)
	}
	if endpoint.HostEnv != nil || endpoint.RemotePort != 5432 {
		t.Fatal(endpoint)
	}
	b, _ := json.Marshal(DefaultStatus())
	if string(b) != `{"profile_id":null,"profile_name":null,"profile_version":null,"status":"disabled","error":null,"endpoints":[]}` {
		t.Fatal(string(b))
	}
}

func TestRepoCRUDOrderingVersionSelectionAndCorruptRows(t *testing.T) {
	s, u, w, r := fixture(t)
	ctx := context.Background()
	p, e := r.Create(ctx, w.ID, u.ID, input())
	if e != nil {
		t.Fatal(e)
	}
	if p.Name != "Office" || p.Version != 1 || p.WorkspaceID != w.ID || p.CreatedBy != u.ID {
		t.Fatal(p)
	}
	if got, e := r.Selected(ctx, w.ID, json.RawMessage(`{}`)); e != nil || got != nil {
		t.Fatal(got, e)
	}
	for _, meta := range []string{`{"network_profile_id":false}`, `{"network_profile_id":" "}`} {
		_, e := r.Selected(ctx, w.ID, json.RawMessage(meta))
		kind(t, e, core.Invalid)
	}
	meta, _ := json.Marshal(map[string]any{"network_profile_id": p.ID})
	selected, e := r.Selected(ctx, w.ID, meta)
	if e != nil || selected.ID != p.ID {
		t.Fatal(selected, e)
	}
	_, e = r.Selected(ctx, "other", meta)
	kind(t, e, core.Forbidden)
	change := input()
	change.Name = "AAA"
	next, e := r.Update(ctx, p.ID, change, p.Version)
	if e != nil || next.Version != 2 {
		t.Fatal(next, e)
	}
	_, e = r.Update(ctx, p.ID, change, p.Version)
	kind(t, e, core.Conflict)
	change.Archived = true
	if _, e = r.Update(ctx, p.ID, change, 2); e != nil {
		t.Fatal(e)
	}
	_, e = r.Selected(ctx, w.ID, meta)
	kind(t, e, core.Invalid)
	change.Archived = false
	change.Name = "zzz"
	if _, e = r.Create(ctx, w.ID, u.ID, change); e != nil {
		t.Fatal(e)
	}
	rows, e := r.List(ctx, w.ID)
	if e != nil || len(rows) != 2 || rows[0].Name != "AAA" {
		t.Fatal(rows, e)
	}
	if _, e = s.Writer.ExecContext(ctx, "UPDATE network_profiles SET endpoints_json=? WHERE id=?", `[{"name":"x","remote_host":"host","remote_port":1,"host_env":"\ud800"}]`, p.ID); e != nil {
		t.Fatal(e)
	}
	_, e = r.Get(ctx, p.ID)
	kind(t, e, core.Internal)
	_, e = r.List(ctx, w.ID)
	kind(t, e, core.Internal)
	_, e = r.Get(ctx, "absent")
	kind(t, e, core.NotFound)
}

func TestAuthorizeRechecksMembershipFeatureAndShellPermission(t *testing.T) {
	s, u, w, r := fixture(t)
	ctx := context.Background()
	p, e := r.Create(ctx, w.ID, u.ID, input())
	if e != nil {
		t.Fatal(e)
	}
	_, e = Authorize(ctx, s, u, p)
	kind(t, e, core.Forbidden)
	g := access.NewGrantsRepo(s)
	if e = g.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Connections, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	policies := access.NewResourceAccessRepo(s)
	policy, e := policies.GetPolicy(ctx, access.Connection, "ssh")
	if e != nil {
		t.Fatal(e)
	}
	policy.Mode = access.Enforced
	actor := access.AccessActor{RealUserID: u.ID}
	policy, e = policies.PutPolicy(ctx, policy, policy.Revision, actor)
	if e != nil {
		t.Fatal(e)
	}
	_, e = Authorize(ctx, s, u, p)
	kind(t, e, core.Forbidden)
	policy.Rules = append(policy.Rules, access.AccessRule{ID: core.NewID(), SubjectKind: access.SubjectUser, SubjectID: u.ID, Effect: access.Allow, Operations: []string{"discover", "shell"}, GrantableOperations: []string{}})
	if _, e = policies.PutPolicy(ctx, policy, policy.Revision, actor); e != nil {
		t.Fatal(e)
	}
	if e = g.SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Connections, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	if _, e = Authorize(ctx, s, u, p); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, "DELETE FROM workspace_members WHERE workspace_id=? AND user_id=?", w.ID, u.ID); e != nil {
		t.Fatal(e)
	}
	_, e = Authorize(ctx, s, u, p)
	kind(t, e, core.NotFound)
	u.Disabled = true
	_, e = Authorize(ctx, s, u, p)
	kind(t, e, core.Forbidden)
}

type fixtureTunnel struct {
	alive      atomic.Bool
	closed     atomic.Int32
	diagnostic *string
}

func (f *fixtureTunnel) LocalPort() uint16   { return 15432 }
func (f *fixtureTunnel) IsAlive() bool       { return f.alive.Load() }
func (f *fixtureTunnel) LastStderr() *string { return f.diagnostic }
func (f *fixtureTunnel) Close() error        { f.closed.Add(1); f.alive.Store(false); return nil }

type fixtureOpener struct {
	tunnels []*fixtureTunnel
	fail    string
}

func (f *fixtureOpener) Open(_ context.Context, c sshplan.TunnelConfig, e Endpoint) (Tunnel, error) {
	if e.Name == f.fail {
		return nil, core.Error{Kind: core.Upstream, Detail: "refused"}
	}
	t := &fixtureTunnel{diagnostic: pointer("bastion disconnected")}
	t.alive.Store(true)
	f.tunnels = append(f.tunnels, t)
	return t, nil
}

func TestPrepareExactEnvironmentPartialFailureCleanupAndStatusLifecycle(t *testing.T) {
	opener := &fixtureOpener{fail: "fail"}
	p := Profile{ID: "p", WorkspaceID: "w", ProfileInput: input(), Version: 1}
	prepared, e := PrepareProfile(context.Background(), p, sshplan.TunnelConfig{Host: "office", User: "user", Port: 22}, opener)
	if e != nil {
		t.Fatal(e)
	}
	want := [][2]string{{"OTTO_TUNNEL_DB_HOST", "127.0.0.1"}, {"OTTO_TUNNEL_DB_PORT", "15432"}, {"PGHOST", "127.0.0.1"}, {"PGPORT", "15432"}}
	if !reflect.DeepEqual(prepared.Env[:4], want) {
		t.Fatal(prepared.Env)
	}
	if prepared.Env[4][0] != "OTTO_NETWORK_ENDPOINTS" || strings.Contains(prepared.Env[4][1], "secret") {
		t.Fatal(prepared.Env)
	}
	var endpointJSON []map[string]any
	if e = json.Unmarshal([]byte(prepared.Env[4][1]), &endpointJSON); e != nil || len(endpointJSON) != 1 || endpointJSON[0]["remote_host"] != "db.internal" {
		t.Fatal(endpointJSON, e)
	}
	prepared.Close()
	if opener.tunnels[0].closed.Load() != 1 {
		t.Fatal("prepared drop did not close")
	}
	p.Endpoints = append(p.Endpoints, Endpoint{Name: "fail", RemoteHost: "redis.internal", RemotePort: 6379})
	if _, e = PrepareProfile(context.Background(), p, sshplan.TunnelConfig{}, opener); e == nil {
		t.Fatal("partial failure succeeded")
	}
	if opener.tunnels[1].closed.Load() != 1 {
		t.Fatal("partial tunnel leaked")
	}
	p.Endpoints = p.Endpoints[:1]
	prepared, e = PrepareProfile(context.Background(), p, sshplan.TunnelConfig{}, opener)
	if e != nil {
		t.Fatal(e)
	}
	runtime := New(nil, Options{PollInterval: time.Millisecond})
	defer runtime.Close()
	exit := make(chan struct{})
	runtime.Activate("s", prepared, exit)
	close(exit)
	awaitStatus(t, runtime, "s", "stopped")
	if opener.tunnels[2].closed.Load() != 1 {
		t.Fatal("PTY exit did not release")
	}
	runtime.Clear("s")
	if runtime.Status("s").Status != "disabled" {
		t.Fatal(runtime.Status("s"))
	}
}

func TestOldMonitorCannotClearReplacementAndDeadTunnelKeepsError(t *testing.T) {
	o := &fixtureOpener{}
	p := Profile{ID: "p", ProfileInput: input(), Version: 1}
	r := New(nil, Options{PollInterval: time.Millisecond})
	defer r.Close()
	oldExit := make(chan struct{})
	old, e := PrepareProfile(context.Background(), p, sshplan.TunnelConfig{}, o)
	if e != nil {
		t.Fatal(e)
	}
	r.Activate("s", old, oldExit)
	current, e := PrepareProfile(context.Background(), p, sshplan.TunnelConfig{}, o)
	if e != nil {
		t.Fatal(e)
	}
	r.Activate("s", current, make(chan struct{}))
	close(oldExit)
	if r.Status("s").Status != "connected" || o.tunnels[0].closed.Load() != 1 {
		t.Fatal("replacement retired", r.Status("s"))
	}
	o.tunnels[1].alive.Store(false)
	awaitStatus(t, r, "s", "error")
	status := r.Status("s")
	if status.Error == nil || *status.Error != "bastion disconnected" || o.tunnels[1].closed.Load() != 1 {
		t.Fatal(status)
	}
	r.Clear("s")
	if r.Status("s").Status != "disabled" {
		t.Fatal("clear must erase error")
	}
}
func awaitStatus(t *testing.T, r *Networks, id, want string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if r.Status(id).Status == want {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal(r.Status(id), want)
}

func TestSSHConfigExactDefaultsValidationAndSessionSelection(t *testing.T) {
	for _, tc := range []struct {
		params string
		port   uint16
		valid  bool
	}{{`{"host":"office","user":""}`, 22, true}, {`{"host":"office","port":"+22"}`, 22, true}, {`{"host":"office","port":null}`, 22, true}, {`{"host":"office","port":""}`, 22, true}, {`{"host":"office","port":0}`, 0, false}, {`{"host":"office","port":22.0}`, 0, false}, {`{"host":"office","port":" 22"}`, 0, false}, {`{"host":"office","user":"a@b"}`, 0, false}, {`{"host":"2001:db8::1"}`, 0, false}, {`{"host":"office","jump":"other"}`, 0, false}} {
		c, e := SSHConfig(connectionsrepo.Connection{Params: json.RawMessage(tc.params)})
		if (e == nil) != tc.valid || tc.valid && c.Port != tc.port {
			t.Fatal(tc, c, e)
		}
	}
	s, u, w, r := fixture(t)
	runtime := New(s, Options{Opener: &fixtureOpener{}})
	defer runtime.Close()
	session := sessionmodel.Session{WorkspaceID: w.ID, CreatedBy: u.ID, Meta: json.RawMessage(`{}`)}
	p, e := runtime.Prepare(context.Background(), session)
	if e != nil || p != nil {
		t.Fatal(p, e)
	}
	profile, e := r.Create(context.Background(), w.ID, u.ID, input())
	if e != nil {
		t.Fatal(e)
	}
	session.Meta, _ = json.Marshal(map[string]any{"network_profile_id": profile.ID})
	_, e = runtime.Prepare(context.Background(), session)
	kind(t, e, core.Forbidden)
	if e = access.NewGrantsRepo(s).SetGrants(context.Background(), u.ID, []access.Grant{{Feature: access.Connections, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	_, e = runtime.Prepare(context.Background(), session)
	kind(t, e, core.Forbidden) // Fresh connections remain fail-closed until ACL initialization.
	_, e = access.NewResourceAccessRepo(s).InitializeOwnerPolicy(context.Background(), access.Connection, "ssh", u.ID, []string{"discover", "shell"}, nil, access.AccessActor{RealUserID: u.ID})
	if e != nil {
		t.Fatal(e)
	}
	p, e = runtime.Prepare(context.Background(), session)
	if e != nil {
		t.Fatal(e)
	}
	p.Close()
}

func TestRepositoryConnectionErrorsAndFlattenedProfileRoundTrip(t *testing.T) {
	s, u, w, r := fixture(t)
	ctx := context.Background()
	p := input()
	p.SSHConnectionID = "absent"
	_, e := r.Create(ctx, w.ID, u.ID, p)
	kind(t, e, core.NotFound)
	if _, e = s.Writer.ExecContext(ctx, "UPDATE connections SET kind='custom' WHERE id='ssh'"); e != nil {
		t.Fatal(e)
	}
	_, e = r.Create(ctx, w.ID, u.ID, input())
	kind(t, e, core.Invalid)
	other, e := workspaces.New(s).Create(ctx, "Other", "/tmp", u.ID)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.ExecContext(ctx, "UPDATE connections SET kind='ssh',workspace_id=? WHERE id='ssh'", other.ID); e != nil {
		t.Fatal(e)
	}
	_, e = r.Create(ctx, w.ID, u.ID, input())
	kind(t, e, core.Forbidden)
	if _, e = s.Writer.ExecContext(ctx, "UPDATE connections SET workspace_id=NULL WHERE id='ssh'"); e != nil {
		t.Fatal(e)
	}
	profile, e := r.Create(ctx, w.ID, u.ID, input())
	if e != nil {
		t.Fatal(e)
	}
	raw, e := json.Marshal(profile)
	if e != nil {
		t.Fatal(e)
	}
	if strings.Contains(string(raw), "ProfileInput") {
		t.Fatal("input not flattened", string(raw))
	}
	var decoded Profile
	if e = json.Unmarshal(raw, &decoded); e != nil {
		t.Fatal(e)
	}
	if !reflect.DeepEqual(decoded, profile) {
		t.Fatal(decoded, profile)
	}
	for _, bad := range []string{`null`, `[{"name":"db","remote_host":"host"}]`, `[{"name":"db","remote_host":"host","remote_port":65536}]`} {
		if _, e = s.Writer.ExecContext(ctx, "UPDATE network_profiles SET endpoints_json=? WHERE id=?", bad, profile.ID); e != nil {
			t.Fatal(e)
		}
		_, e = r.Get(ctx, profile.ID)
		kind(t, e, core.Internal)
	}
}

func TestNetworkFallbackErrorSnapshotAndCloseJoin(t *testing.T) {
	opener := &fixtureOpener{}
	p := Profile{ID: "p", ProfileInput: input(), Version: 1}
	prepared, e := PrepareProfile(context.Background(), p, sshplan.TunnelConfig{}, opener)
	if e != nil {
		t.Fatal(e)
	}
	opener.tunnels[0].diagnostic = nil
	runtime := New(nil, Options{PollInterval: time.Millisecond})
	runtime.Activate("s", prepared, make(chan struct{}))
	snapshot := runtime.Status("s")
	snapshot.Endpoints[0].RemoteHost = "tampered"
	*snapshot.ProfileID = "tampered"
	if runtime.Status("s").Endpoints[0].RemoteHost != "db.internal" || *runtime.Status("s").ProfileID != "p" {
		t.Fatal("status snapshot shared mutable data")
	}
	opener.tunnels[0].alive.Store(false)
	awaitStatus(t, runtime, "s", "error")
	if got := runtime.Status("s"); got.Error == nil || *got.Error != "SSH tunnel exited; restart the session to reconnect" {
		t.Fatal(got)
	}
	runtime.Close()
	runtime.Close()
	if opener.tunnels[0].closed.Load() != 1 {
		t.Fatal("close duplicated tunnel retirement")
	}
	late, e := PrepareProfile(context.Background(), p, sshplan.TunnelConfig{}, opener)
	if e != nil {
		t.Fatal(e)
	}
	runtime.Activate("late", late, make(chan struct{}))
	if opener.tunnels[1].closed.Load() != 1 || runtime.Status("late").Status != "disabled" {
		t.Fatal("closed owner accepted tunnel")
	}
}
