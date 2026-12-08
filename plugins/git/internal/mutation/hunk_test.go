package mutation

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestHunkMutationsPreservePatchBytes(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is unavailable")
	}
	repo := t.TempDir()
	// A caller running the suite from a worktree can export repository, index,
	// and config overrides. Keep every Git write in the temporary fixture.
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
	git := func(args ...string) []byte {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v: %s", args, err, out)
		}
		return out
	}
	git("init", "-q")
	git("config", "core.autocrlf", "false")
	git("config", "user.name", "Git fixture")
	git("config", "user.email", "fixture@example.test")
	base := []byte("before\r\nold\xe9\r\nafter")
	modified := []byte("before\r\nnew\xea\r\nafter")
	file := filepath.Join(repo, "[example].txt")
	write := func(data []byte) {
		t.Helper()
		if err := os.WriteFile(file, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(base)
	git("add", "--", "[example].txt")
	git("-c", "commit.gpgsign=false", "-c", "core.hooksPath="+os.DevNull, "commit", "-qm", "fixture")
	write(modified)
	patch := git("diff", "--no-color", "--no-ext-diff", "--no-textconv")
	call := func(operation string, patch []byte) result {
		t.Helper()
		payload, err := json.Marshal(map[string]string{
			"operation": operation,
			"path":      repo,
			"patch_hex": hex.EncodeToString(patch),
		})
		if err != nil {
			t.Fatal(err)
		}
		value, err := Handle(payload)
		if err != nil {
			t.Fatal(err)
		}
		return value.(result)
	}
	for _, operation := range []string{"stage_hunk", "unstage_hunk", "discard_hunk"} {
		if got := call(operation, patch); got.Outcome != "applied" || got.SHA != "" {
			t.Fatalf("%s: %+v", operation, got)
		}
		wantIndex := base
		if operation == "stage_hunk" {
			wantIndex = modified
		}
		if got := git("show", ":[example].txt"); !bytes.Equal(got, wantIndex) {
			t.Fatalf("%s index: %q, want %q", operation, got, wantIndex)
		}
		wantWorktree := modified
		if operation == "discard_hunk" {
			wantWorktree = base
		}
		if got, err := os.ReadFile(file); err != nil || !bytes.Equal(got, wantWorktree) {
			t.Fatalf("%s worktree: %q, want %q: %v", operation, got, wantWorktree, err)
		}
	}
	if got := call("unstage_hunk", patch); got.Outcome != "exited" || got.Code == nil || *got.Code == 0 {
		t.Fatalf("non-applying hunk: %+v", got)
	}
}
