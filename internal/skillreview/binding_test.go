package skillreview

import (
	"context"
	"otto/internal/access"
	"otto/internal/contextengine"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func TestRuntimeRejectsForeignStateAndCapturedHomeBeforeAdmission(t *testing.T) {
	r, _, _ := runtimeFixture(t)
	foreign, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer foreign.Close()
	resolver, e := providerresolve.New(foreign, r.o.Registry)
	if e != nil {
		t.Fatal(e)
	}
	for _, c := range []struct {
		name  string
		alter func(*RuntimeOptions)
	}{{"workspace", func(o *RuntimeOptions) { o.Workspaces = workspaces.New(foreign) }}, {"roles", func(o *RuntimeOptions) { o.Roles = access.NewRoleChecker(foreign) }}, {"resolver", func(o *RuntimeOptions) { o.Resolver = resolver }}, {"trust", func(o *RuntimeOptions) { o.Trust = sessionmanager.NewTrustStore(t.TempDir()) }}, {"manager-home", func(o *RuntimeOptions) { o.Home = t.TempDir(); o.Trust = sessionmanager.NewTrustStore(o.Home) }}, {"nil-library", func(o *RuntimeOptions) { o.Library = (*contextengine.Library)(nil) }}} {
		t.Run(c.name, func(t *testing.T) {
			o := r.o
			c.alter(&o)
			owner, e := NewRuntime(context.Background(), o)
			if owner != nil {
				_ = owner.Close(context.Background())
			}
			if e == nil || owner != nil {
				t.Fatalf("accepted foreign dependency owner=%v error=%v", owner != nil, e)
			}
		})
	}
}
