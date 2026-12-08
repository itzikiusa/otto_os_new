package mutation

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func isolateBranchGit(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "GIT_") {
			t.Setenv(key, value)
			if err := os.Unsetenv(key); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_DATE", "2026-01-01T00:00:00Z")
	t.Setenv("GIT_COMMITTER_DATE", "2026-01-01T00:00:00Z")
}

func TestBranchMutationsMatchNativeGit(t *testing.T) {
	isolateBranchGit(t)
	runGit := func(repo string, args ...string) (string, string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(cmd.Environ(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		return string(out), stderr.String(), err
	}
	git := func(repo string, args ...string) string {
		t.Helper()
		out, stderr, err := runGit(repo, args...)
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, stderr)
		}
		return strings.TrimSpace(out)
	}
	native, candidate := t.TempDir(), t.TempDir()
	for _, repo := range []string{native, candidate} {
		git(repo, "init", "-qb", "main", "--template=")
		git(repo, "config", "user.name", "Fixture")
		git(repo, "config", "user.email", "fixture@example.test")
		git(repo, "config", "commit.gpgsign", "false")
		git(repo, "config", "core.hooksPath", os.DevNull)
		git(repo, "commit", "-qm", "first", "--allow-empty")
		git(repo, "commit", "-qm", "second", "--allow-empty")
		git(repo, "config", "remote.origin.url", "file:///unused-otto-branch-fixture")
		git(repo, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
		git(repo, "config", "branch.autoSetupMerge", "false")
		git(repo, "update-ref", "refs/remotes/origin/topic/track", "HEAD~1")
		if err := os.WriteFile(filepath.Join(repo, "dirty.txt"), []byte("untouched\x00\xff"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	type operation struct {
		input map[string]any
		args  []string
	}
	create := func(name, start string, track bool, args ...string) operation {
		return operation{map[string]any{"operation": "create_branch", "name": name, "start_point": start, "track": track}, args}
	}
	rename := func(from, name string) operation {
		return operation{map[string]any{"operation": "rename_branch", "from": from, "name": name},
			[]string{"branch", "-m", "--end-of-options", from, name}}
	}
	for _, step := range []operation{
		create("topic/from-head", "", false, "branch", "--end-of-options", "topic/from-head"),
		create("topic/from-base", "HEAD~1", false, "branch", "--end-of-options", "topic/from-base", "HEAD~1"),
		create("topic/explicit", "origin/topic/track", false, "branch", "--end-of-options", "topic/explicit", "origin/topic/track"),
		create("topic/track", "origin/topic/track", true, "branch", "--track", "--end-of-options", "topic/track", "origin/topic/track"),
		rename("topic/track", "topic/révision"),
		rename("topic/révision", "topic/from-base"),
		rename("main", "trunk"),
		create("topic/invalid..ref", "", false, "branch", "--end-of-options", "topic/invalid..ref"),
		create("topic/missing", "refs/heads/not-here", false, "branch", "--end-of-options", "topic/missing", "refs/heads/not-here"),
	} {
		stdout, stderr, nativeErr := runGit(native, step.args...)
		step.input["path"] = candidate
		payload, err := json.Marshal(step.input)
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := Handle(payload)
		if err != nil {
			t.Fatalf("%v: %v", step.args, err)
		}
		got := decoded.(result)
		if nativeErr == nil {
			if got.Outcome != "applied" || got.SHA != "" {
				t.Fatalf("%v: %+v, want applied", step.args, got)
			}
		} else {
			var exit *exec.ExitError
			if !errors.As(nativeErr, &exit) || got.Outcome != "exited" || got.Code == nil || *got.Code != exit.ExitCode() ||
				got.Stdout == nil || *got.Stdout != stdout || got.Stderr == nil || *got.Stderr != stderr {
				t.Fatalf("%v: %+v, want %v, stdout %q, stderr %q", step.args, got, nativeErr, stdout, stderr)
			}
		}
		for _, probe := range [][]string{
			{"for-each-ref", "--format=%(refname) %(objectname) %(upstream)", "refs/heads"},
			{"config", "--local", "--list"}, {"symbolic-ref", "HEAD"},
			{"status", "--porcelain=v1"},
		} {
			if a, b := git(native, probe...), git(candidate, probe...); a != b {
				t.Fatalf("%v after %v: native %q, Go %q", probe, step.args, a, b)
			}
		}
	}
	if data, err := os.ReadFile(filepath.Join(candidate, "dirty.txt")); err != nil || string(data) != "untouched\x00\xff" {
		t.Fatalf("worktree contents: %q, %v", data, err)
	}
}

func TestBranchMutationCannotFetchPromisedCommit(t *testing.T) {
	isolateBranchGit(t)
	source, candidate, native := t.TempDir(), t.TempDir(), t.TempDir()
	git := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, output)
		}
		return strings.TrimSpace(string(output))
	}
	git(source, "init", "-qb", "main", "--template=")
	git(source, "config", "user.name", "Fixture")
	git(source, "config", "user.email", "fixture@example.test")
	git(source, "config", "commit.gpgsign", "false")
	git(source, "config", "core.hooksPath", os.DevNull)
	git(source, "config", "uploadpack.allowFilter", "true")
	git(source, "config", "uploadpack.allowAnySHA1InWant", "true")
	git(source, "commit", "-qm", "available", "--allow-empty")
	for _, repo := range []string{candidate, native} {
		git(repo, "-c", "protocol.file.allow=always", "clone", "-q", "--filter=blob:none", "file://"+source, ".")
		git(repo, "config", "protocol.file.allow", "always")
	}
	git(source, "commit", "-qm", "promised", "--allow-empty")
	sha := git(source, "rev-parse", "HEAD")
	// The native command can fetch that object from its disposable local
	// origin, so the same write must fail inside the ref-only worker.
	git(native, "branch", "--end-of-options", "fetched", sha)
	payload, err := json.Marshal(map[string]string{
		"operation": "create_branch", "path": candidate, "name": "fetched", "start_point": sha,
	})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := Handle(payload)
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.(result); got.Outcome != "exited" || got.Code == nil || *got.Code == 0 {
		t.Fatalf("worker followed the promisor transport: %+v", got)
	}
	if ref := git(candidate, "for-each-ref", "--format=%(refname)", "refs/heads/fetched"); ref != "" {
		t.Fatalf("Go worker unexpectedly created %s", ref)
	}
}
