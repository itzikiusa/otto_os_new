package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestUsageCursorJournalFloorReplayCompactionAndCheckpoints(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cursor.json")
	s := LoadCursorStore(path)
	if s.Len() != 0 || s.Contains("a") {
		t.Fatal(s.Len())
	}
	s.Set("a", 20)
	s.Set("b", 0)
	if err := s.Persist(10, func(_ string, off uint64) uint64 {
		if off > 10 {
			return 10
		}
		return off
	}); err != nil {
		t.Fatal(err)
	}
	restored := LoadCursorStore(path)
	if *restored.Get("a") != 10 || !restored.Contains("b") || s.IsDirty() {
		t.Fatal(restored.offsets)
	}
	file, _ := os.OpenFile(path+".log", os.O_APPEND|os.O_WRONLY, 0600)
	file.WriteString("a\t+15\ninvalid\nlast\t999")
	file.Close()
	restored = LoadCursorStore(path)
	if *restored.Get("a") != 15 || restored.Contains("last") {
		t.Fatal(restored.offsets)
	}
	checkpoint := s.Checkpoint()
	restored.RestoreCheckpoint(checkpoint)
	if *restored.Get("a") != 20 {
		t.Fatal(restored.offsets)
	}
	s.MarkDirty("a")
	if err := s.Persist(1, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path + ".log"); !os.IsNotExist(err) {
		t.Fatal("log not compacted")
	}
	if s.SetIfChanged("a", 20) {
		t.Fatal("unchanged")
	}
	if s.Retain(func(key string) bool { return key != "b" }) != 1 || !s.IsDirty() {
		t.Fatal("retain")
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
}
func TestResponseFolderSourceJournalSerializationRetainsCorrections(t *testing.T) {
	folder := NewResponseFolder(2)
	folder.Remember("key", ClaudeLine{Usage: ParsedUsage{Model: "m", Input: 10}, Timestamp: stringValue("first")})
	raw, err := json.Marshal(folder)
	if err != nil {
		t.Fatal(err)
	}
	v := ParseLine(string(raw))
	if at(v, "cap") == nil || at(v, "recent") == nil || at(v, "order") == nil {
		t.Fatal(string(raw))
	}
	var restored ResponseFolder
	if err = json.Unmarshal(raw, &restored); err != nil {
		t.Fatal(err)
	}
	seen := LoadSeenKeys(filepath.Join(t.TempDir(), "seen.json"), 2)
	seen.Insert("key")
	var held *HeldResponse
	out := []ClaudeLine{}
	restored.Push(&held, ClaudeLine{Usage: ParsedUsage{Input: 15}, DedupKey: stringValue("key")}, 1, seen, &out)
	if len(out) != 1 || out[0].Usage.Input != 5 || *out[0].Timestamp != "first" {
		t.Fatal(out)
	}
}
