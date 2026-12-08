//go:build !otto_apiclient_disabled

package apiclienthttp

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/apiclient"
	grpcclient "otto/internal/apiclient/grpc"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

const grpcProto = `syntax="proto3";package privatefixture;service Echo{rpc Read(Message)returns(Message);}message Message{string tenant=1;}`

type grpcPolicy struct {
	store *state.Store
	roles *access.RoleChecker
}

func (p grpcPolicy) Authorize(r *http.Request, a auth.Context, _ string) error {
	return access.NewGrantsRepo(p.store).CheckGlobal(r.Context(), a.EffectiveUser, access.ApiClient, access.Edit, "requires api_client:edit")
}
func (p grpcPolicy) Workspace(ctx context.Context, a auth.Context, w string, role auth.Role) error {
	return p.roles.Check(ctx, a.EffectiveUser, w, role)
}

type grpcFixture struct {
	handler  http.Handler
	store    *state.Store
	executor *apiclient.Executor
	engine   *grpcclient.Engine
	actor    *auth.Context
	secrets  *fixtureSecrets
}

func setupGRPCHTTP(t *testing.T) grpcFixture {
	t.Helper()
	ctx := context.Background()
	store, e := state.Open(ctx, filepath.Join(t.TempDir(), "grpc.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { store.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,is_root,created_at)VALUES('member','member','fixture',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','Private','/private','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','member','viewer')`} {
		if _, e = store.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	bus, _ := events.NewBus(64)
	t.Cleanup(bus.Close)
	secretStore := &fixtureSecrets{values: map[string]string{}}
	executor, e := apiclient.NewExecutor(apiclient.NewRepository(store), secretStore, bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { executor.Close() })
	engine, e := grpcclient.New(grpcclient.Options{})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { engine.Close() })
	actor := &auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}
	handler, e := NewGRPC(GRPCOptions{Store: store, Executor: executor, Engine: engine, Resolve: func(*http.Request) (auth.Context, error) { return *actor, nil }, Policy: grpcPolicy{store, access.NewRoleChecker(store)}})
	if e != nil {
		t.Fatal(e)
	}
	return grpcFixture{handler, store, executor, engine, actor, secretStore}
}
func TestGRPCHTTPSourceDescribeMethodsAndExtractionBeforeRole(t *testing.T) {
	f := setupGRPCHTTP(t)
	path := "/api/v1/workspaces/w/api-client/grpc/describe"
	if !HandlesGRPC(path) || HandlesGRPC(path+"/") || HandlesGRPC(path+"/extra") {
		t.Fatal("route ownership differs")
	}
	for _, method := range []string{"GET", "HEAD", "PUT"} {
		w := call(f.handler, method, path, "", `{}`)
		if w.Code != 405 || w.Header().Get("Allow") != "POST" || w.Body.Len() != 0 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	w := call(f.handler, "POST", path, "", `{"proto":`+quoteJSON(grpcProto)+`}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := access.NewGrantsRepo(f.store).SetGrants(context.Background(), "member", []access.Grant{{Feature: access.ApiClient, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	f.actor.EffectiveUser = identity.User{ID: "member"}
	w = call(f.handler, "POST", path, "", "{")
	if w.Code != 400 {
		t.Fatal("JSON extraction must precede handler Editor check", w.Code, w.Body.String())
	}
	w = call(f.handler, "POST", path, "", `{}`)
	if w.Code != 403 {
		t.Fatal("viewer entered descriptor engine", w.Code, w.Body.String())
	}
	f.actor.EffectiveUser.IsRoot = true
	for _, op := range []string{"invoke", "reflect"} {
		w = call(f.handler, "POST", "/api/v1/workspaces/w/api-client/grpc/"+op, "", `{}`)
		if w.Code != 422 {
			t.Fatal(op, w.Code, w.Body.String())
		}
	}
}
func TestGRPCHTTPRejectsMissingAndMismatchedDependencies(t *testing.T) {
	if h, e := NewGRPC(GRPCOptions{}); h != nil || e == nil {
		t.Fatal("missing dependencies accepted")
	}
	f := setupGRPCHTTP(t)
	if _, e := NewGRPC(GRPCOptions{Store: new(state.Store), Executor: f.executor, Engine: f.engine, Resolve: func(*http.Request) (auth.Context, error) { return *f.actor, nil }, Policy: grpcPolicy{f.store, access.NewRoleChecker(f.store)}}); e == nil {
		t.Fatal("foreign state identity accepted")
	}
}

func quoteJSON(s string) string { b, _ := json.Marshal(s); return string(b) }
