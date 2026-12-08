//go:build (darwin || linux) && cgo && otto_gitrun_native

package gitrun

import (
	"bytes"
	"context"
	"errors"
	"os/exec"
	"testing"
	"time"
)

// Root-only actual process qualification. Every executable is /bin/sh, every
// directory is private, and no installed git/provider/user profile is opened.
func nativeFixture(t *testing.T, ctx context.Context, script string) *exec.Cmd {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", script)
	cmd.Dir = dir
	cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin"}
	return cmd
}
func TestCoordinatorActualOutputExitAndStderrParity(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := nativeFixture(t, ctx, "printf original-out; printf original-err >&2; exit 7")
	out, err := Output(ctx, cmd)
	exit, ok := err.(*exec.ExitError)
	if !ok || exit.ExitCode() != 7 || string(out) != "original-out" || string(exit.Stderr) != "original-err" {
		t.Fatal("actual original output/exit contract changed")
	}
}
func TestCoordinatorActualCancellationAfterLeaderExitDrainsAndJoinsGroup(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	cmd := nativeFixture(t, ctx, "printf ready; (sleep 30) & exit 0")
	out, err := Output(ctx, cmd)
	if !errors.Is(err, context.DeadlineExceeded) || !bytes.Equal(out, []byte("ready")) || cmd.ProcessState == nil {
		t.Fatal("original cancel/output/Wait contract not proved")
	}
}
