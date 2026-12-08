package sessionmanager

import (
	"context"
	"os"
	"otto/internal/chronotime"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
	"time"
)

func TestAgentRunActivitySourceProviderPathsAndRecentFloor(t *testing.T) {
	home := t.TempDir()
	cwd := t.TempDir()
	id := "psid"
	now := time.Now()
	created, _ := chronotime.FromTime(now)
	roots := transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: filepath.Join(home, "claude")}}, Codex: []transcript.Root{{Dir: filepath.Join(home, "codex")}}}
	row := sessionmodel.Session{Provider: "claude", ProviderSessionID: &id, CWD: cwd, CreatedAt: created}
	put := func(path string, at time.Time) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Chtimes(path, at, at); e != nil {
			t.Fatal(e)
		}
	}
	cp := filepath.Join(home, "claude", transcript.EncodeCWD(cwd), id+".jsonl")
	put(cp, now)
	if got := locateActivityArtifact(row, roots, home); got == nil || *got != cp {
		t.Fatal(got)
	}
	row.Provider = "codex"
	xp := filepath.Join(home, "codex", "2026", "10", "23", "rollout-x-"+id+".jsonl")
	put(xp, now.Add(-3*time.Second))
	if got := locateActivityArtifact(row, roots, home); got != nil {
		t.Fatal("accepted stale rollout", *got)
	}
	put(xp, now.Add(-time.Second))
	if got := locateActivityArtifact(row, roots, home); got == nil || *got != xp {
		t.Fatal(got)
	}
	row.Provider = "agy"
	db := filepath.Join(home, ".gemini", "antigravity-cli", "conversations", id+".db")
	pb := filepath.Join(filepath.Dir(db), id+".pb")
	put(db, now)
	put(pb, now.Add(time.Second))
	if got := locateActivityArtifact(row, roots, home); got == nil || *got != pb {
		t.Fatal(got)
	}
	for _, bad := range []string{"", "../outside", "a/b", "a\\b", "a\x00b"} {
		row.ProviderSessionID = &bad
		if got := locateActivityArtifact(row, roots, home); got != nil {
			t.Fatal(bad, *got)
		}
	}
}
func TestAgentRunManagerPolicyAndMissingActivity(t *testing.T) {
	m, _, _, _ := fixture(t)
	if !m.SkipPermissions() {
		t.Fatal("source default policy")
	}
	m.providers.SetSkipPermissions(false, nil)
	if m.SkipPermissions() {
		t.Fatal("stale policy")
	}
	if m.ActivityArtifact(context.Background(), "missing") != nil {
		t.Fatal("missing session fabricated artifact")
	}
}

func TestAgentRunActivityCodexPreservesPreEpochCreationFloor(t *testing.T) {
	root := t.TempDir()
	id := "historic"
	created, e := chronotime.FromUnix(-1, 0)
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(root, "rollout-fixture-"+id+".jsonl")
	if e := os.WriteFile(path, []byte("{}"), 0600); e != nil {
		t.Fatal(e)
	}
	stamp := time.Unix(-2, 0)
	if e := os.Chtimes(path, stamp, stamp); e != nil {
		t.Fatal(e)
	}
	row := sessionmodel.Session{Provider: "codex", ProviderSessionID: &id, CreatedAt: created}
	roots := transcript.TranscriptRoots{Codex: []transcript.Root{{Dir: root}}}
	if got := locateActivityArtifact(row, roots, t.TempDir()); got == nil || *got != path {
		t.Fatalf("valid pre-epoch rollout excluded: %v", got)
	}
}
