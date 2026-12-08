package supervisor

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type sourceExitedLauncher struct{ child *fixtureChild }

func (l sourceExitedLauncher) Start(context.Context, Command) (Child, error) { return l.child, nil }
func TestSourcePluginExitedEnableAndSlowLivePredicates(t *testing.T) {
	m, r, _ := newFixture(t, healthy)
	child := childFixture()
	child.exit(errors.New("exit status 7"))
	m.deps.Launcher = sourceExitedLauncher{child}
	m.deps.Probe = func(context.Context, string) error { <-child.waited; return nil }
	_, e := m.Enable(context.Background(), "fixture")
	if e == nil || !strings.Contains(e.Error(), "fixture") {
		t.Fatalf("exit diagnostic: %v", e)
	}
	// Source plugins.rs1279 explicitly requires the exited diagnostic, not only slug.
	if !strings.Contains(e.Error(), "exited") {
		t.Fatalf("source exited diagnostic missing: %v", e)
	}
	row, _ := r.Get(context.Background(), "fixture")
	if row.Enabled {
		t.Fatal("exited enable retained enabled flag")
	}
	if _, ok := m.Port("fixture"); ok {
		t.Fatal("exited startup retained port")
	}
	m2, r2, l2 := newFixture(t, func(context.Context, string) error { return errors.New("not healthy yet") })
	row2, e := m2.Enable(context.Background(), "fixture")
	if e != nil {
		t.Fatal(e)
	}
	if !row2.Enabled {
		t.Fatal("slow live plugin disabled")
	}
	if _, ok := m2.Port("fixture"); !ok {
		t.Fatal("slow live child not published")
	}
	if e = m2.Stop("fixture"); e != nil {
		t.Fatal(e)
	}
	if _, ok := m2.Port("fixture"); ok {
		t.Fatal("stopped slow child retained port")
	}
	<-l2.children[0].waited
	stored, _ := r2.Get(context.Background(), "fixture")
	if !stored.Enabled {
		t.Fatal("stop changed source enabled flag")
	}
}

func TestSourcePluginCrashPublicationAndDiagnosticPredicates(t *testing.T) {
	m, _, launcher := newFixture(t, healthy)
	if _, e := m.Enable(context.Background(), "fixture"); e != nil {
		t.Fatal(e)
	}
	if port, ok := m.Port("fixture"); !ok || port != 42001 {
		t.Fatal("initial port missing", port, ok)
	}
	launcher.children[0].exit(errors.New("exit status 3"))
	deadline := time.Now().Add(time.Second)
	for {
		if _, ok := m.Port("fixture"); !ok {
			break
		}
		if !time.Now().Before(deadline) {
			t.Fatal("dead plugin port remains proxied")
		}
		time.Sleep(time.Millisecond)
	}
	running, cause := m.Runtime("fixture")
	if running {
		t.Fatal("crashed child marked running")
	}
	if cause == nil || !strings.Contains(*cause, "exited unexpectedly") {
		t.Fatalf("missing crash diagnostic: %v", cause)
	}
	select {
	case <-launcher.children[0].waited:
	default:
		t.Fatal("waiter not joined before unpublication")
	}
}
