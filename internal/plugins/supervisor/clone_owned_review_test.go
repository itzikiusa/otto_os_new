package supervisor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"otto/internal/ownedcommand"
)

type pluginCloneFakeExecutor struct {
	run         func(context.Context, ownedcommand.Command) (ownedcommand.Output, error)
	mu          sync.Mutex
	closes      int
	closeErrors []error
}

func (f *pluginCloneFakeExecutor) Run(ctx context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
	return f.run(ctx, c)
}
func (f *pluginCloneFakeExecutor) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	if len(f.closeErrors) > 0 {
		err := f.closeErrors[0]
		f.closeErrors = f.closeErrors[1:]
		return err
	}
	return nil
}
func pluginCloneFakeManager(t *testing.T, f *pluginCloneFakeExecutor) (*Manager, string) {
	t.Helper()
	m, _, _ := newFixture(t, healthy)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("never executed"), 0700); err != nil {
		t.Fatal(err)
	}
	m.cloneEnvironment = []string{"PATH=" + bin, "SELECTED_ENV=private"}
	m.cloneExecutor = f
	return m, filepath.Join(bin, "git")
}
func TestPluginCloneOwnedCapturedCommandAndSourceStderrWithoutLaunch(t *testing.T) {
	f := &pluginCloneFakeExecutor{}
	m, program := pluginCloneFakeManager(t, f)
	source := "https://example.invalid/fixture.git"
	dest := filepath.Join(m.cfg.PluginsHome, "fixture")
	f.run = func(_ context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
		want := []string{"-c", "protocol.allow=never", "-c", "protocol.http.allow=always", "-c", "protocol.https.allow=always", "clone", "--depth", "1", "--", source, dest}
		if c.Program != program || c.Argv0 != "git" || !c.HardenGit || !c.IgnoreStdout || !reflect.DeepEqual(c.Args, want) {
			t.Fatal("source captured clone command lost", c)
		}
		return ownedcommand.Output{ExitCode: 1, Stdout: []byte("do not expose stdout"), Stderr: []byte{'e', 'r', 'r', 0xff}}, nil
	}
	err := m.cloneRepository(context.Background(), source, dest)
	if err == nil || err.Error() != "invalid: git clone failed: err�" || strings.Contains(err.Error(), "stdout") {
		t.Fatal("source stderr-only/lossy error changed", err)
	}
}
func TestPluginCloneOwnedUnprovedManagerCloseRetainsAndRetriesWithoutLaunch(t *testing.T) {
	failure := ownedcommand.OwnershipError{Err: errors.New("fake retained git descendant")}
	f := &pluginCloneFakeExecutor{closeErrors: []error{failure, nil}}
	m, _ := pluginCloneFakeManager(t, f)
	f.run = func(context.Context, ownedcommand.Command) (ownedcommand.Output, error) {
		return ownedcommand.Output{}, failure
	}
	if err := m.cloneRepository(context.Background(), "https://example.invalid/pkg.git", filepath.Join(m.cfg.PluginsHome, "pkg")); err == nil {
		t.Fatal("unproved clone returned success")
	}
	var marker interface{ UnprovedChildOwnership() }
	if err := m.CloseContext(context.Background()); !errors.As(err, &marker) {
		t.Fatal("manager discarded clone owner", err)
	}
	if m.cloneExecutor != f {
		t.Fatal("original clone executor lost")
	}
	if err := m.CloseContext(context.Background()); err != nil {
		t.Fatal("original clone owner retry failed", err)
	}
	if _, err := m.Install(context.Background(), "https://example.invalid/new.git"); err == nil {
		t.Fatal("Close admitted new clone")
	}
}
func TestPluginCloneOwnedShutdownCancelsManagementBeforeLockWithoutLaunch(t *testing.T) {
	f := &pluginCloneFakeExecutor{}
	m, _ := pluginCloneFakeManager(t, f)
	started := make(chan struct{})
	canceled := make(chan struct{})
	f.run = func(ctx context.Context, _ ownedcommand.Command) (ownedcommand.Output, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		return ownedcommand.Output{}, ctx.Err()
	}
	installDone := make(chan error, 1)
	go func() {
		_, err := m.Install(context.Background(), "https://example.invalid/new.git")
		installDone <- err
	}()
	<-started
	if err := m.CloseContext(context.Background()); err != nil {
		t.Fatal(err)
	}
	<-canceled
	if err := <-installDone; !errors.Is(err, context.Canceled) {
		t.Fatal("shutdown did not cancel linked clone", err)
	}
}
func TestPluginCloneOwnedCompleteSourceStderrWithoutLaunch(t *testing.T) {
	f := &pluginCloneFakeExecutor{}
	m, _ := pluginCloneFakeManager(t, f)
	diagnostic := strings.Repeat("original stderr line\n", 8000)
	f.run = func(context.Context, ownedcommand.Command) (ownedcommand.Output, error) {
		return ownedcommand.Output{ExitCode: 1, Stderr: []byte(diagnostic)}, nil
	}
	err := m.cloneRepository(context.Background(), "https://example.invalid/pkg.git", filepath.Join(m.cfg.PluginsHome, "pkg"))
	if err == nil || err.Error() != "invalid: git clone failed: "+diagnostic {
		t.Fatal("source clone stderr truncated", err)
	}
}

func TestPluginCloneOwnedConstructorSnapshotsSelectedEnvironmentWithoutLaunch(t *testing.T) {
	f := &pluginCloneFakeExecutor{}
	base, _, _ := newFixture(t, healthy)
	bin := t.TempDir()
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte("never executed"), 0700); err != nil {
		t.Fatal(err)
	}
	selected := []string{"PATH=" + bin}
	deps := base.deps
	deps.Clone = nil
	deps.Environ = func() []string { return selected }
	manager, err := New(base.cfg, base.repo, deps)
	if err != nil {
		t.Fatal(err)
	}
	manager.cloneExecutor = f
	t.Cleanup(func() { manager.Close() })
	selected[0] = "PATH=/no/such/directory"
	f.run = func(_ context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
		if c.Program != filepath.Join(bin, "git") {
			t.Fatal("default clone read ambient/mutated PATH", c.Program)
		}
		return ownedcommand.Output{}, nil
	}
	if err = manager.cloneRepository(context.Background(), "https://example.invalid/pkg.git", filepath.Join(manager.cfg.PluginsHome, "pkg")); err != nil {
		t.Fatal(err)
	}
}
