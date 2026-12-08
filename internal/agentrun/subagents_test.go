package agentrun

import (
	"os"
	"otto/internal/chronotime"
	"otto/internal/transcript"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSourceSubagentsUseParentCompletionAndCacheChangedSidecars(t *testing.T) {
	project := t.TempDir()
	dir := filepath.Join(project, "sid", "subagents")
	if e := os.MkdirAll(dir, 0700); e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(dir, "agent-a.meta.json")
	if e := os.WriteFile(path, []byte(`{"description":" Sweep a "}`), 0600); e != nil {
		t.Fatal(e)
	}
	scan := transcript.ClaudeScan{Pending: []transcript.PendingTask{{ID: "b", Description: "launched b", Kind: transcript.TaskAgent}}, Notified: map[string]string{"a": "completed", "failed": "failed"}, NotifiedAt: map[string]chronotime.Time{}}
	var cache SubagentMetaCache
	got := SubagentsCached(project, "sid", &scan, &cache)
	if len(got) != 3 || got[0].ID != "a" || got[0].Description != "Sweep a" || got[0].Status != SubagentDone || got[0].StartedAt == nil {
		t.Fatal(got)
	}
	if got[1].ID != "b" || got[1].Status != SubagentRunning || got[1].Description != "launched b" || got[2].Status != SubagentFailed {
		t.Fatal(got)
	}
	if fresh := SubagentsCached(project, "sid", &scan, &SubagentMetaCache{}); !reflect.DeepEqual(fresh, got) {
		t.Fatal("cache mismatch")
	}
	if e := os.WriteFile(path, []byte(`{"description":"Changed"}`), 0600); e != nil {
		t.Fatal(e)
	}
	now := time.Now().Add(time.Second)
	os.Chtimes(path, now, now)
	if got := SubagentsCached(project, "sid", &scan, &cache); got[0].Description != "Changed" {
		t.Fatal(got)
	}
	if e := os.Remove(path); e != nil {
		t.Fatal(e)
	}
	SubagentsCached(project, "sid", &scan, &cache)
	if len(cache.files) != 0 {
		t.Fatal("removed sidecar retained")
	}
	if e := os.WriteFile(filepath.Join(dir, "agent-ignored!.meta.json"), []byte(`{"description":"bad"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(`{"description":"`+strings.Repeat("界", 100)+`"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if got := SubagentsCached(project, "sid", &scan, &cache); len([]rune(got[0].Description)) != 80 {
		t.Fatal(got)
	}
}
