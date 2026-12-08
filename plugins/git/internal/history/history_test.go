package history

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type fixture struct {
	t    testing.TB
	repo string
	env  []string
}

func historyFixture(t testing.TB) fixture {
	t.Helper()
	dir := t.TempDir()
	f := fixture{t: t, repo: filepath.Join(dir, "repo"), env: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + dir, "XDG_CONFIG_HOME=" + dir,
		"GIT_CONFIG_NOSYSTEM=1", "LC_ALL=C", "GIT_TERMINAL_PROMPT=0",
	}}
	if err := os.Mkdir(f.repo, 0o700); err != nil {
		t.Fatal(err)
	}
	f.git("init", "-b", "main")
	f.git("config", "user.name", "Otto Test")
	f.git("config", "user.email", "otto@test.local")
	f.git("config", "commit.gpgsign", "false")
	f.env = append(f.env, "GIT_AUTHOR_DATE=2026-12-05T10:00:00+02:00", "GIT_COMMITTER_DATE=2026-12-05T10:00:00+02:00")
	f.file("old name.md", "one\ntwo\nthree\nfour\n")
	f.file("item[x].txt", "literal\n")
	f.file("itemx.txt", "ordinary\n")
	f.git("add", "--", ".")
	f.git("commit", "-m", "start")
	f.git("branch", "release")
	f.git("tag", "-a", "release-tag", "-m", "fixture tag")
	f.env = append(f.env, "GIT_AUTHOR_DATE=2026-12-05T10:00:01+02:00", "GIT_COMMITTER_DATE=2026-12-05T10:00:01+02:00")
	f.file("old name.md", "one\nTWO\nthree\nfour\n")
	f.git("commit", "-am", "edit old name")
	f.env = append(f.env, "GIT_AUTHOR_DATE=2026-12-05T10:00:02+02:00", "GIT_COMMITTER_DATE=2026-12-05T10:00:02+02:00")
	f.git("mv", "old name.md", "new name.md")
	f.git("commit", "-m", "Rename [sample]")
	f.git("branch", "develop")
	f.git("config", "remote.origin.url", ".")
	f.git("config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	f.git("update-ref", "refs/remotes/origin/main", "HEAD~1")
	f.git("symbolic-ref", "refs/remotes/origin/HEAD", "refs/remotes/origin/main")
	f.git("branch", "--set-upstream-to=origin/main", "main")
	return f
}

func (f fixture) git(args ...string) string {
	f.t.Helper()
	c := exec.Command("git", args...)
	c.Dir = f.repo
	c.Env = f.env
	out, err := c.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v: %v: %s", args, err, out)
	}
	return string(out)
}

func (f fixture) file(name, value string) {
	f.t.Helper()
	if err := os.WriteFile(filepath.Join(f.repo, name), []byte(value), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func invoke(t testing.TB, f fixture, operation string, fields map[string]any) any {
	t.Helper()
	if fields == nil {
		fields = map[string]any{}
	}
	fields["path"], fields["operation"] = f.repo, operation
	wire, err := json.Marshal(fields)
	if err != nil {
		t.Fatal(err)
	}
	res, err := HandleContext(context.Background(), wire)
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestFileHistoryMatchesGitAndFollowsRename(t *testing.T) {
	f := historyFixture(t)
	got := invoke(t, f, "file_history", map[string]any{"file": "new name.md"}).([]CommitInfo)
	stdout := f.git("--literal-pathspecs", "log", "--no-show-signature", "--follow", "--format=%H%x00%s%x00", "--", "new name.md")
	var rows []string
	for _, line := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		rows = append(rows, strings.TrimSuffix(line, "\x00"))
	}
	var actual []string
	for _, row := range got {
		actual = append(actual, row.SHA+"\x00"+row.Subject)
	}
	if !reflect.DeepEqual(actual, rows) || len(actual) != 3 {
		t.Fatalf("history got %q, git stdout decoded %q", actual, rows)
	}
	literal := invoke(t, f, "log", map[string]any{"file": "item[x].txt", "limit": 0}).([]CommitInfo)
	if len(literal) != 1 || literal[0].Subject != "start" {
		t.Fatalf("literal history: %+v", literal)
	}
	filtered := invoke(t, f, "log", map[string]any{"grep": "[SAMPLE]", "limit": 5}).([]CommitInfo)
	if len(filtered) != 1 || filtered[0].Subject != "Rename [sample]" {
		t.Fatalf("fixed-string history: %+v", filtered)
	}
	until := strings.TrimSpace(f.git("rev-parse", "HEAD~2"))[:8]
	page := invoke(t, f, "log", map[string]any{"until": strings.ToUpper(until), "limit": 1}).([]CommitInfo)
	if len(page) != 3 || !strings.HasPrefix(page[2].SHA, until) {
		t.Fatalf("until page: %+v", page)
	}
}

func TestRefsMatchGitObjectNamesAndTracking(t *testing.T) {
	f := historyFixture(t)
	got := invoke(t, f, "refs", nil).(RefsResponse)
	if got.BaseBranch == nil || *got.BaseBranch != "main" {
		t.Fatalf("base: %+v", got.BaseBranch)
	}
	var heads []string
	for _, branch := range got.Local {
		heads = append(heads, branch.Name+" "+branch.SHA)
	}
	if strings.Join(heads, "\n")+"\n" != f.git("for-each-ref", "--format=%(refname:lstrip=2) %(objectname)", "refs/heads") {
		t.Fatalf("refs: %v", heads)
	}
	main := got.Local[1]
	if !main.IsCurrent || main.Ahead != 1 || main.Behind != 0 || main.Upstream == nil || *main.Upstream != "origin/main" {
		t.Fatalf("main: %+v", main)
	}
	release := got.Local[2]
	if !release.MergedIntoBase || !reflect.DeepEqual(release.MergedInto, []string{"main", "develop"}) {
		t.Fatalf("release: %+v", release)
	}
	if len(got.Remote) != 1 || got.Remote[0].Name != "origin/main" {
		t.Fatalf("remotes: %+v", got.Remote)
	}
	if len(got.Tags) != 1 || got.Tags[0].SHA != strings.TrimSpace(f.git("rev-parse", "release-tag^{commit}")) {
		t.Fatalf("tags: %+v", got.Tags)
	}
}

func TestRefsReturnsAncestryLookupFailure(t *testing.T) {
	bin := t.TempDir()
	script := filepath.Join(bin, "git")
	const fixtureGit = `#!/bin/sh
case "$2" in
--merged=*)
  echo 'fixture ancestry failure' >&2
  exit 1
  ;;
esac
printf 'refs/heads/main\t0123456789012345678901234567890123456789\tcommit\t*\t\t\t\t\t\t0\n'
`
	if err := os.WriteFile(script, []byte(fixtureGit), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	git := LocalGit{repoPath: t.TempDir()}
	_, err := git.Refs(context.Background(), nil)
	if err == nil || err.Error() != "fixture ancestry failure" {
		t.Fatalf("expected ancestry lookup error, got %v", err)
	}
}

func TestBlamePreservesPreviousRenamePath(t *testing.T) {
	f := historyFixture(t)
	got := invoke(t, f, "blame", map[string]any{"file": "new name.md", "rev": " HEAD "}).(BlameResponse)
	direct := f.git("blame", "--porcelain", "HEAD", "--", "new name.md")
	var expected []string
	for _, line := range strings.Split(direct, "\n") {
		if content, ok := strings.CutPrefix(line, "\t"); ok {
			expected = append(expected, content)
		}
	}
	var actual []string
	foundPrevious := false
	for _, row := range got.Lines {
		actual = append(actual, row.Text...)
		foundPrevious = foundPrevious || row.Previous != nil && row.Previous.Path == "old name.md"
	}
	if got.Rev != "HEAD" || !reflect.DeepEqual(actual, expected) || !foundPrevious {
		t.Fatalf("blame: %+v versus %q", got, expected)
	}
}

func TestRepoFileReadUsesBlobAndStagedRenameFallback(t *testing.T) {
	f := historyFixture(t)
	f.git("mv", "new name.md", "draft name.md")
	got := invoke(t, f, "file", map[string]any{"file": "draft name.md"}).(FileResponse)
	expect := f.git("cat-file", "blob", "HEAD:new name.md")
	if !got.Exists || got.Binary || got.Truncated || got.Content == nil || *got.Content != expect {
		t.Fatalf("file: %+v, git blob %q", got, expect)
	}
	old := invoke(t, f, "file", map[string]any{"file": "draft name.md", "rev": "HEAD~1"}).(FileResponse)
	if old.Exists || old.Content != nil {
		t.Fatalf("fallback should only apply to HEAD: %+v", old)
	}
	f.file("binary.dat", "zero\x00more")
	f.file("capped.txt", strings.Repeat("A", 4*1024*1024-1)+"🌿")
	f.git("add", "--", ".")
	f.git("commit", "-m", "test blobs")
	bin := invoke(t, f, "file", map[string]any{"file": "binary.dat"}).(FileResponse)
	if !bin.Exists || !bin.Binary || bin.Content != nil {
		t.Fatalf("binary: %+v", bin)
	}
	bounded := invoke(t, f, "file", map[string]any{"file": "capped.txt"}).(FileResponse)
	if !bounded.Exists || !bounded.Truncated || bounded.Content == nil || len(*bounded.Content) != 4*1024*1024-1 || strings.ContainsRune(*bounded.Content, '�') {
		t.Fatal("blob cap must drop an incomplete UTF-8 code point")
	}
}

func TestDiffMatchesGitForTrackedRenameAndUntrackedFile(t *testing.T) {
	f := historyFixture(t)
	f.git("mv", "new name.md", "final [name].md")
	f.file("itemx.txt", "ordinary\nnew\n")
	f.file("draft.txt", "draft\r\nlast")
	rename := invoke(t, f, "diff", map[string]any{"target": "staged", "file": "final [name].md", "old_path": "new name.md", "summary": true}).(DiffResponse)
	raw := f.git("--literal-pathspecs", "diff", "--cached", "--raw", "--numstat", "-z", "-M", "-l1000", "--", "final [name].md", "new name.md")
	if !strings.Contains(raw, "R100\x00new name.md\x00final [name].md\x00") || len(rename.Files) != 1 {
		t.Fatalf("rename summary %+v; direct %q", rename, raw)
	}
	row := rename.Files[0]
	if row.OldPath == nil || *row.OldPath != "new name.md" || row.Path != "final [name].md" || row.Status == nil || *row.Status != "renamed" || row.HunksOmitted == nil || !*row.HunksOmitted {
		t.Fatalf("rename row: %+v", row)
	}
	working := invoke(t, f, "diff", map[string]any{"target": "working"}).(DiffResponse)
	var draft *FileDiff
	for i := range working.Files {
		if working.Files[i].Path == "draft.txt" {
			draft = &working.Files[i]
		}
	}
	if draft == nil || draft.Fingerprint != "" || len(draft.Hunks) != 1 || len(draft.Hunks[0].Lines) != 2 || draft.Hunks[0].Lines[0].Content != "draft" || draft.Hunks[0].Lines[1].Content != "last" {
		t.Fatalf("untracked row: %+v", draft)
	}
	actual := invoke(t, f, "diff", map[string]any{"target": "worktree", "file": "itemx.txt"}).(DiffResponse)
	patch := f.git("--literal-pathspecs", "-c", "core.quotePath=false", "diff", "--no-color", "--no-ext-diff", "--no-textconv", "--src-prefix=a/", "--dst-prefix=b/", "--submodule=short", "--ignore-submodules=dirty", "-U3", "-M", "-l1000", "--", "itemx.txt")
	if len(actual.Files) != 1 || actual.Files[0].Fingerprint != fmt.Sprintf("%x", sha256.Sum256([]byte(patch))) {
		t.Fatalf("fingerprint differs from raw Git stdout: %+v", actual)
	}
}

func TestOnlyKnownOperationsAndGuardedArguments(t *testing.T) {
	f := historyFixture(t)
	for _, fields := range []map[string]any{
		{"operation": "exec", "file": "HEAD"},
		{"operation": "log", "until": "ref"},
		{"operation": "log", "follow": true},
		{"operation": "file", "file": "../outside"},
		{"operation": "file", "file": "-leading"},
		{"operation": "blame", "file": "new name.md", "rev": "--help"},
		{"operation": "diff", "target": "commit:--help"},
		{"operation": "diff", "target": "range:main..--help"},
	} {
		fields["path"] = f.repo
		raw, _ := json.Marshal(fields)
		if _, err := HandleContext(context.Background(), raw); err == nil {
			t.Fatalf("accepted invalid input %+v", fields)
		}
	}
}

func TestDiffCommitAndRangesWithBranchDivergence(t *testing.T) {
	f := historyFixture(t)
	f.git("checkout", "-b", "topic", "HEAD~1")
	f.file("feature.txt", "Topic line\n")
	f.git("add", "--", "feature.txt")
	f.git("commit", "-m", "add feature")
	f.git("checkout", "main")

	for _, tc := range []struct {
		target string
		args   []string
		paths  []string
	}{
		{"commit:topic", []string{"show", "-m", "--first-parent", "--format=", "--name-only", "topic"}, []string{"feature.txt"}},
		{"range:main...topic", []string{"diff", "--name-only", "main...topic"}, []string{"feature.txt"}},
		{"range:main..topic", []string{"diff", "--name-only", "-M", "main..topic"}, []string{"feature.txt", "old name.md"}},
	} {
		got := invoke(t, f, "diff", map[string]any{"target": tc.target}).(DiffResponse)
		paths := []string{}
		for _, file := range got.Files {
			paths = append(paths, file.Path)
			if file.Fingerprint != "" {
				t.Fatalf("immutable %s fingerprint: %s", tc.target, file.Fingerprint)
			}
		}
		pathsDirect := strings.Split(strings.TrimSpace(f.git(tc.args...)), "\n")
		if !reflect.DeepEqual(paths, tc.paths) || !reflect.DeepEqual(paths, pathsDirect) {
			t.Errorf("%s paths %q, direct %q, want %q", tc.target, paths, pathsDirect, tc.paths)
		}
	}
}

func TestDiffPerFileCapAndFullMode(t *testing.T) {
	f := historyFixture(t)
	f.file("added.txt", strings.Repeat("a line\n", 5100))
	defaultView := invoke(t, f, "diff", map[string]any{"target": "working", "file": "added.txt"}).(DiffResponse).Files[0]
	if defaultView.TooLarge == nil || !*defaultView.TooLarge || defaultView.HunksOmitted == nil || !*defaultView.HunksOmitted ||
		defaultView.Added == nil || *defaultView.Added != 5100 || len(defaultView.Hunks) != 0 {
		t.Fatalf("default cap: %+v", defaultView)
	}
	full := invoke(t, f, "diff", map[string]any{"target": "working", "file": "added.txt", "full": true}).(DiffResponse).Files[0]
	if len(full.Hunks) != 1 || len(full.Hunks[0].Lines) != 5100 || full.HunksOmitted != nil {
		t.Fatalf("full file did not retain all 5100 lines")
	}
}

func BenchmarkHistoryFixture(b *testing.B) {
	f := historyFixture(b)
	operations := []struct {
		name   string
		fields map[string]any
		direct []string
	}{
		{"log", map[string]any{"limit": 50}, []string{"log", "--no-show-signature", "-n", "50", "--skip", "0", logFormat}},
		{"refs", nil, []string{"for-each-ref", "refs/heads", "refs/remotes", "refs/tags"}},
		{"blame", map[string]any{"file": "new name.md"}, []string{"blame", "--porcelain", "HEAD", "--", "new name.md"}},
		{"file", map[string]any{"file": "new name.md"}, []string{"cat-file", "blob", "HEAD:new name.md"}},
		{"diff", map[string]any{"target": "commit:HEAD"}, []string{"show", "--format=", "--first-parent", "-m", "HEAD"}},
	}
	for _, op := range operations {
		b.Run(op.name+"/worker", func(b *testing.B) {
			for range b.N {
				_ = invoke(b, f, op.name, op.fields)
			}
		})
		b.Run(op.name+"/git-stdout", func(b *testing.B) {
			for range b.N {
				_ = f.git(op.direct...)
			}
		})
	}
}

func TestUnfilteredLogKeepsNativeDecorationOrder(t *testing.T) {
	f := historyFixture(t)
	f.git("branch", "branch,comma", "HEAD~1")
	got := invoke(t, f, "log", nil).([]CommitInfo)
	want := [][]string{
		{"HEAD -> main", "develop"},
		{"branch,comma", "origin/HEAD", "origin/main"},
		{"release", "tag: release-tag"},
	}
	for i, row := range got {
		if !reflect.DeepEqual(row.Refs, want[i]) {
			t.Errorf("row %d decorations: got %q, want %q", i, row.Refs, want[i])
		}
	}
}

func TestWorkerHistoryDeadlineStopsSlowGit(t *testing.T) {
	bin := t.TempDir()
	script := filepath.Join(bin, "git")
	if err := os.WriteFile(script, []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin)
	payload, _ := json.Marshal(map[string]string{"operation": "blame", "path": t.TempDir(), "file": "fixture"})
	start := time.Now()
	_, err := Handle(payload)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected worker deadline, got %v", err)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("timed-out Git subprocess cleanup stalled")
	}
}
