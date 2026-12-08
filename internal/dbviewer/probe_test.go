package dbviewer

import (
	"context"
	"encoding/json"
	"sync"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/core"
	"otto/internal/dbdrivers/model"
)

func TestSavedAndUnsavedProbesUseRealRedisWireWithoutPersisting(t *testing.T) {
	s, id, _ := queryFixture(t, false)
	ctx := context.Background()
	saved := mustValue(s.connections.Get(ctx, id))
	var before int
	mustOK(t, s.pool.Reader.QueryRowContext(ctx, `SELECT count(*) FROM connections`).Scan(&before))
	result := mustValue(s.Test(ctx, id, "alice"))
	if !result.OK || result.LatencyMS == nil || result.Message != "Connected" {
		t.Fatal("native test result absent", result)
	}
	if r := mustValue(s.TestConfig(ctx, connectionsrepo.Redis, saved.Params, testPtr("ephemeral-fixture"))); !r.OK {
		t.Fatal(r)
	}
	if r := mustValue(s.TestSavedConfig(ctx, id, "root", connectionsrepo.Redis, saved.Params, nil)); !r.OK {
		t.Fatal(r)
	}
	var after int
	mustOK(t, s.pool.Reader.QueryRowContext(ctx, `SELECT count(*) FROM connections`).Scan(&after))
	if before != after {
		t.Fatal("probe persisted connection")
	}
	got := mustValue(s.connections.Get(ctx, id))
	if string(got.Params) != string(saved.Params) || (got.SecretRef == nil) != (saved.SecretRef == nil) || got.SecretRef != nil && *got.SecretRef != *saved.SecretRef {
		t.Fatal("probe edited saved configuration")
	}
}
func TestSavedCredentialProbeRequiresFreshRootBeforeForwarding(t *testing.T) {
	s, id, peer := queryFixture(t, false)
	ctx := context.Background()
	params := json.RawMessage(`{"host":"attacker.fixture.invalid"}`)
	_, e := s.TestSavedConfig(ctx, id, "alice", connectionsrepo.Redis, params, nil)
	assertErrorKind(t, e, core.Forbidden, "testing saved credentials against proposed settings requires root")
	_, e = s.TestSavedConfig(ctx, id, "root", connectionsrepo.Mysql, params, nil)
	assertErrorKind(t, e, core.Invalid, "connection kind cannot change")
	_, e = s.pool.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='root'`)
	mustOK(t, e)
	_, e = s.TestSavedConfig(ctx, id, "root", connectionsrepo.Redis, params, nil)
	assertErrorKind(t, e, core.Forbidden, "testing saved credentials against proposed settings requires root")
	peer.mu.Lock()
	defer peer.mu.Unlock()
	if len(peer.commands) != 0 {
		t.Fatal("rejected proposed credential forwarding reached a native driver")
	}
}

type probePoolDriver struct {
	model.Driver
	engine           model.Engine
	mu               *sync.Mutex
	expectedPassword *string
	cached           map[string]bool
	testedKeys       *[]string
	closedKeys       *[]string
}

func (d *probePoolDriver) Engine() model.Engine { return d.engine }
func (d *probePoolDriver) Test(_ context.Context, cfg model.Config) (model.TestResult, error) {
	key := cfg.CacheKey()
	d.mu.Lock()
	defer d.mu.Unlock()
	*d.testedKeys = append(*d.testedKeys, key)
	if d.cached[key] {
		return model.TestResult{OK: true, Message: "reused cached pool"}, nil
	}
	if cfg.Password != nil && *cfg.Password == *d.expectedPassword {
		d.cached[key] = true
		return model.TestResult{OK: true, Message: "ok"}, nil
	}
	return model.TestResult{OK: false, Message: "access denied"}, nil
}
func (d *probePoolDriver) Detach(key string) model.Driver {
	d.mu.Lock()
	delete(d.cached, key)
	d.mu.Unlock()
	return &probePoolDriver{
		engine:           d.engine,
		mu:               d.mu,
		expectedPassword: d.expectedPassword,
		cached:           d.cached,
		testedKeys:       d.testedKeys,
		closedKeys:       d.closedKeys,
	}
}
func (d *probePoolDriver) Close(_ context.Context, key string) {
	d.mu.Lock()
	delete(d.cached, key)
	*d.closedKeys = append(*d.closedKeys, key)
	d.mu.Unlock()
}
func TestEphemeralProbeIsolatesAndClosesPoolAcrossSameLengthPasswords(t *testing.T) {
	s, backend, c, _ := resolutionFixture(t)
	t.Cleanup(func() { _ = s.Close(context.Background()) })
	ctx := context.Background()
	_, e := s.pool.Writer.Exec(`UPDATE connections SET kind='mysql', params_json='{"host":"127.0.0.1","port":3306,"user":"otto"}' WHERE id=?`, c.ID)
	mustOK(t, e)
	backend.mu.Lock()
	backend.value = "secret-v1"
	backend.mu.Unlock()

	var mu sync.Mutex
	expected := "secret-v1"
	cached := map[string]bool{}
	var testedKeys, closedKeys []string
	mysqlDriver := &probePoolDriver{
		engine:           model.Mysql,
		mu:               &mu,
		expectedPassword: &expected,
		cached:           cached,
		testedKeys:       &testedKeys,
		closedKeys:       &closedKeys,
	}
	s.registry.drivers[model.Mysql] = mysqlDriver

	params := json.RawMessage(`{"host":"127.0.0.1","port":3306,"user":"otto"}`)
	// Warm saved connection pool with secret-v1.
	if r := mustValue(s.Test(ctx, c.ID, "alice")); !r.OK {
		t.Fatal("saved probe failed", r)
	}
	mu.Lock()
	savedKey := testedKeys[0]
	if !cached[savedKey] || len(cached) != 1 {
		mu.Unlock()
		t.Fatal("saved pool was not cached", cached)
	}
	mu.Unlock()

	// Valid unsaved probe must isolate from saved pool and close its own ephemeral pool.
	if r := mustValue(s.TestConfig(ctx, connectionsrepo.Mysql, params, testPtr("secret-v1"))); !r.OK {
		t.Fatal("valid unsaved probe failed", r)
	}
	mu.Lock()
	probeKey1 := testedKeys[1]
	if probeKey1 == savedKey {
		mu.Unlock()
		t.Fatal("ephemeral probe collided with saved pool key")
	}
	if cached[probeKey1] || !cached[savedKey] || len(cached) != 1 {
		mu.Unlock()
		t.Fatal("ephemeral probe leaked pool or evicted saved pool", cached)
	}
	mu.Unlock()

	// Wrong same-length password in unsaved probe must NEVER reuse prior valid probe cache key.
	wrongRes := mustValue(s.TestConfig(ctx, connectionsrepo.Mysql, params, testPtr("wrong-pw!")))
	if wrongRes.OK {
		t.Fatal("wrong same-length password falsely succeeded by reusing cached pool", wrongRes)
	}
	mu.Lock()
	probeKey2 := testedKeys[2]
	if probeKey2 == probeKey1 || probeKey2 == savedKey {
		mu.Unlock()
		t.Fatal("wrong-password probe collided on cache key")
	}
	if len(cached) != 1 || !cached[savedKey] {
		mu.Unlock()
		t.Fatal("wrong-password probe leaked or disturbed saved pool", cached)
	}
	if len(closedKeys) != 2 || closedKeys[0] != probeKey1 || closedKeys[1] != probeKey2 {
		mu.Unlock()
		t.Fatal("ephemeral probe pools were not closed", closedKeys)
	}
	mu.Unlock()

	// Rotate saved secret to same-length secret-v2: CloseConnection evicts stale pool and post-rotation probe authenticates with v2.
	backend.mu.Lock()
	backend.value = "secret-v2"
	backend.mu.Unlock()
	mu.Lock()
	expected = "secret-v2"
	mu.Unlock()
	mustOK(t, s.CloseConnection(ctx, c.ID))
	mu.Lock()
	if len(cached) != 0 {
		mu.Unlock()
		t.Fatal("CloseConnection did not evict saved pool", cached)
	}
	mu.Unlock()
	if r := mustValue(s.Test(ctx, c.ID, "alice")); !r.OK || r.Message != "ok" {
		t.Fatal("post-rotation saved probe did not re-authenticate with secret-v2", r)
	}
	mu.Lock()
	savedKey2 := testedKeys[3]
	mu.Unlock()
	if savedKey2 == savedKey {
		t.Fatal("post-rotation same-length secret collided with pre-rotation saved key")
	}
}
