package mutation

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestStashWorkerMatchesNativeSavedAndAppliedState(t *testing.T) {
	isolateBranchGit(t)
	run := func(t *testing.T, repo string, success bool, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(cmd.Environ(), "LC_ALL=C")
		out, err := cmd.CombinedOutput()
		if success != (err == nil) {
			t.Fatalf("git %v: %v, %s", args, err, out)
		}
		return string(out)
	}
	write := func(t *testing.T, repo, path, contents string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, path), []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	invoke := func(t *testing.T, repo, operation, sha string) map[string]any {
		t.Helper()
		payload, err := json.Marshal(map[string]string{"path": repo, "operation": operation, "sha": sha})
		if err != nil {
			t.Fatal(err)
		}
		response, err := Handle(payload)
		if err != nil {
			t.Fatal(err)
		}
		data, err := json.Marshal(response)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		return fields
	}
	for _, conflict := range []bool{false, true} {
		name := "apply and retain"
		if conflict {
			name = "conflict and retain"
		}
		t.Run(name, func(t *testing.T) {
			native, goRepo := t.TempDir(), t.TempDir()
			for _, dir := range []string{native, goRepo} {
				run(t, dir, true, "init", "-qb", "main", "--template=")
				run(t, dir, true, "config", "user.name", "Fixture")
				run(t, dir, true, "config", "user.email", "fixture@example.test")
				write(t, dir, "change.txt", "base\n")
				run(t, dir, true, "add", "change.txt")
				run(t, dir, true, "commit", "-qm", "base")
			}
			if fields := invoke(t, goRepo, "stash_save", ""); fields["outcome"] != "no_changes" {
				t.Fatalf("clean stash save = %v", fields)
			}
			for _, dir := range []string{native, goRepo} {
				write(t, dir, "change.txt", "saved side\n")
				run(t, dir, true, "add", "change.txt")
				write(t, dir, "untracked.bin", "saved\x00\xff")
			}
			run(t, native, true, "stash", "push", "--include-untracked")
			if fields := invoke(t, goRepo, "stash_save", ""); fields["outcome"] != "applied" {
				t.Fatalf("stash save = %v", fields)
			}
			sha := strings.TrimSpace(run(t, native, true, "rev-parse", "refs/stash"))
			if got := strings.TrimSpace(run(t, goRepo, true, "rev-parse", "refs/stash")); got != sha {
				t.Fatalf("Go saved %s, want %s", got, sha)
			}
			for _, dir := range []string{native, goRepo} {
				if _, err := os.Stat(filepath.Join(dir, "untracked.bin")); !os.IsNotExist(err) {
					t.Fatalf("stash did not move the untracked bytes: %v", err)
				}
				if conflict {
					write(t, dir, "change.txt", "committed side\n")
					run(t, dir, true, "commit", "-qam", "new side")
				}
			}
			run(t, native, !conflict, "-c", "merge.conflictStyle=diff3", "stash", "apply", sha)
			step := "stash_apply"
			if conflict {
				step = "stash_pop_sha"
			}
			fields := invoke(t, goRepo, step, sha)
			if fields["outcome"] != "stash_applied" || fields["conflicted"] != conflict {
				t.Fatalf("stash apply = %v, want conflict %t", fields, conflict)
			}
			for _, args := range [][]string{
				{"status", "--porcelain=v1", "-z"},
				{"ls-files", "--stage"},
				{"stash", "list", "--format=%H %gs"},
			} {
				if a, b := run(t, native, true, args...), run(t, goRepo, true, args...); a != b {
					t.Fatalf("git %v: native %q, Go %q", args, a, b)
				}
			}
			for _, path := range []string{"change.txt", "untracked.bin"} {
				want, err := os.ReadFile(filepath.Join(native, path))
				if err != nil {
					t.Fatal(err)
				}
				got, err := os.ReadFile(filepath.Join(goRepo, path))
				if err != nil || string(want) != string(got) {
					t.Fatalf("%s: native %q, Go %q, %v", path, want, got, err)
				}
			}
		})
	}
}
