package tailer

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
)

func TestSourceCodexThreadUUIDAndSubagentParent(t *testing.T) {
	if got := CodexThreadUUID("/x/rollout-2026-06-18T08-53-25-019ed94a-994a-7010-b01f-9b840c5b7068.jsonl"); got != "019ed94a-994a-7010-b01f-9b840c5b7068" {
		t.Fatal(got)
	}
	for _, p := range []string{"/h/.claude/projects/-p/abc-123.jsonl", "/h/.claude/projects/-p/abc-123/subagents/agent-a1b2.jsonl"} {
		if got := ClaudeSessionStem(p); got != "abc-123" {
			t.Fatal(got)
		}
	}
}
func TestSourceWindowStreamsWidensAndLeavesPartial(t *testing.T) {
	p := filepath.Join(t.TempDir(), "t.jsonl")
	raw := "a\nbb\n" + strings.Repeat("x", 50) + "\npartial"
	if e := os.WriteFile(p, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	parse := func(s string) *int { n := len(strings.TrimSpace(s)); return &n }
	w, e := ReadLinesWindow(p, 0, uint64(len(raw)), 4, parse)
	if e != nil || w == nil || !reflect.DeepEqual(w.Lines, []Line[int]{{0, 1}}) || w.Consumed != 2 || !w.More {
		t.Fatal(w, e)
	}
	w, e = ReadLinesWindow(p, w.Consumed, uint64(len(raw)), 4, parse)
	if e != nil || w == nil || !reflect.DeepEqual(w.Lines, []Line[int]{{2, 2}}) || !w.More {
		t.Fatal(w, e)
	}
	w, e = ReadLinesWindow(p, w.Consumed, uint64(len(raw)), 4, parse)
	if e != nil || w == nil || !reflect.DeepEqual(w.Lines, []Line[int]{{5, 50}}) || w.Consumed != 56 {
		t.Fatal(w, e)
	}
	w, e = ReadLinesWindow(p, 56, uint64(len(raw)), 4, parse)
	if e != nil || w != nil {
		t.Fatal(w, e)
	}
}
func TestSourceWatcherPathsAndListingSizes(t *testing.T) {
	root := t.TempDir()
	c := filepath.Join(root, ".claude/projects")
	x := filepath.Join(root, ".codex/sessions")
	for _, tc := range []struct {
		p   string
		yes bool
	}{{"-p/s.jsonl", true}, {"-p/s/subagents/a.jsonl", true}, {"-p/s/tool-results/t.jsonl", false}, {"-p/s.meta.json", false}, {"-p/.jsonl", false}} {
		if got := IsClaudeTranscript(c, filepath.Join(c, tc.p)); got != tc.yes {
			t.Fatal(tc, got)
		}
	}
	if IsClaudeTranscript(c, filepath.Join(root, "elsewhere/-p/s.jsonl")) {
		t.Fatal("outside root")
	}
	for _, tc := range []struct {
		p   string
		yes bool
	}{{"2026/10/03/rollout-a.jsonl", true}, {"2026/10/03/other.jsonl", false}, {"2026/10/rollout-a.jsonl", false}} {
		if got := IsCodexRollout(x, filepath.Join(x, tc.p)); got != tc.yes {
			t.Fatal(tc, got)
		}
	}
	write := func(p, s string) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(filepath.Join(x, "2026/09/27/rollout-a.jsonl"), "12345")
	write(filepath.Join(x, "2026/09/27/other.jsonl"), "x")
	write(filepath.Join(x, "2026/09/27/rollout-b.txt"), "x")
	write(filepath.Join(c, "-p/s.jsonl"), "abc")
	write(filepath.Join(c, "-p/s.meta.json"), "{}")
	write(filepath.Join(c, "-p/s/subagents/agent-x.jsonl"), "abcd")
	write(filepath.Join(c, "-p/s/subagents/agent-x.meta.json"), "{}")
	write(filepath.Join(c, "-p/s/tool-results/t.jsonl"), "z")
	got := ListCodexFiles(x)
	if len(got) != 1 || got[0].Path != filepath.Join(x, "2026/09/27/rollout-a.jsonl") || got[0].Size != 5 {
		t.Fatal(got)
	}
	got = ListClaudeFiles(c)
	sort.Slice(got, func(i, j int) bool { return got[i].Path < got[j].Path })
	want := []File{{filepath.Join(c, "-p/s.jsonl"), 3}, {filepath.Join(c, "-p/s/subagents/agent-x.jsonl"), 4}}
	sort.Slice(want, func(i, j int) bool { return want[i].Path < want[j].Path })
	if !reflect.DeepEqual(got, want) {
		t.Fatal(got, want)
	}
	if len(ListCodexFiles(filepath.Join(root, "nope"))) != 0 {
		t.Fatal("missing not empty")
	}
}
