package agentrun

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSourceProgressStampIncludesOnlyTranscriptChildrenAndTasks(t *testing.T) {
	dir := t.TempDir()
	main := filepath.Join(dir, "session.jsonl")
	sub := filepath.Join(dir, "subagents")
	tasks := filepath.Join(dir, "tasks")
	os.MkdirAll(sub, 0700)
	os.MkdirAll(tasks, 0700)
	if ProgressStamp(main, &sub, &tasks) != nil {
		t.Fatal("fabricated missing progress")
	}
	now := time.Now().Add(-time.Hour)
	put := func(p string, at time.Time) {
		t.Helper()
		if e := os.WriteFile(p, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		if e := os.Chtimes(p, at, at); e != nil {
			t.Fatal(e)
		}
	}
	put(main, now)
	put(filepath.Join(sub, "agent-a.jsonl"), now.Add(time.Second))
	put(filepath.Join(tasks, "a.output"), now.Add(2*time.Second))
	put(filepath.Join(tasks, "ignored.txt"), now.Add(3*time.Second))
	if stamp := ProgressStamp(main, &sub, &tasks); stamp == nil || !stamp.Equal(now.Add(2*time.Second)) {
		t.Fatal(stamp)
	}
}
