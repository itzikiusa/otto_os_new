package workflows

import (
	"os"
	"otto/internal/agentrun"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkflowStepProbeUsesCapturedDefaultRootAndSharedTail(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	alias := filepath.Join(t.TempDir(), "alias")
	if e := os.Symlink(cwd, alias); e != nil {
		t.Fatal(e)
	}
	p := newAgentStepProbe("owned", alias, "sid", home)
	want := filepath.Join(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(cwd))
	if p.project != want || p.main != filepath.Join(want, "sid.jsonl") {
		t.Fatal(p.project, p.main, want)
	}
	if got := p.poll(); got != nil {
		t.Fatal("missing transcript", got)
	}
	subdir := filepath.Join(want, "sid", "subagents")
	if e := os.MkdirAll(subdir, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(p.main, []byte("{\"toolUseResult\":{\"status\":\"async_launched\",\"agentId\":\"child\",\"description\":\"launched\"}}\n"), 0600); e != nil {
		t.Fatal(e)
	}
	meta := filepath.Join(subdir, "agent-child.meta.json")
	if e := os.WriteFile(meta, []byte(`{"description":"first"}`), 0600); e != nil {
		t.Fatal(e)
	}
	snap := p.poll()
	if snap == nil || len(snap.Subagents) != 1 || snap.Subagents[0].Description != "first" || snap.Progress == nil {
		t.Fatal(snap)
	}
	if snap.Subagents[0].Status != agentrun.SubagentRunning {
		t.Fatal(snap.Subagents)
	}
	if e := os.WriteFile(meta, []byte(`{"description":"changed"}`), 0600); e != nil {
		t.Fatal(e)
	}
	stamp := time.Now().Add(time.Second)
	if e := os.Chtimes(meta, stamp, stamp); e != nil {
		t.Fatal(e)
	}
	if got := p.poll(); got == nil || got.Subagents[0].Description != "changed" {
		t.Fatal(got)
	}
	if e := os.Remove(meta); e != nil {
		t.Fatal(e)
	}
	if got := p.poll(); got == nil || len(got.Subagents) != 1 || got.Subagents[0].Description != "launched" {
		t.Fatal(got)
	}
}
