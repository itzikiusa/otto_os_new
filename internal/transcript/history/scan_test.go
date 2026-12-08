package history

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
)

func TestScanOnlyTopLevelClaudeAndBoundedCodex(t *testing.T) {
	dir := t.TempDir()
	c, x := filepath.Join(dir, "claude"), filepath.Join(dir, "codex")
	for _, p := range []string{filepath.Join(c, "project", "sid.jsonl"), filepath.Join(c, "project", "sid", "subagents", "agent-x.jsonl"), filepath.Join(c, "project", "notes.txt"), filepath.Join(x, "2026", "01", "01", "rollout-x.jsonl"), filepath.Join(x, "2026", "01", "01", "other.jsonl"), filepath.Join(x, "a", "b", "c", "d", "e", "f", "rollout-too-deep.jsonl")} {
		os.MkdirAll(filepath.Dir(p), 0700)
		os.WriteFile(p, []byte("{}\n"), 0600)
	}
	roots := transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: c}, {Dir: c}}, Codex: []transcript.Root{{Dir: x}}}
	found, bad := ListRoots(roots)
	if bad || len(found) != 2 {
		t.Fatalf("scan %+v errors %v", found, bad)
	}
	if found, bad = ListRoots(transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: filepath.Join(dir, "absent")}}}); bad || len(found) != 0 {
		t.Fatal(found, bad)
	}
}
func TestIndexScanSkipsUnchangedAndPrunesOnlyCompleteNonemptyWalk(t *testing.T) {
	r := indexFixture(t)
	ctx := context.Background()
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	sub := bus.Subscribe()
	defer sub.Close()
	root := filepath.Join(t.TempDir(), "claude")
	p := filepath.Join(root, "project", "sid.jsonl")
	os.MkdirAll(filepath.Dir(p), 0700)
	os.WriteFile(p, []byte("{\"type\":\"user\",\"sessionId\":\"sid\",\"timestamp\":\"2026-01-01T00:00:00Z\",\"message\":{\"content\":\"private fixture\"}}\n"), 0600)
	roots := transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: root}}}
	first, e := Scan(ctx, r, bus, roots, ptr("workspace"))
	if e != nil || first.Scanned != 1 || first.Refreshed != 1 {
		t.Fatal(first, e)
	}
	second, e := Scan(ctx, r, bus, roots, ptr("workspace"))
	if e != nil || second.Refreshed != 0 {
		t.Fatal(second, e)
	}
	row, e := r.Get(ctx, p)
	if e != nil || row == nil || row.ProviderSessionID == nil || *row.ProviderSessionID != "sid" {
		t.Fatal(row, e)
	}
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	progress := event.(events.HistoryIndexProgress)
	if !progress.Done || progress.Total != 1 || progress.Scanned != 1 {
		t.Fatal(progress)
	}
	os.Remove(p)
	Scan(ctx, r, bus, roots, nil)
	if row, _ = r.Get(ctx, p); row == nil {
		t.Fatal("empty walk pruned history")
	}
	next := filepath.Join(root, "project", "other.jsonl")
	os.WriteFile(next, []byte("{}\n"), 0600)
	Scan(ctx, r, bus, roots, nil)
	if row, _ = r.Get(ctx, p); row != nil {
		t.Fatal("complete nonempty walk kept vanished row")
	}
	os.WriteFile(filepath.Join(root, "not-a-directory"), []byte("private fixture"), 0600)
	r.Upsert(ctx, IndexRow{Path: "/private/stale", Provider: "claude"})
	Scan(ctx, r, bus, roots, nil)
	if row, _ = r.Get(ctx, "/private/stale"); row == nil {
		t.Fatal("listing error pruned index")
	}
}

func TestHistoryScanRawSymlinkParentRoots(t *testing.T) {
	base := t.TempDir()
	actual := filepath.Join(base, "actual")
	child := filepath.Join(actual, "child")
	if err := os.MkdirAll(child, 0700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(base, "link")
	if err := os.Symlink(child, link); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"claude/project/sid.jsonl", "codex/2026/rollout-sid.jsonl"} {
		p := filepath.Join(actual, name)
		if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("{}\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	prefix := link + "/.."
	rows, bad := ListRoots(transcript.TranscriptRoots{Claude: []transcript.Root{{Dir: prefix + "/claude"}}, Codex: []transcript.Root{{Dir: prefix + "/codex"}}})
	if bad || len(rows) != 2 {
		t.Fatalf("raw history paths %v bad=%v", rows, bad)
	}
	for _, row := range rows {
		if _, err := os.ReadFile(row.Path); err != nil {
			t.Fatal(err)
		}
	}
}
