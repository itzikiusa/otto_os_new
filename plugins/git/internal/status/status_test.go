package status

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestStatusReportsRealGitChanges(t *testing.T) {
	root := initRepo(t)
	writeFile(t, root, "old name.txt", "original\n")
	writeFile(t, root, "partially staged.txt", "original\n")
	writeFile(t, root, ".gitignore", "*.ignore\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-qm", "initial")
	runGit(t, root, "mv", "old name.txt", "café.txt")
	writeFile(t, root, "partially staged.txt", "staged\n")
	runGit(t, root, "add", "partially staged.txt")
	writeFile(t, root, "partially staged.txt", "staged\nunstaged\n")
	writeFile(t, root, "line\nbreak.txt", "untracked\n")
	writeFile(t, root, "untracked.ignore", "ignored\n")
	// A symbolic upstream that diverges in both directions without a network
	// remote. Use a local tracking branch with a distinct commit.
	runGit(t, root, "branch", "tracking")
	runGit(t, root, "update-ref", "refs/heads/tracking", runGit(t, root, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "upstream"))
	runGit(t, root, "update-ref", "refs/heads/main", runGit(t, root, "commit-tree", "HEAD^{tree}", "-p", "HEAD", "-m", "local"))
	runGit(t, root, "branch", "--set-upstream-to", "tracking")

	want := `{
		"branch":"main","upstream":"tracking","ahead":1,"behind":1,
		"changes":[
			{"path":"café.txt","orig_path":"old name.txt","kind":"renamed","staged":true,"unstaged":false},
			{"path":"partially staged.txt","orig_path":null,"kind":"modified","staged":true,"unstaged":true},
			{"path":"line\nbreak.txt","orig_path":null,"kind":"untracked","staged":false,"unstaged":true}
		]
	}`
	assertJSON(t, invoke(t, root, false), want)
}

func TestStatusHandlesUnbornAndSuppressesUntracked(t *testing.T) {
	root := initRepo(t)
	writeFile(t, root, "new.txt", "untracked\n")
	assertJSON(t, invoke(t, root, true), `{
		"branch":"main","upstream":null,"ahead":0,"behind":0,"changes":[]
	}`)
}

func TestStatusFindsLinkedWorktreeConflict(t *testing.T) {
	root := initRepo(t)
	writeFile(t, root, "conflict.txt", "base\n")
	runGit(t, root, "add", ".")
	runGit(t, root, "commit", "-qm", "initial")
	worktree := filepath.Join(t.TempDir(), "worktree")
	runGit(t, root, "worktree", "add", "-qb", "side", worktree)

	writeFile(t, root, "conflict.txt", "main\n")
	runGit(t, root, "commit", "-qam", "main")
	writeFile(t, worktree, "conflict.txt", "side\n")
	runGit(t, worktree, "commit", "-qam", "side")
	if out, err := gitCommand(worktree, "merge", "main").CombinedOutput(); err == nil {
		t.Fatalf("expected a merge conflict, got %s", out)
	}

	assertJSON(t, invoke(t, worktree, false), `{
		"branch":"side","upstream":null,"ahead":0,"behind":0,"op_in_progress":"merge",
		"changes":[{"path":"conflict.txt","orig_path":null,"kind":"conflicted","staged":false,"unstaged":true}]
	}`)
	assertJSON(t, invoke(t, root, false), `{
		"branch":"main","upstream":null,"ahead":0,"behind":0,"changes":[]
	}`)
}

func TestStatusCarriesOnlyFirst5000UntrackedPaths(t *testing.T) {
	root := initRepo(t)
	writeFile(t, root, "staged.txt", "staged\n")
	runGit(t, root, "add", "staged.txt")
	for i := 0; i < 5002; i++ {
		writeFile(t, root, fmt.Sprintf("untracked/%04d.txt", i), "")
	}
	data := invoke(t, root, false)
	var decoded struct {
		Changes []struct {
			Path string `json:"path"`
			Kind string `json:"kind"`
		} `json:"changes"`
		Total     int  `json:"untracked_total"`
		Truncated bool `json:"untracked_truncated"`
	}
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatal(err)
	}
	if !decoded.Truncated || decoded.Total != 5002 || len(decoded.Changes) != 5001 {
		t.Fatalf("got truncated=%t, total=%d, rows=%d", decoded.Truncated, decoded.Total, len(decoded.Changes))
	}
	if first, last := decoded.Changes[0], decoded.Changes[5000]; first.Kind != "added" || first.Path != "staged.txt" || last.Path != "untracked/4999.txt" {
		t.Fatalf("unexpected first and last rows: %+v, %+v", first, last)
	}
}

func TestStatusDoesNotReportNonRepositoryAsEmpty(t *testing.T) {
	if _, err := Handle(request(t, t.TempDir(), false)); err == nil {
		t.Fatal("status succeeded outside a Git working tree")
	}
}

func TestPorcelainCopyAndLossyPaths(t *testing.T) {
	raw := []byte("# branch.head (detached)\x00" +
		"2 C. N... 100644 100644 100644 fff ggg C100 copy.txt\x00? source.txt\x00" +
		"? broken-\xf0\x9f-\xff\xff.txt\x00")
	result := parseStatus(raw, untrackedCap)
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	assertJSON(t, data, `{
		"branch":"(detached)","upstream":null,"ahead":0,"behind":0,
		"changes":[
			{"path":"copy.txt","orig_path":"? source.txt","kind":"added","staged":true,"unstaged":false},
			{"path":"broken-�-��.txt","orig_path":null,"kind":"untracked","staged":false,"unstaged":true}
		]
	}`)
}

func BenchmarkStatus(b *testing.B) {
	path := initRepo(b)
	for i := 0; i < 200; i++ {
		writeFile(b, path, fmt.Sprintf("tracked/%04d.txt", i), "tracked\n")
		writeFile(b, path, fmt.Sprintf("new/%04d.txt", i), "untracked\n")
	}
	runGit(b, path, "add", "tracked")
	runGit(b, path, "commit", "-qm", "init")
	writeFile(b, path, "tracked/0010.txt", "changed\n")
	args := request(b, path, false)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Handle(args); err != nil {
			b.Fatal(err)
		}
	}
}

func initRepo(t testing.TB) string {
	t.Helper()
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	root := t.TempDir()
	runGit(t, root, "init", "-qb", "main")
	runGit(t, root, "config", "user.email", "git-fixture@example.test")
	runGit(t, root, "config", "user.name", "Git Fixture")
	return root
}

func gitCommand(dir string, args ...string) *exec.Cmd {
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	return cmd
}

func runGit(t testing.TB, dir string, args ...string) string {
	t.Helper()
	out, err := gitCommand(dir, args...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %q: %v\n%s", args, err, out)
	}
	return strings.TrimSuffix(string(out), "\n")
}

func writeFile(t testing.TB, root, name, content string) {
	t.Helper()
	path := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func request(t testing.TB, path string, suppressUntracked bool) json.RawMessage {
	t.Helper()
	data, err := json.Marshal(map[string]any{"path": path, "suppress_untracked": suppressUntracked})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func invoke(t testing.TB, path string, suppressUntracked bool) []byte {
	t.Helper()
	result, err := Handle(request(t, path, suppressUntracked))
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func assertJSON(t *testing.T, got []byte, expected string) {
	t.Helper()
	var actual, want any
	if err := json.Unmarshal(got, &actual); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(expected), &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(actual, want) {
		t.Fatalf("got %s\nwant %s", got, expected)
	}
}
