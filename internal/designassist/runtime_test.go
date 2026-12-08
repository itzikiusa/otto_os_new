package designassist

import (
	"context"
	"otto/internal/access"
	"otto/internal/agentrun"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/memory"
	"otto/internal/meta"
	"otto/internal/productrepo"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/sourcetemp"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
)

func privateRuntimeOptions(t *testing.T) Options {
	t.Helper()
	base := privateDesign(t)
	pool := base.Store().Pool()
	bus, e := events.NewBus(256)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	s := designhall.NewService(base.Store(), base.DataDir(), bus)
	home := t.TempDir()
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(k string) (string, bool) {
		if k == "HOME" {
			return home, true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(pool), bus, providers, sessionmanager.Options{Home: home, DataDir: t.TempDir(), IngestBase: "http://127.0.0.1:1", Isolated: true})
	runs := agentrun.NewService(manager)
	t.Cleanup(func() { _ = runs.Close(context.Background()) })
	resolver, e := providerresolve.New(pool, providers)
	if e != nil {
		t.Fatal(e)
	}
	mem, e := memory.New(pool)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(mem.Close)
	roots := sourcetemp.Roots{Standard: t.TempDir(), UTF8: filepath.Join(t.TempDir(), "unused")}
	return Options{Store: pool, Events: bus, Design: s, Roles: access.NewRoleChecker(pool), Workspaces: workspaces.New(pool), ProductRepo: productrepo.New(pool), Improve: privateDesignEngine(t, s), Memory: mem, Manager: manager, Runs: runs, Providers: providers, Resolver: resolver, Home: home, Trust: sessionmanager.NewTrustStore(home), Temps: &roots}
}
func TestRuntimeConstructorInertCapturedRootsAndSameAuthority(t *testing.T) {
	o := privateRuntimeOptions(t)
	saved := o.Temps.Standard
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	o.Temps.Standard = "caller mutation"
	if r.o.Temps.Standard != saved {
		t.Fatal("temp roots not captured")
	}
	var sessions int
	if e = o.Store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&sessions); e != nil || sessions != 0 {
		t.Fatal(sessions, e)
	}
	if e = r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ListTurns(context.Background(), identity.User{}, "missing"); e == nil {
		t.Fatal("closed runtime admitted read")
	}
	o.Temps = &sourcetemp.Roots{}
	r, e = New(context.Background(), o)
	if e != nil {
		t.Fatal("explicit source empty root refused", e)
	}
	_ = r.Close(context.Background())
	for _, mutate := range []func(*Options){func(v *Options) { v.Temps = nil }, func(v *Options) { v.Trust = nil }, func(v *Options) { v.Trust = sessionmanager.NewTrustStore("foreign") }, func(v *Options) { v.Runs = agentrun.NewService(nil) }, func(v *Options) { v.Providers = meta.NewRegistry(nil, meta.Host{}) }, func(v *Options) { v.Home = "foreign" }, func(v *Options) { v.ProductRepo = productrepo.New(nil) }, func(v *Options) { v.Memory = nil }, func(v *Options) { v.Improve = nil }, func(v *Options) { v.Events = nil }} {
		v := o
		mutate(&v)
		if got, e := New(context.Background(), v); e == nil {
			_ = got.Close(context.Background())
			t.Fatal("foreign/nil authority admitted")
		}
	}
}
