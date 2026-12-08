package sessionmanager

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/accountsrepo"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
)

func transcriptFixtureFile(t *testing.T, path string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte("fixture"), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestTranscriptLocatorUsesSourceRootsAndUnavailablePrecedence(t *testing.T) {
	c, x := t.TempDir(), t.TempDir()
	cwd, sid := "/private/project", "fixture-id"
	roots := transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: c}}, Codex: []transcript.Root{{Dir: x}}}
	for _, tc := range []struct {
		provider string
		id       *string
		want     transcript.UnavailableReason
	}{{"shell", nil, transcript.ProviderUnsupported}, {"claude", nil, transcript.NoProviderSessionID}, {"codex", strPtr(""), transcript.NoProviderSessionID}, {"claude", &sid, transcript.TranscriptMissing}, {"codex", &sid, transcript.CodexRolloutUnresolved}} {
		path, why := TranscriptPathIn(roots, tc.provider, cwd, tc.id)
		if path != "" || why == nil || *why != tc.want {
			t.Fatalf("%s: path=%q why=%v want=%s", tc.provider, path, why, tc.want)
		}
	}
	// With no roots source never enters the per-root missing-ID check.
	if _, why := TranscriptPathIn(transcript.TranscriptRoots{}, "claude", cwd, nil); why == nil || *why != transcript.TranscriptMissing {
		t.Fatalf("empty roots precedence=%v", why)
	}
	exact := filepath.Join(c, transcript.EncodeCWD(cwd), sid+".jsonl")
	transcriptFixtureFile(t, exact)
	if path, why := TranscriptPathIn(roots, "claude", cwd, &sid); why != nil || path != exact {
		t.Fatalf("exact=%q %v", path, why)
	}
	if e := os.Remove(exact); e != nil {
		t.Fatal(e)
	}
	fallback := filepath.Join(c, "other-project", sid+".jsonl")
	transcriptFixtureFile(t, fallback)
	if path, why := TranscriptPathInRoots(c, x, "claude", cwd, &sid); why != nil || path != fallback {
		t.Fatalf("fallback=%q %v", path, why)
	}
	extra := t.TempDir()
	preferred := filepath.Join(extra, "project", sid+".jsonl")
	transcriptFixtureFile(t, preferred)
	roots.Claude = append([]transcript.Root{{Dir: extra}}, roots.Claude...)
	if path, why := TranscriptPathIn(roots, "claude", cwd, &sid); why != nil || path != preferred {
		t.Fatalf("root ordering=%q %v", path, why)
	}
}

func TestCodexLocatorNewestFirstDepthBoundAndSourceSymlinkSemantics(t *testing.T) {
	root, sid := t.TempDir(), "fixture-id"
	older := filepath.Join(root, "2025", "12", "31", "rollout-old-"+sid+".jsonl")
	newer := filepath.Join(root, "2026", "01", "02", "rollout-new-"+sid+".jsonl")
	transcriptFixtureFile(t, older)
	transcriptFixtureFile(t, newer)
	if got := CodexRolloutPathUnder(root, sid); got == nil || *got != newer {
		t.Fatalf("newest=%v", got)
	}
	deepRoot := t.TempDir()
	deep := filepath.Join(deepRoot, "1", "2", "3", "4", "5", "6", "rollout-too-deep-"+sid+".jsonl")
	transcriptFixtureFile(t, deep)
	if got := CodexRolloutPathUnder(deepRoot, sid); got != nil {
		t.Fatalf("walk crossed source depth5: %v", got)
	}
	isolated := t.TempDir()
	link := filepath.Join(isolated, "rollout-link-"+sid+".jsonl")
	if e := os.Symlink(filepath.Join(isolated, "missing-target"), link); e != nil {
		t.Fatal(e)
	}
	// Source checks filename of non-directory entries, including dangling links.
	if got := CodexRolloutPathUnder(isolated, sid); got == nil || *got != link {
		t.Fatalf("source non-dir filename semantics=%v", got)
	}
	if got := CodexRolloutPathUnder(root, ""); got != nil {
		t.Fatalf("empty id=%v", got)
	}
}

func TestManagerTranscriptRootsUseOwnedHomeExplicitAccountAndIsolation(t *testing.T) {
	m, repo, _, _ := fixture(t)
	m.options.ProviderAccounts = accountsrepo.New(repo.Pool())
	m.options.ProviderAccountsRoot = t.TempDir()
	row := sessionmodel.Session{Meta: json.RawMessage(`{"account_id":"private-account"}`)}
	roots := m.TranscriptRootsIn(transcript.RootsEnv{}, row)
	want := filepath.Join(m.options.ProviderAccountsRoot, "private-account", "projects")
	if got := roots.ClaudeDirs(); len(got) != 1 || got[0] != want {
		t.Fatalf("account roots=%#v", got)
	}
	row.Meta = json.RawMessage(`{"account_id":"../invalid"}`)
	if roots := m.TranscriptRootsIn(transcript.RootsEnv{}, row); len(roots.AllDirs()) != 0 {
		t.Fatalf("invalid account fell back to default %#v", roots)
	}
	c, x := t.TempDir(), t.TempDir()
	roots = m.TranscriptRootsIn(transcript.RootsEnv{Explicit: c + ":" + x}, row)
	if roots.ClaudeDirs()[0] != c || roots.CodexDirs()[0] != x {
		t.Fatalf("explicit roots did not win: %#v", roots)
	}
	roots = m.TranscriptRootsIn(transcript.RootsEnv{Isolated: true}, row)
	if len(roots.ClaudeDirs()) != 1 || roots.ClaudeDirs()[0] != filepath.Join(m.options.DataDir, "e2e-transcripts", "claude") {
		t.Fatalf("isolated roots=%#v", roots)
	}
}
