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

func TestCheckoutMatchesNativeGit(t *testing.T) {
	isolateBranchGit(t)
	run := func(repo string, args ...string) (string, string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(cmd.Environ(), "LC_ALL=C", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat")
		var stderr bytes.Buffer
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		return string(out), stderr.String(), err
	}
	git := func(t *testing.T, repo string, args ...string) string {
		t.Helper()
		out, stderr, err := run(repo, args...)
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, stderr)
		}
		return out
	}
	write := func(t *testing.T, repo, name, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, name), []byte(contents), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	makeRepo := func(t *testing.T) string {
		t.Helper()
		repo := t.TempDir()
		git(t, repo, "init", "-qb", "main", "--template=")
		git(t, repo, "config", "user.name", "Fixture")
		git(t, repo, "config", "user.email", "fixture@example.test")
		write(t, repo, "change.txt", "base\n")
		write(t, repo, "keep.txt", "keep\n")
		git(t, repo, "add", ".")
		git(t, repo, "commit", "-qm", "base")
		git(t, repo, "checkout", "-qb", "feature/révision")
		write(t, repo, "change.txt", "feature\n")
		git(t, repo, "commit", "-qam", "change")
		git(t, repo, "checkout", "-q", "main")
		write(t, repo, "keep.txt", "local staged\n")
		git(t, repo, "add", "keep.txt")
		write(t, repo, "scratch.bin", "untouched\x00\xff")
		return repo
	}
	invoke := func(t *testing.T, repo, branch string) result {
		t.Helper()
		payload, err := json.Marshal(map[string]string{
			"operation": "checkout", "path": repo, "branch": branch,
		})
		if err != nil {
			t.Fatal(err)
		}
		decoded, err := Handle(payload)
		if err != nil {
			t.Fatal(err)
		}
		return decoded.(result)
	}
	for _, scenario := range []struct {
		name   string
		branch string
		dirty  bool
	}{
		{"existing Unicode branch", "feature/révision", false},
		{"conflicting uncommitted bytes", "feature/révision", true},
		{"path-shaped invalid reference", "keep.txt", false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			native, candidate := makeRepo(t), makeRepo(t)
			if scenario.dirty {
				for _, repo := range []string{native, candidate} {
					write(t, repo, "change.txt", "local edits\x00\xff")
				}
			}
			stdout, stderr, nativeErr := run(native, "checkout", "--end-of-options", scenario.branch, "--")
			got := invoke(t, candidate, scenario.branch)
			if nativeErr == nil {
				if got.Outcome != "applied" || got.SHA != "" {
					t.Fatalf("expected applied, got %+v", got)
				}
			} else {
				var exit *exec.ExitError
				if !errors.As(nativeErr, &exit) || got.Outcome != "exited" || got.Code == nil ||
					*got.Code != exit.ExitCode() || got.Stdout == nil || *got.Stdout != stdout ||
					got.Stderr == nil || *got.Stderr != stderr {
					t.Fatalf("expected exact Git error %q, %q, %v, got %+v", stdout, stderr, nativeErr, got)
				}
			}
			for _, args := range [][]string{
				{"symbolic-ref", "HEAD"},
				{"for-each-ref", "--format=%(refname) %(objectname)", "refs/heads"},
				{"status", "--porcelain=v1", "-z"},
				{"diff", "--cached", "--binary"},
			} {
				if want, got := git(t, native, args...), git(t, candidate, args...); want != got {
					t.Fatalf("git %v: native %q, Go %q", args, want, got)
				}
			}
			for _, path := range []string{"change.txt", "keep.txt", "scratch.bin"} {
				want, err := os.ReadFile(filepath.Join(native, path))
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(candidate, path))
				if err != nil || !bytes.Equal(want, got) {
					t.Fatalf("%s: native %q, Go %q (%v)", path, want, got, err)
				}
			}
		})
	}
	t.Run("branch active in another worktree", func(t *testing.T) {
		repo := makeRepo(t)
		git(t, repo, "worktree", "add", "-q", filepath.Join(t.TempDir(), "linked"), "feature/révision")
		stdout, stderr, err := run(repo, "checkout", "--end-of-options", "feature/révision", "--")
		var exit *exec.ExitError
		if !errors.As(err, &exit) || !strings.Contains(stderr, "already used by worktree") {
			t.Fatalf("native did not refuse a branch in use: %v, %q", err, stderr)
		}
		got := invoke(t, repo, "feature/révision")
		if got.Outcome != "exited" || got.Code == nil || *got.Code != exit.ExitCode() ||
			got.Stdout == nil || *got.Stdout != stdout || got.Stderr == nil || *got.Stderr != stderr {
			t.Fatalf("worker did not preserve the worktree refusal: %+v", got)
		}
		if head := git(t, repo, "symbolic-ref", "HEAD"); head != "refs/heads/main\n" {
			t.Fatalf("checkout changed HEAD after refusal: %q", head)
		}
	})
	t.Run("worker cannot execute checkout hook", func(t *testing.T) {
		repo := makeRepo(t)
		if err := os.Mkdir(filepath.Join(repo, ".git", "hooks"), 0o700); err != nil {
			t.Fatal(err)
		}
		write(t, repo, ".git/hooks/post-checkout", "#!/bin/sh\nprintf 'called' > checkout-hook-witness\n")
		got := invoke(t, repo, "feature/révision")
		if got.Outcome != "applied" || strings.TrimSpace(git(t, repo, "branch", "--show-current")) != "feature/révision" {
			t.Fatalf("checkout: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(repo, "checkout-hook-witness")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("worker checkout hook was not blocked: %v", err)
		}
		git(t, repo, "checkout", "-q", "main")
		if data, err := os.ReadFile(filepath.Join(repo, "checkout-hook-witness")); err != nil || string(data) != "called" {
			t.Fatalf("native checkout hook is not active: %q, %v", data, err)
		}
	})
}
