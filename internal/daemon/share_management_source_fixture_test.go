package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"testing"
)

type shareSourceMountedFixture struct {
	f              *bootFixture
	root           identity.User
	token          string
	workspaceID    string
	session, other sessionmodel.Session
}

func newShareSourceMountedFixture(t *testing.T) *shareSourceMountedFixture {
	t.Helper()
	ctx := context.Background()
	home := t.TempDir()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Home = func() (string, bool) { return home, true }
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	root, token := seedAccount(t, f, "source-share-root", true)
	workspace, e := workspaces.New(f.store).Create(ctx, "Source private share scope", home, root.ID)
	if e != nil {
		t.Fatal(e)
	}
	create := func(title string) sessionmodel.Session {
		row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: workspace.ID, Kind: sessionmodel.Agent, Provider: "shell", Title: title, CWD: home, CreatedBy: root.ID, Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		return row
	}
	return &shareSourceMountedFixture{f, root, token, workspace.ID, create("Source S1"), create("Source S2")}
}
func (f *shareSourceMountedFixture) share(t *testing.T, role auth.Role) string {
	t.Helper()
	w := call(t, f.f.app.handler, "POST", "/api/v1/sessions/"+f.session.ID+"/share", `{"role":"`+string(role)+`"}`, f.token, nil)
	status(t, w, 200)
	var result struct {
		Token string `json:"token"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &result); e != nil {
		t.Fatal(e)
	}
	a, e := auth.New(f.f.store).Authenticate(context.Background(), result.Token)
	if e != nil {
		t.Fatal(e)
	}
	// Every source scope fixture verifies the actual root-owned token loses root.
	if a.RealUser.IsRoot {
		t.Fatal("share real_user must be non-root")
	}
	if a.EffectiveUser.IsRoot {
		t.Fatal("share effective_user must be non-root")
	}
	if a.Scope == nil || a.Scope.SessionID != f.session.ID {
		t.Fatal(a.Scope)
	}
	if a.Scope.Role != role {
		t.Fatal(a.Scope)
	}
	return result.Token
}

// The source share_scope_guard fixture registers a GET /connections stub that
// does not exist in the real router. Keep it isolated here, behind the existing
// actual generic feature wrapper and real token/state dependencies.
func sourceConnectionsScopeMiddlewareFixture(t *testing.T, f *shareSourceMountedFixture) http.Handler {
	t.Helper()
	router := newRouter()
	mounted, e := mountFeatures(context.Background(), router, f.f.store, auth.New(f.f.store), authRoutePolicy{store: f.f.store, grants: f.f.app.grants}, f.f.options, f.f.app.connections, nil)
	if e != nil {
		t.Fatal(e)
	}
	mounted.mount([]authRoute{{path: "/api/v1/connections", methods: []string{"GET"}}}, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	return router
}
