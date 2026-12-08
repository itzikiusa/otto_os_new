//go:build darwin || linux

package orchestrator

import (
	"context"
	"errors"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestSourceExecPromptArgBoundary(t *testing.T) {
	cwd := t.TempDir()
	script := filepath.Join(cwd, "args.sh")
	if e := os.WriteFile(script, []byte(`for arg in "$@"; do printf '[%s]' "$arg"; done`), 0600); e != nil {
		t.Fatal(e)
	}
	prompt := "---\nname: x\n---\nbody"
	got, e := RunCLIExec(context.Background(), "/bin/sh", []string{script, "exec"}, prompt, cwd, time.Second)
	if e != nil || got != "[exec][--]["+prompt+"]" {
		t.Fatal(got, e)
	}
	flag := "--prompt"
	got, e = RunCLIExecWith(context.Background(), "/bin/sh", []string{script, "exec", "--yes"}, &flag, prompt, cwd, time.Second)
	if e != nil || got != "[exec][--yes][--prompt="+prompt+"]" {
		t.Fatal(got, e)
	}
}
func TestSourceExecFailureTimeoutAndLossy(t *testing.T) {
	cwd := t.TempDir()
	stderr := strings.Repeat("λ", 210)
	_, e := RunCLIExec(context.Background(), "/bin/sh", []string{"-c", "printf '" + stderr + "' >&2; exit 7"}, "x", cwd, time.Second)
	var domain core.Error
	if !errors.As(e, &domain) || domain.Kind != core.Upstream || !strings.HasSuffix(domain.Detail, strings.Repeat("λ", 200)) || !strings.Contains(domain.Detail, "exit status: 7") {
		t.Fatal(e)
	}
	got, e := RunCLIExec(context.Background(), "/bin/sh", []string{"-c", `printf '\377'`}, "x", cwd, time.Second)
	if e != nil || got != "�" {
		t.Fatal(got, e)
	}
	start := time.Now()
	_, e = RunCLIExec(context.Background(), "/bin/sh", []string{"-c", "exec sleep 5"}, "x", cwd, 30*time.Millisecond)
	if !errors.As(e, &domain) || !strings.Contains(domain.Detail, "timed out after 0s") || time.Since(start) > 2*time.Second {
		t.Fatal(e, time.Since(start))
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e = RunCLIExec(ctx, "/bin/sh", nil, "x", cwd, time.Second); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
}
