package supervisor

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/plugins/protocol"
)

type fixtureRegistry struct {
	mu      sync.Mutex
	records map[string]protocol.Record
}

func (r *fixtureRegistry) List(context.Context) ([]protocol.Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []protocol.Record{}
	for _, p := range r.records {
		out = append(out, p)
	}
	return out, nil
}
func (r *fixtureRegistry) Get(_ context.Context, s string) (*protocol.Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.records[s]
	if !ok {
		return nil, nil
	}
	return &p, nil
}
func (r *fixtureRegistry) SetEnabled(_ context.Context, s string, v bool) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.records[s]
	if ok {
		p.Enabled = v
		r.records[s] = p
	}
	return nil
}
func (r *fixtureRegistry) Delete(_ context.Context, s string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.records, s)
	return nil
}
func (r *fixtureRegistry) Upsert(_ context.Context, p protocol.Record) (protocol.Record, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if prev, ok := r.records[p.Slug]; ok {
		p.InstalledAt = prev.InstalledAt
	}
	p.Enabled = false
	r.records[p.Slug] = p
	return p, nil
}

type fixtureChild struct {
	done   chan error
	once   sync.Once
	waited chan struct{}
}

func childFixture() *fixtureChild {
	return &fixtureChild{done: make(chan error, 1), waited: make(chan struct{})}
}
func (c *fixtureChild) exit(err error) { c.once.Do(func() { c.done <- err }) }
func (c *fixtureChild) Wait() error    { err := <-c.done; close(c.waited); return err }
func (c *fixtureChild) Kill() error    { c.exit(errors.New("killed")); return nil }

type launchFixture struct {
	mu       sync.Mutex
	specs    []Command
	children []*fixtureChild
	fail     error
}

func (l *launchFixture) Start(_ context.Context, s Command) (Child, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fail != nil {
		return nil, l.fail
	}
	c := childFixture()
	l.specs = append(l.specs, s)
	l.children = append(l.children, c)
	return c, nil
}
func newFixture(t *testing.T, probe func(context.Context, string) error) (*Manager, *fixtureRegistry, *launchFixture) {
	t.Helper()
	dir := t.TempDir()
	r := &fixtureRegistry{records: map[string]protocol.Record{"fixture": {Slug: "fixture", Name: "Fixture", Source: dir, Exec: []string{"fake-plugin", "--argv"}, Health: "/health", Token: "secret", InstalledAt: "first"}}}
	l := &launchFixture{}
	m, err := New(Config{PluginsHome: filepath.Join(dir, "home"), DataDir: dir, HostAPI: "http://127.0.0.1:17700/api/v1/plugin-host", LogLimit: 32}, r, Dependencies{Stdout: io.Discard, Stderr: io.Discard, Launcher: l, AllocatePort: func() (int, error) { return 42001, nil }, Probe: probe, Pause: func(context.Context, time.Duration) error { return nil }, Environ: func() []string { return []string{"PATH=/bin"} }, NewToken: func() string { return "rotated" }})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.Close() })
	return m, r, l
}
func healthy(context.Context, string) error { return nil }

func TestEnablePublishesAndDisableKillsAndReaps(t *testing.T) {
	m, r, l := newFixture(t, healthy)
	p, err := m.Enable(context.Background(), "fixture")
	if err != nil {
		t.Fatal(err)
	}
	if !p.Enabled {
		t.Fatal("not enabled")
	}
	if port, ok := m.Port("fixture"); !ok || port != 42001 {
		t.Fatal("port not published")
	}
	s := l.specs[0]
	if s.Dir != p.Source || s.Argv[0] != "fake-plugin" || !strings.Contains(strings.Join(s.Env, "\n"), "OTTO_PLUGIN_TOKEN=secret") {
		t.Fatalf("bad command %#v", s)
	}
	if err = m.Disable(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Port("fixture"); ok {
		t.Fatal("stale port")
	}
	select {
	case <-l.children[0].waited:
	default:
		t.Fatal("disable did not reap")
	}
	rec, _ := r.Get(context.Background(), "fixture")
	if rec.Enabled {
		t.Fatal("token still enabled")
	}
}
func TestStartupFailureRollsBackAndSlowHealthyProcessIsAccepted(t *testing.T) {
	m, r, l := newFixture(t, healthy)
	l.fail = errors.New("executable missing")
	if _, err := m.Enable(context.Background(), "fixture"); err == nil {
		t.Fatal("spawn failure hidden")
	}
	p, _ := r.Get(context.Background(), "fixture")
	if p.Enabled {
		t.Fatal("enabled on startup failure")
	}
	if running, cause := m.Runtime("fixture"); running || cause == nil || !strings.Contains(*cause, "missing") {
		t.Fatal("runtime cause missing")
	}
	l.fail = nil
	m.deps.Probe = func(context.Context, string) error { return errors.New("not ready") }
	if _, err := m.Enable(context.Background(), "fixture"); err != nil {
		t.Fatalf("slow live child rejected: %v", err)
	}
}
func TestCrashUnpublishesWithoutRestart(t *testing.T) {
	m, _, l := newFixture(t, healthy)
	if _, err := m.Enable(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	l.children[0].exit(errors.New("exit status 7"))
	deadline := time.Now().Add(time.Second)
	for {
		running, cause := m.Runtime("fixture")
		if !running && cause != nil {
			if !strings.Contains(*cause, "exit status 7") {
				t.Fatal(*cause)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("crash stayed published")
		}
		time.Sleep(time.Millisecond)
	}
	if len(l.children) != 1 {
		t.Fatal("unexpected autorestart")
	}
}
func TestCanceledReadinessKillsUnpublishedChild(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	m, _, l := newFixture(t, func(context.Context, string) error { cancel(); return errors.New("waiting") })
	if _, err := m.Enable(ctx, "fixture"); err == nil {
		t.Fatal("cancellation hidden")
	}
	if _, ok := m.Port("fixture"); ok {
		t.Fatal("canceled startup published")
	}
	select {
	case <-l.children[0].waited:
	default:
		t.Fatal("canceled child not reaped")
	}
}
func TestReinstallDisablesRotatesTokenAndRemoveKeepsFiles(t *testing.T) {
	m, r, l := newFixture(t, healthy)
	if _, err := m.Enable(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	src := t.TempDir()
	raw := `{"slug":"fixture","name":"New","exec":["node","server.js"],"ui":"ui"}`
	if err := os.WriteFile(filepath.Join(src, "otto-plugin.json"), []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(src, "node_modules"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "server.js"), []byte("fixture only"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := m.Install(context.Background(), src)
	if err != nil {
		t.Fatal(err)
	}
	if p.Enabled || p.Token != "rotated" || p.Name != "New" || p.InstalledAt != "first" {
		t.Fatalf("bad replacement %#v", p)
	}
	select {
	case <-l.children[0].waited:
	default:
		t.Fatal("old child not reaped")
	}
	if _, err := os.Stat(filepath.Join(p.Source, "node_modules")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("build dir copied")
	}
	if err = m.Remove(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if rec, _ := r.Get(context.Background(), "fixture"); rec != nil {
		t.Fatal("row retained")
	}
	if _, err = os.Stat(filepath.Join(p.Source, "server.js")); err != nil {
		t.Fatal("removed plugin files")
	}
}
func TestCloseKillsAllAndRefusesFutureLaunch(t *testing.T) {
	m, _, l := newFixture(t, healthy)
	if _, err := m.Enable(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	m.Close()
	select {
	case <-l.children[0].waited:
	default:
		t.Fatal("shutdown did not reap")
	}
	if _, err := m.Enable(context.Background(), "fixture"); err == nil {
		t.Fatal("started after shutdown")
	}
}
func TestBoundedLogs(t *testing.T) {
	m, _, l := newFixture(t, healthy)
	if _, err := m.Enable(context.Background(), "fixture"); err != nil {
		t.Fatal(err)
	}
	if _, err := io.WriteString(l.specs[0].Stderr, strings.Repeat("x", 100)); err != nil {
		t.Fatal(err)
	}
	if got := m.Logs("fixture"); len(got) != 32 {
		t.Fatalf("retained %d bytes", len(got))
	}
}
func TestInstallRejectsUnsafeCloneWithoutLaunching(t *testing.T) {
	m, _, l := newFixture(t, healthy)
	for _, source := range []string{"file:///tmp/x.git", "ext::sh.git", "https://example.test/.."} {
		if _, err := m.Install(context.Background(), source); err == nil {
			t.Errorf("accepted %q", source)
		}
	}
	if len(l.specs) != 0 {
		t.Fatal("install launched plugin")
	}
}

// This inspects the command without running any installed or fixture executable.
func TestPreparedCommandBoundsPipeDrainAfterDirectChildExit(t *testing.T) {
	cmd, err := prepareCommand(Command{Argv: []string{"/fixture-only", "arg"}, Dir: "/tmp/fixture", Env: []string{"FIXTURE=1"}, Stdout: io.Discard, Stderr: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	if cmd.WaitDelay <= 0 || cmd.WaitDelay > time.Second {
		t.Fatalf("unbounded child pipe drain: %s", cmd.WaitDelay)
	}
	if cmd.Dir != "/tmp/fixture" || len(cmd.Args) != 2 || cmd.Args[1] != "arg" {
		t.Fatal("command contract changed")
	}
}

func TestBootStartsEnabledBestEffortAndPreservesFlagsForNextBoot(t *testing.T) {
	m, r, l := newFixture(t, healthy)
	if err := r.SetEnabled(context.Background(), "fixture", true); err != nil {
		t.Fatal(err)
	}
	r.mu.Lock()
	r.records["broken"] = protocol.Record{Slug: "broken", Enabled: true}
	r.mu.Unlock()
	failures := m.StartEnabled(context.Background())
	if len(failures) != 1 || failures["broken"] == nil {
		t.Fatalf("not best effort: %v", failures)
	}
	if _, ok := m.Port("fixture"); !ok {
		t.Fatal("healthy enabled plugin not started")
	}
	p, _ := r.Get(context.Background(), "broken")
	if !p.Enabled {
		t.Fatal("boot failure rewrote persistent enabled flag")
	}
	m.Close()
	p, _ = r.Get(context.Background(), "fixture")
	if !p.Enabled {
		t.Fatal("shutdown prevents next boot recovery")
	}
	if len(l.children) != 1 {
		t.Fatal("boot started unexpected number of helpers")
	}
}

func TestHTTPCloneUsesInjectedDependencyAndDoesNotLaunch(t *testing.T) {
	m, _, l := newFixture(t, healthy)
	called := false
	m.deps.Clone = func(_ context.Context, source, dest string) error {
		called = true
		if source != "https://example.test/repository.git" || filepath.Base(dest) != "repository" {
			t.Fatalf("clone contract %s %s", source, dest)
		}
		if err := os.MkdirAll(dest, 0700); err != nil {
			return err
		}
		return os.WriteFile(filepath.Join(dest, "otto-plugin.json"), []byte(`{"slug":"cloned-plugin","name":"Clone","exec":["fixture-only"]}`), 0600)
	}
	p, err := m.Install(context.Background(), "https://example.test/repository.git")
	if err != nil {
		t.Fatal(err)
	}
	if !called || p.Enabled || p.Slug != "cloned-plugin" || filepath.Base(p.Source) != "repository" {
		t.Fatalf("bad clone install %#v", p)
	}
	if len(l.children) != 0 {
		t.Fatal("install launched plugin")
	}
}
