package transcript

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestSeenKeysFrozenHashReplayCheckpointAndBound(t *testing.T) {
	if got := EncodeSeenHash(SeenKeyHash("")); got != "99aa06d3014798d86001c324468d497f" {
		t.Fatal(got)
	}
	frozen := LoadSeenKeys("testdata/fixtures/usage/usage_tailer_seen.json", 100000)
	if frozen.Len() != 4 || !frozen.Contains("msg_01E4yhe7M5khxwmKQS61XomJ:req_011Cc8ZRRT49B3TGoQ17x1HR") {
		t.Fatal(frozen.Len())
	}
	path := filepath.Join(t.TempDir(), "seen.json")
	seen := LoadSeenKeys(path, 2)
	if !seen.Insert("a:b") || seen.Insert("a:b") {
		t.Fatal("dedup")
	}
	seen.Insert("c:d")
	if err := seen.AppendPending(100); err != nil {
		t.Fatal(err)
	}
	seen.Insert("e:f")
	if seen.Len() != 2 || seen.Contains("a:b") {
		t.Fatal("FIFO")
	}
	checkpoint := seen.Checkpoint()
	restored := LoadSeenKeys(filepath.Join(t.TempDir(), "empty.json"), 2)
	if err := restored.RestoreCheckpoint(checkpoint); err != nil || !restored.Contains("e:f") {
		t.Fatal(err)
	}
	if err := seen.Save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	var values []string
	if json.Unmarshal(raw, &values) != nil || len(values) != 2 || len(values[0]) != 32 {
		t.Fatal(string(raw))
	}
	large := LoadSeenKeys(filepath.Join(t.TempDir(), "large.json"), 100000)
	for i := 0; i < 120000; i++ {
		large.Insert(fmt.Sprintf("msg_%06d:request", i))
		if i%1000 == 999 {
			if err := large.AppendPending(10000000); err != nil {
				t.Fatal(err)
			}
		}
	}
	if large.Len() < 100000 || large.Len() > 106250 || large.ApproxHeapBytes() >= 4*1024*1024 {
		t.Fatal(large.Len(), large.ApproxHeapBytes())
	}
}
func TestResponseFolderFinalCountsAndPositiveCorrections(t *testing.T) {
	seen := LoadSeenKeys(filepath.Join(t.TempDir(), "seen.json"), 100)
	folder := NewResponseFolder(2)
	var held *HeldResponse
	out := []ClaudeLine{}
	first := ClaudeLine{Usage: ParsedUsage{Model: "claude", Output: 5}, DedupKey: stringValue("m:r"), Timestamp: stringValue("first")}
	folder.Push(&held, first, 42, seen, &out)
	if held == nil || held.StartOffset != 42 || len(out) != 0 {
		t.Fatal(held, out)
	}
	final := first
	final.Usage.Output = 100
	final.Complete = true
	folder.Push(&held, final, 99, seen, &out)
	if held != nil || len(out) != 1 || out[0].Usage.Output != 100 {
		t.Fatal(held, out)
	}
	final.Usage.Output = 150
	final.Timestamp = stringValue("later")
	folder.Push(&held, final, 120, seen, &out)
	if len(out) != 2 || out[1].Usage.Output != 50 || *out[1].Timestamp != "first" {
		t.Fatal(out)
	}
	folder.Push(&held, first, 150, seen, &out)
	if len(out) != 2 {
		t.Fatal("regressed correction")
	}
}
