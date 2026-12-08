package dbviewer

import (
	"context"
	"errors"
	"testing"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/dbconfig"
	"otto/internal/dbdrivers/model"
)

// This boundary fixture returns explicit native evidence/errors; engine-native
// privilege discovery remains covered by each driver's private wire fixtures.
type nativeGrantProbe struct {
	model.Driver
	calls   int
	grants  []model.NativeGrant
	err     error
	onProbe func()
}

func (p *nativeGrantProbe) NativeGrants(ctx context.Context, cfg model.Config) ([]model.NativeGrant, error) {
	p.calls++
	if p.onProbe != nil {
		p.onProbe()
	}
	return p.grants, p.err
}
func TestNativeCeilingOwnerPrimaryAndRootExemptButAlternateIsNot(t *testing.T) {
	a, s, c := accessFixture(t)
	ctx := context.Background()
	p := storePolicy(t, s, policyFor(c.ID, "alice", []string{"discover", "db_query"}, nil))
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Postgres})
	probe := &nativeGrantProbe{err: errors.New("native fixture must not run")}
	mustOK(t, a.verifyNative(ctx, c, p, "alice", c.ID, probe, cfg))
	mustOK(t, a.verifyNative(ctx, c, p, "root", "alternate", probe, cfg))
	mustOK(t, a.verifyNative(ctx, c, access.LegacyPolicy(access.Connection, c.ID), "absent", "alternate", probe, cfg))
	if probe.calls != 0 {
		t.Fatal("exempt native probe ran")
	}
	if e := a.verifyNative(ctx, c, p, "alice", "alternate", probe, cfg); e == nil {
		t.Fatal("owner alternate bypassed ceiling")
	}
	if probe.calls != 1 {
		t.Fatal(probe.calls)
	}
}
func TestNativeCeilingChecksEveryGrantAgainstCurrentPolicy(t *testing.T) {
	a, s, c := accessFixture(t)
	ctx := context.Background()
	children := []string{"app"}
	p := storePolicy(t, s, policyFor(c.ID, "bob", []string{"discover", "db_query"}, &children))
	cfg := model.FromConfig(dbconfig.ResolvedConfig{Engine: model.Postgres})
	probe := &nativeGrantProbe{grants: []model.NativeGrant{{Child: "app", Operation: "db_query"}}}
	mustOK(t, a.verifyNative(ctx, c, p, "bob", c.ID, probe, cfg))
	probe.grants = append(probe.grants, model.NativeGrant{Child: "elsewhere", Operation: "db_query"})
	assertErrorKind(t, a.verifyNative(ctx, c, p, "bob", c.ID, probe, cfg), core.Forbidden, "credential privileges exceed the caller's current database/operation scope")
	probe.grants = []model.NativeGrant{{Child: "app", Operation: "db_data"}}
	assertErrorKind(t, a.verifyNative(ctx, c, p, "bob", c.ID, probe, cfg), core.Forbidden, "native_scope_required:")
	probe.err = nativeScopeError("native scope inspection is unsupported")
	assertErrorKind(t, a.verifyNative(ctx, c, p, "bob", c.ID, probe, cfg), core.Forbidden, "native scope inspection is unsupported")
	// Native evidence remains enclosed by the captured lifecycle; retirement
	// during an otherwise successful probe cannot publish success.
	probe.err = nil
	probe.grants = nil
	cfg.Lifecycle = model.NewLifecycle()
	probe.onProbe = cfg.Lifecycle.Retire
	assertErrorKind(t, a.verifyNative(ctx, c, p, "bob", c.ID, probe, cfg), core.Conflict, "Connection closed")
}
func TestLocalPathRequiresFreshRootEvenForLegacyOwner(t *testing.T) {
	a, s, c := accessFixture(t)
	ctx := context.Background()
	assertErrorKind(t, a.requireLocalPathUser(ctx, c, "alice"), core.Forbidden, "Only the root user")
	mustOK(t, a.requireLocalPathUser(ctx, c, "root"))
	_, e := s.Writer.Exec(`UPDATE users SET disabled=1 WHERE id='root'`)
	mustOK(t, e)
	assertErrorKind(t, a.requireLocalPathUser(ctx, c, "root"), core.Forbidden, "account disabled")
}

type capturedCancelDriver struct {
	model.Driver
	called *model.QueryHandle
}

func (d *capturedCancelDriver) Cancel(_ context.Context, _ model.Config, h model.QueryHandle) error {
	d.called = &h
	return nil
}
func TestCloseCancellationReadsNativeHandleWhenPhaseActuallyRuns(t *testing.T) {
	driver := &capturedCancelDriver{}
	token := &model.CancelToken{}
	call := captureNativeCancel(driver, model.Config{}, token)
	// A handle may be published after synchronous resource capture, while a
	// close is moving its old resources into the cleanup task.
	token.Set(model.QueryHandle{Kind: model.PostgresBackendPID, PID: 42})
	call(context.Background())
	if driver.called == nil || driver.called.PID != 42 {
		t.Fatal("close snapshotted an empty native handle instead of the shared token")
	}
}
