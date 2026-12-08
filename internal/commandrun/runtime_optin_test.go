//go:build proof_runtime && (darwin || linux)

package commandrun

// Coordinator-only private executable/process-group gates. No provider or user data.
import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func privateProcessEnvironment(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("HOME", dir)
	t.Setenv("TMPDIR", dir)
	t.Setenv("PATH", "/usr/bin:/bin")
	return dir
}
func TestVerificationSourceActualSuccessAndFailure(t *testing.T) {
	dir := privateProcessEnvironment(t)
	// Preserve all three original proof_assembly command assertions as well as
	// the shared-runner stream/error coverage below.
	original := Verify(context.Background(), dir, "true", 30)
	if !original.Success || original.ExitCode != 0 {
		t.Fatal(original)
	}
	original = Verify(context.Background(), dir, "exit 3", 30)
	if original.Success || original.ExitCode != 3 {
		t.Fatal(original)
	}
	original = Verify(context.Background(), dir, "echo hello", 30)
	if !strings.Contains(original.Output, "hello") {
		t.Fatal(original)
	}
	out := Verify(context.Background(), dir, "printf ok; printf warn >&2", 10)
	if !out.Success || out.ExitCode != 0 || out.Output != "ok\n--- stderr ---\nwarn" {
		t.Fatal(out)
	}
	out = Verify(context.Background(), dir, "printf failed; exit 7", 10)
	if out.Success || out.ExitCode != 7 || out.Output != "failed" {
		t.Fatal(out)
	}
}
func TestVerificationSourceActualTimeoutKillsDescendants(t *testing.T) {
	dir := privateProcessEnvironment(t)
	start := time.Now()
	out := Verify(context.Background(), dir, "(sleep 2; printf leaked > leaked) & wait", 1)
	if out.Success || out.ExitCode != -1 || out.Output != "verification timed out after 1s" || time.Since(start) > 2*time.Second {
		t.Fatal(out, time.Since(start))
	}
	time.Sleep(1500 * time.Millisecond)
	if _, err := os.Stat(filepath.Join(dir, "leaked")); !os.IsNotExist(err) {
		t.Fatal("descendant survived", err)
	}
}
func TestVerificationSourceActualCancellationAndNormalCleanup(t *testing.T) {
	dir := privateProcessEnvironment(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan CmdRun, 1)
	go func() { done <- Verify(ctx, dir, "(sleep 2; printf leaked > leaked) & printf ready > ready; wait", 10) }()
	deadline := time.After(2 * time.Second)
	for {
		if _, err := os.Stat(filepath.Join(dir, "ready")); err == nil {
			break
		}
		select {
		case <-deadline:
			cancel()
			t.Fatal("private command did not start")
		case <-time.After(5 * time.Millisecond):
		}
	}
	cancel()
	select {
	case out := <-done:
		if out.Success || out.Output != "verification cancelled" {
			t.Fatal(out)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not join")
	}
	// Source ProcessGroup drop kills descendants even after successful shell exit.
	out := Verify(context.Background(), dir, "(sleep 2; printf leaked > normal-leaked) >/dev/null 2>&1 & printf done", 10)
	if !out.Success || out.Output != "done" {
		t.Fatal(out)
	}
	time.Sleep(2200 * time.Millisecond)
	for _, name := range []string{"leaked", "normal-leaked"} {
		if _, err := os.Stat(filepath.Join(dir, name)); !os.IsNotExist(err) {
			t.Fatal("private descendant survived", name, err)
		}
	}
}
func TestVerificationSourceActualBothStreamsDrainBounded(t *testing.T) {
	dir := privateProcessEnvironment(t)
	out := Verify(context.Background(), dir, "head -c 3145728 /dev/zero; head -c 3145728 /dev/zero >&2; printf done > completed", 10)
	if !out.Success || len(out.Output) > 2*StreamBytes+256 || strings.Count(out.Output, "bytes omitted") != 2 {
		t.Fatal(out.Success, len(out.Output))
	}
	b, err := os.ReadFile(filepath.Join(dir, "completed"))
	if err != nil || string(b) != "done" {
		t.Fatal(string(b), err)
	}
}
