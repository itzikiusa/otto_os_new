package gitservice

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/core"
	"otto/internal/gitcmd"
)

func fixtureGit(t *testing.T, root string, args ...string) string {
	t.Helper()
	command := gitcmd.HardenedStdCommand(args...)
	gitcmd.TestHermetic(command)
	command.Dir = root
	command.Env = append(command.Env, "GIT_AUTHOR_NAME=Fixture", "GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=fixture@example.invalid", "GIT_CONFIG_NOSYSTEM=1")
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("fixture git %v: %v: %s", args, err, output)
	}
	return strings.TrimSpace(string(output))
}
func fixture(t *testing.T) (*LocalGit, string) {
	t.Helper()
	root := t.TempDir()
	fixtureGit(t, root, "init", "-b", "main")
	fixtureGit(t, root, "config", "user.name", "Fixture")
	fixtureGit(t, root, "config", "user.email", "fixture@example.invalid")
	service := New(root, Options{Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	t.Cleanup(service.Close)
	return service, root
}
func writeFixture(t *testing.T, root, name, text string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}
func errorKind(t *testing.T, err error, kind core.Kind) {
	t.Helper()
	var actual core.Error
	if !errors.As(err, &actual) || actual.Kind != kind {
		t.Fatalf("error=%#v; want kind %v", err, kind)
	}
}
func TestLiteralPathsUnbornStageUnstageCommitAndLog(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "app/[id]/page.tsx", "one\n")
	writeFixture(t, root, "app/d/page.tsx", "other\n")
	status, err := git.Status(ctx)
	if err != nil || status.Branch != "main" || len(status.Changes) != 2 {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	if err := git.Stage(ctx, []string{"app/[id]/page.tsx"}); err != nil {
		t.Fatal(err)
	}
	status, err = git.Status(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range status.Changes {
		if row.Path == "app/[id]/page.tsx" && !row.Staged {
			t.Fatal("literal selected path not staged")
		}
		if row.Path == "app/d/page.tsx" && row.Staged {
			t.Fatal("pathspec magic staged another user's path")
		}
	}
	if err := git.Unstage(ctx, []string{"app/[id]/page.tsx"}); err != nil {
		t.Fatal(err)
	}
	if output := fixtureGit(t, root, "diff", "--cached", "--name-only"); output != "" {
		t.Fatalf("unborn unstage=%s", output)
	}
	if err := git.Stage(ctx, []string{"app/[id]/page.tsx"}); err != nil {
		t.Fatal(err)
	}
	sha, err := git.Commit(ctx, "first", false)
	if err != nil || len(sha) != 40 {
		t.Fatalf("commit=%s %v", sha, err)
	}
	history, err := git.Log(ctx, LogOptions{Limit: 0})
	if err != nil || len(history) != 1 || history[0].SHA != sha || history[0].Subject != "first" {
		t.Fatalf("history=%+v err=%v", history, err)
	}
	if history[0].Parents == nil || history[0].Refs == nil {
		t.Fatal("source array fields must serialize as arrays")
	}
}
func TestOptionAndPathGuardsRunBeforeSpawning(t *testing.T) {
	t.Parallel()
	git, _ := fixture(t)
	for _, target := range []string{"commit:--output=/tmp/forbidden", "range:--a..b", "range:a...--b", "range:a b..c"} {
		_, err := ParseDiffTarget(target)
		errorKind(t, err, core.Invalid)
	}
	for _, path := range []string{"", "nul\x00path", "new\nline", "return\rpath"} {
		errorKind(t, git.Stage(context.Background(), []string{path}), core.Invalid)
	}
}
func TestMissingCheckoutIsConflictAndAmendKeepsMessage(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	ctx := context.Background()
	writeFixture(t, root, "file", "one\n")
	if err := git.Stage(ctx, []string{"file"}); err != nil {
		t.Fatal(err)
	}
	if _, err := git.Commit(ctx, "original", false); err != nil {
		t.Fatal(err)
	}
	errorKind(t, git.Checkout(ctx, "unknown-branch", false), core.Conflict)
	writeFixture(t, root, "file", "two\n")
	if err := git.Stage(ctx, []string{"file"}); err != nil {
		t.Fatal(err)
	}
	if _, err := git.Commit(ctx, "", true); err != nil {
		t.Fatal(err)
	}
	if subject := fixtureGit(t, root, "log", "-1", "--format=%s"); subject != "original" {
		t.Fatalf("subject=%q", subject)
	}
}
func TestDaemonCommandsNeverExecutePlantedHooksOrFSMonitor(t *testing.T) {
	t.Parallel()
	git, root := fixture(t)
	marker := filepath.Join(t.TempDir(), "planted")
	script := "#!/bin/sh\necho planted > '" + marker + "'\n"
	hook := filepath.Join(root, ".hooks/pre-commit")
	if err := os.MkdirAll(filepath.Dir(hook), 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "config", "core.hooksPath", ".hooks")
	if err := os.WriteFile(hook, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	monitor := filepath.Join(root, "monitor")
	if err := os.WriteFile(monitor, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, root, "config", "core.fsmonitor", monitor)
	writeFixture(t, root, "file", "safe\n")
	if _, err := git.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := git.Stage(context.Background(), []string{"file"}); err != nil {
		t.Fatal(err)
	}
	if _, err := git.Commit(context.Background(), "safe", false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("planted executable ran: %v", err)
	}
}
func TestReadCancellationAndWriteDisconnectLifetime(t *testing.T) {
	_, root := fixture(t)
	shim := filepath.Join(t.TempDir(), "git-fixture")
	ready := filepath.Join(t.TempDir(), "ready")
	done := filepath.Join(t.TempDir(), "done")
	calls := filepath.Join(t.TempDir(), "calls")
	began := time.Now()
	t.Cleanup(func() {
		data, err := os.ReadFile(calls)
		t.Logf("fixture elapsed=%s invocations=%q read_error=%v", time.Since(began), data, err)
	})
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nprintf '%s\\n' \"$*\" >> '"+calls+"'\ncase \"$*\" in\n  'config --get core.hooksPath') exit 1 ;;\n  commit) ;;\n  *) echo 'unexpected fixture invocation' >&2; exit 97 ;;\nesac\necho ready > '"+ready+"'\nsleep .2\necho done > '"+done+"'\necho fixture\n"), 0700); err != nil {
		t.Fatal(err)
	}
	git := New(root, Options{GitBinary: shim, LocalTimeout: time.Second})
	defer git.Close()
	ctx, cancel := context.WithCancel(context.Background())
	result := make(chan error, 1)
	go func() { _, err := git.Run(ctx, []string{"commit"}); result <- err }()
	for i := 0; i < 100; i++ {
		if _, err := os.Stat(ready); err == nil {
			break
		}
		time.Sleep(time.Millisecond * 5)
	}
	if _, err := os.Stat(ready); err != nil {
		cancel()
		t.Fatalf("actual commit did not reach readiness within original observation bound: %v", err)
	}
	cancel()
	if err := <-result; err != nil {
		t.Fatalf("write canceled by disconnect: %v", err)
	}
	if _, err := os.Stat(done); err != nil {
		t.Fatalf("write did not complete: %v", err)
	}
	ctx, cancel = context.WithCancel(context.Background())
	cancel()
	if _, err := git.RunRead(ctx, []string{"status"}); err == nil {
		t.Fatal("read ignored request cancellation")
	}
}
func TestReadStdoutCapAndNoRawShellEvaluation(t *testing.T) {
	_, root := fixture(t)
	shim := filepath.Join(t.TempDir(), "git-fixture")
	if err := os.WriteFile(shim, []byte("#!/bin/sh\nprintf '12345678901234567890'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	git := New(root, Options{GitBinary: shim, StdoutLimit: 8})
	defer git.Close()
	_, err := git.RunRead(context.Background(), []string{"status"})
	errorKind(t, err, core.Upstream)
	if _, err = exec.LookPath("git"); err != nil {
		t.Fatal(err)
	}
}
