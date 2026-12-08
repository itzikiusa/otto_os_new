package httpapi

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"otto/internal/ownedcommand"
	"otto/internal/plugins/protocol"
)

// All tests below inject an in-process executor. None launches a CLI/test child,
// constructs the native inspector, changes global environment or uses network.
type pluginCodexFakeExecutor struct {
	run         func(context.Context, ownedcommand.Command) (ownedcommand.Output, error)
	mu          sync.Mutex
	closeErrors []error
	closes      int
}

func (f *pluginCodexFakeExecutor) Run(ctx context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
	return f.run(ctx, c)
}
func (f *pluginCodexFakeExecutor) Close(context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.closes++
	if len(f.closeErrors) > 0 {
		e := f.closeErrors[0]
		f.closeErrors = f.closeErrors[1:]
		return e
	}
	return nil
}
func pluginCodexFakeRunner(t *testing.T, f *pluginCodexFakeExecutor) (HeadlessAgents, *int) {
	t.Helper()
	dir := t.TempDir()
	binary := filepath.Join(dir, "never-executed-codex")
	if err := os.WriteFile(binary, []byte("fake executor only"), 0700); err != nil {
		t.Fatal(err)
	}
	count := new(int)
	r, err := withOwnedCodex(context.Background(), HeadlessAgents{CodexBinary: binary, Env: []string{}, TempDir: t.TempDir()}, func(_ context.Context, o ownedcommand.ExecutorOptions) (codexExecutor, error) {
		*count++
		if o.Environment == nil || len(o.Environment) != 0 {
			t.Fatal("empty captured environment lost", o.Environment)
		}
		if !filepath.IsAbs(o.TempDir) {
			t.Fatal("scratch is not absolute", o.TempDir)
		}
		return f, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := r.Close(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return r, count
}
func pluginCodexFakeRequest() protocol.AgentRunRequest {
	p := "codex"
	return protocol.AgentRunRequest{Provider: &p, Prompt: "--literal prompt"}
}
func TestPluginCodexOwnedResultArgsAndBoundedDiagnosticsWithoutLaunch(t *testing.T) {
	for _, test := range []struct {
		name, result string
		code         int
		wantError    string
	}{
		{"success", "original result", 0, ""}, {"nonzero-result", "original result", 5, ""}, {"empty-failure", "", 5, "codex exec failed (exit status: 5): " + strings.Repeat("é", 300)},
	} {
		t.Run(test.name, func(t *testing.T) {
			f := &pluginCodexFakeExecutor{}
			r, count := pluginCodexFakeRunner(t, f)
			if *count != 0 {
				t.Fatal("constructor launched/created executor")
			}
			f.run = func(ctx context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
				if c.Argv0 != r.CodexBinary || c.Program != r.CodexBinary || c.Dir != "." || !c.IgnoreStdout || c.Stderr == nil || c.WaitDelay != time.Second {
					t.Fatal("Codex process contract lost", c)
				}
				if c.Args[0] != "exec" || c.Args[3] != "read-only" || c.Args[4] != "--output-last-message" || c.Args[6] != "--" || c.Args[7] != "--literal prompt" {
					t.Fatal("source argv changed", c.Args)
				}
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) > protocol.CodexRunTimeout {
					t.Fatal("source deadline lost")
				}
				_, _ = c.Stderr.Write([]byte(strings.Repeat("é", 40000)))
				if got := len(c.Stderr.(*prefixBuffer).data); got != 64*1024 {
					t.Fatal("stderr unbounded", got)
				}
				if err := os.WriteFile(c.Args[5], []byte(test.result), 0600); err != nil {
					t.Fatal(err)
				}
				return ownedcommand.Output{ExitCode: test.code}, nil
			}
			text, err := r.Run(context.Background(), pluginCodexFakeRequest())
			if test.wantError != "" {
				if err == nil || err.Error() != "upstream: "+test.wantError {
					t.Fatal("source error changed", err)
				}
			} else if err != nil || text != test.result {
				t.Fatal(text, err)
			}
			files, err := os.ReadDir(r.TempDir)
			if err != nil || len(files) != 0 {
				t.Fatal("proved result scratch retained", files, err)
			}
		})
	}
}
func TestPluginCodexOwnedUnprovedRetainsAndCloseRetriesWithoutLaunch(t *testing.T) {
	unproved := ownedcommand.OwnershipError{Err: errors.New("fake group proof unavailable")}
	f := &pluginCodexFakeExecutor{closeErrors: []error{unproved, nil}}
	r, count := pluginCodexFakeRunner(t, f)
	f.run = func(context.Context, ownedcommand.Command) (ownedcommand.Output, error) {
		return ownedcommand.Output{}, unproved
	}
	_, err := r.Run(context.Background(), pluginCodexFakeRequest())
	var marker interface{ UnprovedChildOwnership() }
	if !errors.As(err, &marker) {
		t.Fatal("unproved returned success", err)
	}
	files, _ := os.ReadDir(r.TempDir)
	if len(files) != 1 {
		t.Fatal("original result owner removed", files)
	}
	if _, err = r.Run(context.Background(), pluginCodexFakeRequest()); !errors.As(err, &marker) || *count != 1 {
		t.Fatal("unproved owner allowed new work", err, *count)
	}
	if err = r.Close(context.Background()); !errors.As(err, &marker) {
		t.Fatal("failed retirement hidden", err)
	}
	files, _ = os.ReadDir(r.TempDir)
	if len(files) != 1 {
		t.Fatal("failed Close dropped lease", files)
	}
	if err = r.Close(context.Background()); err != nil {
		t.Fatal("retained owner retry failed", err)
	}
	files, _ = os.ReadDir(r.TempDir)
	if len(files) != 0 {
		t.Fatal("proved Close retained scratch", files)
	}
	if _, err = r.Run(context.Background(), pluginCodexFakeRequest()); err == nil {
		t.Fatal("Close did not fence")
	}
}
func TestPluginCodexOwnedCloseCancelsAndJoinsWithoutLaunch(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseCommand := func() { releaseOnce.Do(func() { close(release) }) }
	canceled := make(chan struct{})
	f := &pluginCodexFakeExecutor{}
	r, _ := pluginCodexFakeRunner(t, f)
	t.Cleanup(releaseCommand)
	f.run = func(ctx context.Context, _ ownedcommand.Command) (ownedcommand.Output, error) {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release
		return ownedcommand.Output{}, ctx.Err()
	}
	returned := make(chan error, 1)
	go func() { _, err := r.Run(context.Background(), pluginCodexFakeRequest()); returned <- err }()
	<-started
	short, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.Close(short); !errors.Is(err, context.Canceled) {
		t.Fatal("waiter deadline lost", err)
	}
	<-canceled
	select {
	case <-returned:
		t.Fatal("Close abandoned active fake command")
	default:
	}
	releaseCommand()
	if err := <-returned; err == nil || !strings.Contains(err.Error(), "codex exec canceled") {
		t.Fatal("cancel returned success", err)
	}
	if err := r.Close(context.Background()); err != nil {
		t.Fatal("joined close retry failed", err)
	}
}
func TestPluginCodexOwnedHTTPPropagatesRetirementWithoutLaunch(t *testing.T) {
	failure := ownedcommand.OwnershipError{Err: errors.New("fake outstanding descendant")}
	f := &pluginCodexFakeExecutor{closeErrors: []error{failure, nil}}
	r, _ := pluginCodexFakeRunner(t, f)
	f.run = func(context.Context, ownedcommand.Command) (ownedcommand.Output, error) {
		return ownedcommand.Output{}, failure
	}
	_, _ = r.Run(context.Background(), pluginCodexFakeRequest())
	host := NewSQLHost(nil, nil, r)
	life, err := newHandlerLifetime(context.Background(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	handler := &Handler{o: Options{Host: host}, lifetime: life}
	if err := handler.Close(context.Background()); err == nil {
		t.Fatal("borrowed state release authorized before descendant proof")
	}
	if err := handler.Close(context.Background()); err != nil {
		t.Fatal("retained Close failed", err)
	}
}

func TestPluginCodexOwnedJoinedCleanupDiagnosticWithoutLaunch(t *testing.T) {
	failure := ownedcommand.OwnershipError{Err: errors.New("fake child retained until Close")}
	f := &pluginCodexFakeExecutor{}
	r, _ := pluginCodexFakeRunner(t, f)
	var result string
	f.run = func(_ context.Context, c ownedcommand.Command) (ownedcommand.Output, error) {
		result = c.Args[5]
		return ownedcommand.Output{}, failure
	}
	_, _ = r.Run(context.Background(), pluginCodexFakeRequest())
	if r.Codex.ShutdownComplete() {
		t.Fatal("unproved child received join receipt")
	}
	removes := 0
	r.Codex.remove = func(string) error { removes++; return syscall.EIO }
	life, err := newHandlerLifetime(context.Background(), context.Background())
	if err != nil {
		t.Fatal(err)
	}
	handler := &Handler{o: Options{Host: NewSQLHost(nil, nil, r)}, lifetime: life}
	if handler.ShutdownComplete() {
		t.Fatal("active HTTP service received receipt")
	}
	err = handler.Close(context.Background())
	var diagnostic CodexCleanupDiagnostic
	if !errors.As(err, &diagnostic) || !errors.Is(err, syscall.EIO) || diagnostic.Path != result || !handler.ShutdownComplete() {
		t.Fatal("terminal I/O conflated with native join", err)
	}
	if _, err = os.Stat(result); err != nil {
		t.Fatal("unremovable artifact residue was lost", err)
	}
	if err = handler.Close(context.Background()); err != nil || removes != 1 {
		t.Fatal("terminal cleanup repeated", err, removes)
	}
}
