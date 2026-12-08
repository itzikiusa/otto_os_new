package history

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestNativeGraphCacheUsesCompleteRefSnapshot(t *testing.T) {
	f := historyFixture(t)
	realGit, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin := t.TempDir()
	logPath := filepath.Join(bin, "calls")
	script := `#!/bin/sh
if test "$3" = log; then echo log >> "$OTTO_TEST_GRAPH_LOG"; fi
exec "$OTTO_TEST_GRAPH_GIT" "$@"
`
	if err := os.WriteFile(filepath.Join(bin, "git"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, value := range map[string]string{
		"PATH":              bin + string(os.PathListSeparator) + os.Getenv("PATH"),
		"GIT_CONFIG_GLOBAL": os.DevNull, "GIT_CONFIG_NOSYSTEM": "1",
		"OTTO_TEST_GRAPH_LOG": logPath, "OTTO_TEST_GRAPH_GIT": realGit,
	} {
		t.Setenv(name, value)
		f.env = append(f.env, name+"="+value)
	}
	query := func(skip int) []CommitInfo {
		return invoke(t, f, "log", map[string]any{"all": true, "native_graph": true, "limit": 1, "skip": skip}).([]CommitInfo)
	}
	logs := func(want int) {
		t.Helper()
		data, err := os.ReadFile(logPath)
		if err != nil || strings.Count(string(data), "log\n") != want {
			t.Fatalf("Git log calls: got %q, want %d: %v", data, want, err)
		}
	}

	first := query(0)
	secondPage := query(1)
	if first[0].SHA == secondPage[0].SHA {
		t.Fatal("page offset was ignored")
	}
	logs(1)
	first[0].Refs[0] = "changed by caller"
	if refs := query(0)[0].Refs; refs[0] != "HEAD -> main" {
		t.Fatalf("caller changed cached bytes: %q", refs)
	}

	f.git("tag", "fresh-tag")
	if refs := query(0)[0].Refs; !slices.Contains(refs, "tag: fresh-tag") {
		t.Fatalf("missing new tag: %q", refs)
	}
	logs(2)
	tag := filepath.Join(f.repo, ".git", "refs", "tags", "fresh-tag")
	old, err := os.Stat(tag)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(tag, []byte(f.git("rev-parse", "HEAD~1")), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(tag, old.ModTime(), old.ModTime()); err != nil {
		t.Fatal(err)
	}
	if refs := query(0)[0].Refs; slices.Contains(refs, "tag: fresh-tag") {
		t.Fatalf("tag moved while retaining the file's length and mtime: %q", refs)
	}
	logs(3)
	f.git("pack-refs", "--all", "--prune")
	query(0)
	logs(4)
	f.git("symbolic-ref", "HEAD", "refs/heads/develop")
	if refs := query(0)[0].Refs; refs[0] != "HEAD -> develop" {
		t.Fatalf("HEAD switched at the same SHA: %q", refs)
	}
	logs(5)
	f.file("committed.txt", "new commit\n")
	f.git("add", "--", "committed.txt")
	f.git("commit", "-m", "cache invalidation")
	if row := query(0)[0]; row.Subject != "cache invalidation" {
		t.Fatalf("new commit missing: %+v", row)
	}
	logs(6)

	unsupported := func(fields map[string]any) {
		t.Helper()
		fields["operation"], fields["all"], fields["native_graph"] = "log", true, true
		input, err := json.Marshal(fields)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HandleContext(context.Background(), input); err == nil {
			t.Fatalf("previous graph cache entry masked unsupported input %+v", fields)
		}
	}
	unsupported(map[string]any{"path": f.repo, "grep": "cache invalidation"})
	linked := filepath.Join(t.TempDir(), "linked")
	f.git("worktree", "add", "--detach", linked, "HEAD")
	unsupported(map[string]any{"path": linked})
	query(0)
	logs(6)

	if err := os.WriteFile(filepath.Join(f.repo, ".git", "shallow"), []byte(f.git("rev-parse", "HEAD")), 0o600); err != nil {
		t.Fatal(err)
	}
	unsupported(map[string]any{"path": f.repo})
	logs(6)
}

func TestNativeGraphPagesMatchUniqueTimestampOrder(t *testing.T) {
	repo := t.TempDir()
	f := fixture{t: t, repo: repo, env: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + repo, "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_DATE=@1750000300 +0200",
		"GIT_COMMITTER_DATE=@1750000010 -0700", "GIT_AUTHOR_NAME=Author", "GIT_AUTHOR_EMAIL=author@example.test",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=git@example.test",
	}}
	t.Setenv("HOME", repo)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	f.git("init", "--quiet", "--initial-branch=main", "--template=")
	tree := strings.TrimSpace(f.git("write-tree"))
	root := strings.TrimSpace(f.git("commit-tree", tree, "-m", "root"))
	// Linear same-second parent->child stays uniquely ordered and eligible.
	linear := strings.TrimSpace(f.git("commit-tree", tree, "-p", root, "-m", "linear"))
	f.env = append(f.env, "GIT_COMMITTER_DATE=@1750000020 -0700")
	one := strings.TrimSpace(f.git("commit-tree", tree, "-p", linear, "-m", "one"))
	f.env = append(f.env, "GIT_COMMITTER_DATE=@1750000030 -0700")
	two := strings.TrimSpace(f.git("commit-tree", tree, "-p", linear, "-m", "two"))
	f.env = append(f.env, "GIT_COMMITTER_DATE=@1750000040 -0700")
	three := strings.TrimSpace(f.git("commit-tree", tree, "-p", linear, "-m", "three"))
	f.git("update-ref", "refs/heads/main", one)
	f.git("update-ref", "refs/heads/feature-a", two)
	f.git("update-ref", "refs/heads/feature-b", three)

	for _, tc := range []struct {
		name string
		args map[string]any
		want []string
	}{
		{"first page", map[string]any{"limit": 3}, []string{three, two, one}},
		{"next page", map[string]any{"limit": 2, "skip": 1}, []string{two, one}},
		{"until", map[string]any{"limit": 1, "until": one[:8]}, []string{three, two, one}},
		{"until with skip", map[string]any{"limit": 1, "skip": 1, "until": one[:8]}, []string{two, one}},
		{"missing cursor", map[string]any{"limit": 1, "until": "deadbeef"}, []string{three, two, one, linear, root}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.args["all"], tc.args["native_graph"] = true, true
			rows := invoke(t, f, "log", tc.args).([]CommitInfo)
			got := make([]string, 0, len(rows))
			for _, row := range rows {
				got = append(got, row.SHA)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("ordered page got %v, want %v", got, tc.want)
			}
		})
	}
}

func TestNativeGraphRejectsConcurrentDuplicateCommitTimesForFallback(t *testing.T) {
	repo := t.TempDir()
	f := fixture{t: t, repo: repo, env: []string{
		"PATH=" + os.Getenv("PATH"), "HOME=" + repo, "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_DATE=@1750000300 +0200",
		"GIT_COMMITTER_DATE=@1750000010 -0700", "GIT_AUTHOR_NAME=Author", "GIT_AUTHOR_EMAIL=author@example.test",
		"GIT_COMMITTER_NAME=Fixture", "GIT_COMMITTER_EMAIL=git@example.test",
	}}
	t.Setenv("HOME", repo)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	f.git("init", "--quiet", "--initial-branch=main", "--template=")
	tree := strings.TrimSpace(f.git("write-tree"))
	root := strings.TrimSpace(f.git("commit-tree", tree, "-m", "root"))
	f.env = append(f.env, "GIT_COMMITTER_DATE=@1750000020 -0700")
	a1 := strings.TrimSpace(f.git("commit-tree", tree, "-p", root, "-m", "a1"))
	b1 := strings.TrimSpace(f.git("commit-tree", tree, "-p", root, "-m", "b1"))
	f.env = append(f.env, "GIT_COMMITTER_DATE=@1750000030 -0700")
	a2 := strings.TrimSpace(f.git("commit-tree", tree, "-p", a1, "-m", "a2"))
	f.git("update-ref", "refs/heads/main", a2)
	f.git("update-ref", "refs/heads/feature", b1)

	input, err := json.Marshal(map[string]any{"operation": "log", "path": f.repo, "all": true, "native_graph": true, "limit": 200})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HandleContext(context.Background(), input); !errors.Is(err, errGraphLayout) {
		t.Fatalf("expected concurrent duplicate committer timestamps to signal native fallback, got %v", err)
	}
}

func TestNativeGraphRejectsShallowMetadataForFallback(t *testing.T) {
	f := historyFixture(t)
	if err := os.WriteFile(filepath.Join(f.repo, ".git", "shallow"), []byte(f.git("rev-parse", "HEAD")), 0o600); err != nil {
		t.Fatal(err)
	}
	input, err := json.Marshal(map[string]any{"operation": "log", "path": f.repo, "all": true, "native_graph": true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HandleContext(context.Background(), input); err == nil {
		t.Fatal("expected shallow history to signal native fallback")
	}
}

func TestNativeGraphDecoratesLooseRefsBeforePackedRefs(t *testing.T) {
	f := historyFixture(t)
	f.git("update-ref", "refs/heads/b-packed", "HEAD")
	f.git("pack-refs", "--all", "--prune")
	f.git("update-ref", "refs/heads/z-loose", "HEAD")
	rows := invoke(t, f, "log", map[string]any{"all": true, "native_graph": true, "limit": 1}).([]CommitInfo)
	want := []string{"HEAD -> main", "z-loose", "b-packed", "develop"}
	if len(rows) != 1 || !reflect.DeepEqual(rows[0].Refs, want) {
		t.Fatalf("got %+v, want one commit with decorations %q", rows, want)
	}
}

func TestNativeGraphRejectsUnverifiedRefNormalization(t *testing.T) {
	f := historyFixture(t)
	f.git("branch", "-m", "café")
	input, err := json.Marshal(map[string]any{"operation": "log", "path": f.repo, "all": true, "native_graph": true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := HandleContext(context.Background(), input); err == nil {
		t.Fatal("expected native fallback for the unverified Unicode ref layout")
	}
}

func TestNativeGraphOperationEnforcesUnfilteredAll(t *testing.T) {
	f := historyFixture(t)
	rows := invoke(t, f, "native_graph", map[string]any{"all": true, "limit": 2}).([]CommitInfo)
	want := invoke(t, f, "log", map[string]any{"all": true, "native_graph": true, "limit": 2}).([]CommitInfo)
	if !reflect.DeepEqual(rows, want) {
		t.Fatalf("native_graph op got %+v, want %+v", rows, want)
	}
	for _, bad := range []map[string]any{
		{"operation": "native_graph", "path": f.repo},
		{"operation": "native_graph", "path": f.repo, "all": true, "grep": "start"},
		{"operation": "native_graph", "path": f.repo, "all": true, "file": "new name.md"},
	} {
		raw, err := json.Marshal(bad)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HandleContext(context.Background(), raw); err == nil {
			t.Fatalf("native_graph accepted invalid request %+v", bad)
		}
	}
}

func TestNativeGraphLooseVsPackedSeparatorOrder(t *testing.T) {
	t.Run("all packed keeps flat packed-refs order", func(t *testing.T) {
		f := historyFixture(t)
		f.git("update-ref", "refs/heads/a-b", "HEAD")
		f.git("update-ref", "refs/heads/a/b", "HEAD")
		f.git("pack-refs", "--all", "--prune")
		rows := invoke(t, f, "log", map[string]any{"all": true, "native_graph": true, "limit": 1}).([]CommitInfo)
		want := []string{"HEAD -> main", "a-b", "a/b", "develop"}
		if len(rows) != 1 || !reflect.DeepEqual(rows[0].Refs, want) {
			t.Fatalf("all packed got %+v, want refs %q", rows, want)
		}
	})
	t.Run("mixed loose dash and packed slash keeps loose first", func(t *testing.T) {
		f := historyFixture(t)
		f.git("update-ref", "refs/heads/a/b", "HEAD")
		f.git("pack-refs", "--all", "--prune")
		f.git("update-ref", "refs/heads/a-b", "HEAD")
		rows := invoke(t, f, "log", map[string]any{"all": true, "native_graph": true, "limit": 1}).([]CommitInfo)
		want := []string{"HEAD -> main", "a-b", "a/b", "develop"}
		if len(rows) != 1 || !reflect.DeepEqual(rows[0].Refs, want) {
			t.Fatalf("mixed loose a-b got %+v, want refs %q", rows, want)
		}
	})
	t.Run("mixed loose slash and packed dash keeps loose first", func(t *testing.T) {
		f := historyFixture(t)
		f.git("update-ref", "refs/heads/a-b", "HEAD")
		f.git("pack-refs", "--all", "--prune")
		f.git("update-ref", "refs/heads/a/b", "HEAD")
		rows := invoke(t, f, "log", map[string]any{"all": true, "native_graph": true, "limit": 1}).([]CommitInfo)
		want := []string{"HEAD -> main", "a/b", "a-b", "develop"}
		if len(rows) != 1 || !reflect.DeepEqual(rows[0].Refs, want) {
			t.Fatalf("mixed loose a/b got %+v, want refs %q", rows, want)
		}
	})
	t.Run("normal loose refs keep unchanged order", func(t *testing.T) {
		f := historyFixture(t)
		f.git("pack-refs", "--all", "--prune")
		f.git("update-ref", "refs/heads/feature/x", "HEAD")
		f.git("update-ref", "refs/heads/z-loose", "HEAD")
		rows := invoke(t, f, "log", map[string]any{"all": true, "native_graph": true, "limit": 1}).([]CommitInfo)
		want := []string{"HEAD -> main", "feature/x", "z-loose", "develop"}
		if len(rows) != 1 || !reflect.DeepEqual(rows[0].Refs, want) {
			t.Fatalf("normal loose refs got %+v, want refs %q", rows, want)
		}
	})
	t.Run("both loose a-b and a/b fail closed to native", func(t *testing.T) {
		f := historyFixture(t)
		f.git("update-ref", "refs/heads/a-b", "HEAD")
		f.git("update-ref", "refs/heads/a/b", "HEAD")
		input, err := json.Marshal(map[string]any{"operation": "log", "path": f.repo, "all": true, "native_graph": true})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := HandleContext(context.Background(), input); !errors.Is(err, errGraphLayout) {
			t.Fatalf("expected loose a-b vs a/b separator ambiguity to signal native fallback, got %v", err)
		}
	})
}
