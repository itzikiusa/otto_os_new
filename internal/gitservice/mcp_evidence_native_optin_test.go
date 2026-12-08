//go:build darwin && otto_mcp_native

package gitservice

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The optional executable is also the explicitly selected, locally owned
// protocol helper. Normal tests never enable this build tag or helper mode.
func TestMain(m *testing.M) {
	if mode := os.Getenv("OTTO_OWNED_MCP_GIT_HELPER"); mode != "" {
		_, _ = os.Stdout.WriteString(strings.Repeat("🐙", 12000))
		if mode == "fail" {
			os.Exit(7)
		}
		if mode == "block" {
			if err := os.WriteFile(os.Getenv("OTTO_OWNED_MCP_READY"), []byte("ready"), 0600); err != nil {
				os.Exit(8)
			}
			time.Sleep(30 * time.Second)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestOwnedMCPCapabilityRealGitSourceEvidence(t *testing.T) {
	binary := os.Getenv("OTTO_TEST_GIT_BIN")
	if !filepath.IsAbs(binary) {
		t.Fatal("explicit absolute OTTO_TEST_GIT_BIN required")
	}
	root := t.TempDir()
	env := []string{"HOME=" + root, "PATH=/usr/bin:/bin", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=Owned fixture", "GIT_AUTHOR_EMAIL=owned@example.invalid", "GIT_COMMITTER_NAME=Owned fixture", "GIT_COMMITTER_EMAIL=owned@example.invalid", "GIT_AUTHOR_DATE=2026-01-01T00:00:00Z", "GIT_COMMITTER_DATE=2026-01-01T00:00:00Z", "LC_ALL=C"}
	run := func(args ...string) string {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, binary, append([]string{"-C", root}, args...)...)
		cmd.Env = env
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("owned Git %v: %v: %s", args, err, out)
		}
		return string(out)
	}
	run("init", "--quiet")
	run("config", "core.quotepath", "false")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("initial\n"), 0600); err != nil {
		t.Fatal(err)
	}
	run("add", "tracked.txt")
	run("commit", "--quiet", "-m", "Owned initial commit")
	if err := os.WriteFile(filepath.Join(root, "tracked.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 1200; i++ {
		if err := os.WriteFile(filepath.Join(root, fmt.Sprintf("u%04d-🐙.txt", i)), []byte("owned\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	g := New(root, Options{Lifecycle: context.Background(), GitBinary: binary, Environment: env})
	defer g.Close()
	for _, args := range [][]string{{"status", "--porcelain"}, {"diff", "--stat", "HEAD"}, {"log", "-n", "20", "--pretty=format:%h %an %ad %s", "--date=short", "HEAD"}} {
		full := []rune(run(args...))
		if args[0] == "status" && len(full) <= 8000 {
			t.Fatal("owned fixture must exercise source truncation")
		}
		want := full
		if len(want) > 8000 {
			want = want[:8000]
		}
		got, err := g.ReadMCPCapability(context.Background(), args)
		if err != nil || got != string(want) {
			t.Fatalf("source evidence %s: err=%v, got runes=%d want=%d", args[0], err, len([]rune(got)), len(want))
		}
	}
}

func TestOwnedMCPCapabilityDrainsExitAndJoinsCancellation(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for _, mode := range []string{"ok", "fail", "block"} {
		t.Run(mode, func(t *testing.T) {
			ready := filepath.Join(root, "ready-"+mode)
			env := []string{"HOME=" + root, "PATH=/usr/bin:/bin", "OTTO_OWNED_MCP_GIT_HELPER=" + mode, "OTTO_OWNED_MCP_READY=" + ready}
			g := New(root, Options{Lifecycle: context.Background(), GitBinary: binary, Environment: env})
			defer g.Close()
			if mode != "block" {
				got, err := g.ReadMCPCapability(context.Background(), []string{"status", "--porcelain"})
				if mode == "ok" && (err != nil || got != strings.Repeat("🐙", 8000)) {
					t.Fatalf("prefix/drain: len=%d err=%v", len([]rune(got)), err)
				}
				if mode == "fail" {
					var exit *exec.ExitError
					if !errors.As(err, &exit) || exit.ExitCode() != 7 {
						t.Fatalf("must retain real exit after long output: %v", err)
					}
				}
				return
			}
			done := make(chan error, 1)
			go func() {
				_, err := g.ReadMCPCapability(context.Background(), []string{"status", "--porcelain"})
				done <- err
			}()
			deadline := time.Now().Add(5 * time.Second)
			for {
				if _, err := os.Stat(ready); err == nil {
					break
				}
				if time.Now().After(deadline) {
					t.Fatal("owned helper did not enter blocked state")
				}
				time.Sleep(time.Millisecond)
			}
			closed := make(chan struct{})
			go func() { g.Close(); close(closed) }()
			select {
			case <-closed:
			case <-time.After(5 * time.Second):
				t.Fatal("Close failed to join owned command")
			}
			select {
			case err := <-done:
				if err == nil {
					t.Fatal("cancelled command falsely succeeded")
				}
			case <-time.After(time.Second):
				t.Fatal("owned command did not return after joined Close")
			}
			if _, err := g.ReadMCPCapability(context.Background(), []string{"status", "--porcelain"}); err == nil {
				t.Fatal("command admitted after Close")
			}
		})
	}
}
