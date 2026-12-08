package dbviewer

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
	"otto/internal/sqlast"
)

// Resolution never invokes syntax or native execution. Unimplemented embedded
// methods panic if accidentally invoked, instead of fabricating success.
type resolutionParser struct{ sqlast.Parser }
type resolutionDriver struct {
	model.Driver
	engine           model.Engine
	mu               *sync.Mutex
	detached, closed *[]string
}

func (d *resolutionDriver) Engine() model.Engine { return d.engine }
func (d *resolutionDriver) Detach(key string) model.Driver {
	d.mu.Lock()
	*d.detached = append(*d.detached, key)
	d.mu.Unlock()
	return &resolutionDriver{engine: d.engine, mu: d.mu, detached: d.detached, closed: d.closed}
}
func (d *resolutionDriver) Close(_ context.Context, key string) {
	d.mu.Lock()
	*d.closed = append(*d.closed, key)
	d.mu.Unlock()
}
func resolutionFixture(t *testing.T) (*Service, *secretFixture, connectionsrepo.Connection, *resolutionDriver) {
	a, s, c := accessFixture(t)
	_ = a
	var detached, closed []string
	var mu sync.Mutex
	var redisDriver *resolutionDriver
	drivers := []model.Driver{}
	for _, e := range []model.Engine{model.Mysql, model.Redis, model.Mongodb, model.Clickhouse, model.Postgres} {
		d := &resolutionDriver{engine: e, mu: &mu, detached: &detached, closed: &closed}
		drivers = append(drivers, d)
		if e == model.Redis {
			redisDriver = d
		}
	}
	backend := &secretFixture{value: "fixture-password", found: true}
	service := mustValue(New(s, Options{Registry: mustValue(NewRegistry(drivers...)), Secrets: backend, Parser: resolutionParser{}, ClosePhaseTimeout: time.Second}))
	_, e := s.Writer.Exec(`UPDATE connections SET secret_ref='opaque-fixture-ref' WHERE id=?`, c.ID)
	mustOK(t, e)
	return service, backend, c, redisDriver
}
func TestResolvedLegacyUsesFreshCredentialsAndCapturedGenerationOnConfigChange(t *testing.T) {
	s, backend, c, driver := resolutionFixture(t)
	ctx := context.Background()
	first := mustValue(s.resolve(ctx, c.ID, "alice", nil, "db_query", false))
	defer first.release()
	if first.profileID != c.ID || first.config.Password == nil || *first.config.Password != "fixture-password" || first.config.Lifecycle == nil || first.config.Params["__read_only_execution"] != nil {
		t.Fatal("legacy resolve changed native authority")
	}
	second := mustValue(s.resolve(ctx, c.ID, "alice", nil, "db_query", true))
	second.release()
	if backend.reads != 2 {
		t.Fatal("completion miss must read; first fresh must not populate")
	}
	third := mustValue(s.resolve(ctx, c.ID, "alice", nil, "db_query", true))
	third.release()
	if backend.reads != 2 {
		t.Fatal("completion hit")
	}
	backend.value = "fixture-updated-password"
	fresh := mustValue(s.resolve(ctx, c.ID, "alice", nil, "db_query", false))
	fresh.release()
	if backend.reads != 3 {
		t.Fatal("fresh query reused cache")
	}
	driver.mu.Lock()
	n := len(*driver.detached)
	driver.mu.Unlock()
	if n != 1 {
		t.Fatal("credential generation did not detach old handle", n)
	}
	// Same-key replacement is never looked up by the asynchronous old close.
	mustOK(t, s.CloseConnection(ctx, c.ID))
	assertErrorKind(t, first.config.Check(), core.Conflict, "Connection closed")
	reopened := mustValue(s.resolve(ctx, c.ID, "alice", nil, "db_query", false))
	defer reopened.release()
	if reopened.config.Lifecycle == first.config.Lifecycle {
		t.Fatal("retired generation reused")
	}
	mustOK(t, reopened.config.Check())
}
func TestResolvedEnforcedCredentialScopeAndReadOnlyFlagAreServerDerived(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	ctx := context.Background()
	children := []string{"3"}
	repo := connectionsrepo.New(s.pool)
	params := json.RawMessage(`{"host":"fixture.invalid","user":"reader"}`)
	alt := mustValue(repo.Create(ctx, connectionsrepo.NewConnection{Name: "restricted", Kind: c.Kind, Params: params, SecretRef: testPtr("other-opaque-ref"), CreatedBy: "root"}))
	p := policyFor(c.ID, "bob", []string{"discover", "db_query"}, &children)
	p.Rules[0].CredentialConnectionID = &alt.ID
	_ = storePolicy(t, s.pool, p)
	r := mustValue(s.resolve(ctx, c.ID, "bob", testPtr("3"), "db_query", false))
	defer r.release()
	if r.profileID != alt.ID || string(r.config.Params["__read_only_execution"]) != "true" || r.config.Params["__access_scope"] == nil || r.config.User == nil || *r.config.User != "reader" {
		t.Fatal("governed scope resolution")
	}
	// A different selected native endpoint may never be smuggled via profile rules.
	_, e := s.pool.Writer.Exec(`UPDATE connections SET params_json='{"host":"elsewhere.invalid"}' WHERE id=?`, alt.ID)
	mustOK(t, e)
	_, e = s.resolve(ctx, c.ID, "bob", testPtr("3"), "db_query", false)
	assertErrorKind(t, e, core.Forbidden, "credential profile must match")
}
func TestServiceConstructionRequiresConcreteDependencies(t *testing.T) {
	_, store := explorerFixture(t)
	if _, e := New(store, Options{}); e == nil {
		t.Fatal("empty dependencies accepted")
	}
	if _, e := New(nil, Options{}); e == nil {
		t.Fatal("missing state accepted")
	}
}

func TestResolvedCloneCapturesIndependentConfigurationAndTunnelOwnership(t *testing.T) {
	s, _, c, _ := resolutionFixture(t)
	original := mustValue(s.resolve(context.Background(), c.ID, "alice", nil, "db_query", false))
	defer original.release()
	captured := original.clone()
	defer captured.release()
	original.config.Params["__mysql_local_infile_authorized"] = json.RawMessage(`true`)
	original.config.Params["host"] = json.RawMessage(`"changed.invalid"`)
	if captured.config.Params["__mysql_local_infile_authorized"] != nil || string(captured.config.Params["host"]) != `"fixture.invalid"` {
		t.Fatal("in-flight capture shares mutable params")
	}
}
