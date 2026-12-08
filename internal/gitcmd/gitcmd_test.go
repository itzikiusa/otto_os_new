package gitcmd

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func envValue(t *testing.T, cmd *exec.Cmd, key string) string {
	t.Helper()
	value := ""
	count := 0
	for _, entry := range cmd.Env {
		if strings.HasPrefix(entry, key+"=") {
			value = strings.TrimPrefix(entry, key+"=")
			count++
		}
	}
	if count != 1 {
		t.Fatalf("%s occurs %d times in command environment", key, count)
	}
	return value
}

func TestBuildersHardenWithoutChangingArguments(t *testing.T) {
	t.Setenv("GIT_CONFIG_PARAMETERS", "'core.fsmonitor=malicious'")
	t.Setenv("GIT_PAGER", "malicious")
	t.Setenv("GIT_TERMINAL_PROMPT", "1")
	t.Setenv("OTTO_GITCMD_INHERITED", "preserved")
	t.Setenv("GIT_CONFIG_GLOBAL", "/retained/user/config")
	for _, cmd := range []*exec.Cmd{HardenedCommand(context.Background(), "status", "--porcelain"), HardenedStdCommand("status", "--porcelain")} {
		if !reflect.DeepEqual(cmd.Args, []string{"git", "status", "--porcelain"}) {
			t.Fatalf("argv = %q", cmd.Args)
		}
		for key, want := range map[string]string{"GIT_CONFIG_PARAMETERS": HardenedGitConfig, "GIT_PAGER": "cat", "GIT_TERMINAL_PROMPT": "0", "OTTO_GITCMD_INHERITED": "preserved", "GIT_CONFIG_GLOBAL": "/retained/user/config"} {
			if got := envValue(t, cmd, key); got != want {
				t.Errorf("%s = %q, want %q", key, got, want)
			}
		}
		if cmd.Stdin != nil {
			t.Fatal("default stdin must be closed (os/exec nil stdin)")
		}
	}
}

func TestHardenExistingCommandPreservesCwdAndEnvironment(t *testing.T) {
	cmd := exec.Command("git", "rev-parse", "--show-toplevel")
	cmd.Dir = t.TempDir()
	dir := cmd.Dir
	cmd.Env = []string{"CUSTOM=kept", "GIT_PAGER=bad", "GIT_PAGER=also-bad"}
	cmd.Stdin = strings.NewReader("must be replaced")
	Harden(cmd)
	if cmd.Dir != dir {
		t.Fatal("Harden changed cwd")
	}
	if got := envValue(t, cmd, "CUSTOM"); got != "kept" {
		t.Fatal(got)
	}
	if got := envValue(t, cmd, "GIT_PAGER"); got != "cat" {
		t.Fatal(got)
	}
	if cmd.Stdin != nil {
		t.Fatal("Harden must close stdin")
	}
	// The primitive exposes exec.Cmd so LocalGit can apply its existing,
	// authorization-aware hook-verb policy after construction.
	cmd.Env = append(cmd.Env, "GIT_CONFIG_PARAMETERS='core.fsmonitor=false'")
	if got := cmd.Environ(); got[len(got)-1] != "GIT_CONFIG_PARAMETERS='core.fsmonitor=false'" {
		t.Fatalf("override lost: %q", got)
	}
}

func TestHermeticDisablesOnlyUserAndSystemConfig(t *testing.T) {
	cmd := HardenedStdCommand("status")
	TestHermetic(cmd)
	if got := envValue(t, cmd, "GIT_CONFIG_GLOBAL"); got != os.DevNull {
		t.Fatal(got)
	}
	if got := envValue(t, cmd, "GIT_CONFIG_NOSYSTEM"); got != "1" {
		t.Fatal(got)
	}
	if got := envValue(t, cmd, "GIT_CONFIG_PARAMETERS"); got != HardenedGitConfig {
		t.Fatal(got)
	}
}

func fixtureGit(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := HardenedCommand(context.Background(), args...)
	cmd.Dir = dir
	TestHermetic(cmd)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return out
}

func TestRealRepoSuppressesFsmonitorAndHooks(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Fatal("git required:", err)
	}
	repo := t.TempDir()
	fixtureGit(t, repo, "init", "--initial-branch=main")
	marker := filepath.Join(repo, "executed")
	program := filepath.Join(repo, "malicious-monitor")
	if err := os.WriteFile(program, []byte("#!/bin/sh\nprintf executed >> '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "config", "core.fsmonitor", program)
	hooks := filepath.Join(repo, "hostile-hooks")
	if err := os.Mkdir(hooks, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(hooks, "reference-transaction"), []byte("#!/bin/sh\nprintf executed >> '"+marker+"'\n"), 0700); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "config", "core.hooksPath", hooks)
	for key, want := range map[string]string{"core.fsmonitor": "false", "core.hooksPath": os.DevNull} {
		if got := strings.TrimSpace(string(fixtureGit(t, repo, "config", "--get", key))); got != want {
			t.Fatalf("effective %s = %q, want %q", key, got, want)
		}
	}
	if err := os.WriteFile(filepath.Join(repo, "tracked"), []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	fixtureGit(t, repo, "add", "tracked")
	fixtureGit(t, repo, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "-c", "commit.gpgsign=false", "commit", "-m", "fixture")
	fixtureGit(t, repo, "status", "--porcelain")
	fixtureGit(t, repo, "update-ref", "refs/heads/test", "HEAD")
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("repo-configured program ran (or stat failed): %v", err)
	}
	resolvedRepo, err := filepath.EvalSymlinks(repo)
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(fixtureGit(t, repo, "rev-parse", "--show-toplevel"))); got != resolvedRepo {
		t.Fatalf("cwd = %q, want %q", got, resolvedRepo)
	}
}
