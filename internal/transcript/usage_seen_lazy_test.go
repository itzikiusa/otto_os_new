package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func seenLazyCheckpoint(offset uint64, keys ...string) any {
	hashes := make([]string, len(keys))
	for i, key := range keys {
		hashes[i] = EncodeSeenHash(SeenKeyHash(key))
	}
	chunks := map[string][]string{}
	if len(hashes) > 0 {
		chunks["0"] = hashes
	}
	return map[string]any{"offset": offset, "chunks": chunks}
}

// The real tailer advertises a100k dedup limit even in a fresh idle profile.
// Its empty/sparse memory must depend on occupancy, not that upper limit.
func TestSeenKeysLazyEmptyAndFirstInsertStaySmall(t *testing.T) {
	for _, capacity := range []int{1, 2, 100, 100000} {
		seen := LoadSeenKeys(filepath.Join(t.TempDir(), "absent.json"), capacity)
		if seen.Len() != 0 || !seen.IsEmpty() || seen.Contains("missing") || seen.HasPending() {
			t.Fatal("new set is not empty")
		}
		if got := seen.ApproxHeapBytes(); got > 4096 {
			t.Fatalf("empty capacity%d allocated%d bytes; limit should not be eagerly reserved", capacity, got)
		}
		if !seen.Insert("first") || !seen.Contains("first") || seen.Insert("first") || seen.Len() != 1 || !seen.HasPending() {
			t.Fatal("first insert/dedup changed")
		}
		if got := seen.ApproxHeapBytes(); got > 4096 {
			t.Fatalf("one-key capacity%d allocated%d bytes", capacity, got)
		}
		if got, want := string(SourceJSON(seen.Checkpoint())), string(SourceJSON(seenLazyCheckpoint(0, "first"))); got != want {
			t.Fatalf("checkpoint got%s want%s", got, want)
		}
	}
}

func TestSeenKeysLazySparseMainAndJournalReplayKeepExactPersistence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen.json")
	encodedB := EncodeSeenHash(SeenKeyHash("b"))
	main, err := json.Marshal([]string{"a", encodedB, "a", "c"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, main, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path+".log", []byte("c\n"+EncodeSeenHash(SeenKeyHash("d"))+"\na\n"), 0600); err != nil {
		t.Fatal(err)
	}
	seen := LoadSeenKeys(path, 100000)
	if seen.Len() != 4 || seen.HasPending() {
		t.Fatal("load changed dedup/pending state")
	}
	for _, key := range []string{"a", "b", "c", "d"} {
		if !seen.Contains(key) || seen.Insert(key) {
			t.Fatalf("loaded key%s lost or treated as new", key)
		}
	}
	if got := seen.ApproxHeapBytes(); got > 16384 {
		t.Fatalf("four replayed keys reserve%d bytes", got)
	}
	if got, want := string(SourceJSON(seen.Checkpoint())), string(SourceJSON(seenLazyCheckpoint(0, "a", "b", "c", "d"))); got != want {
		t.Fatalf("checkpoint got%s want%s", got, want)
	}
	restored := LoadSeenKeys(filepath.Join(t.TempDir(), "restored.json"), 100000)
	if err = restored.RestoreCheckpoint(seen.Checkpoint()); err != nil {
		t.Fatal(err)
	}
	if restored.HasPending() || string(SourceJSON(restored.Checkpoint())) != string(SourceJSON(seen.Checkpoint())) {
		t.Fatal("restore changed checkpoint or manufactured pending journal")
	}
	if got := restored.ApproxHeapBytes(); got > 16384 {
		t.Fatalf("sparse checkpoint reserve%d bytes", got)
	}
	if !seen.Insert("e") {
		t.Fatal("new key rejected")
	}
	if err = seen.AppendPending(100); err != nil {
		t.Fatal(err)
	}
	journal, err := os.ReadFile(path + ".log")
	if err != nil || !strings.HasSuffix(string(journal), EncodeSeenHash(SeenKeyHash("e"))+"\n") || seen.HasPending() {
		t.Fatalf("journal append changed: %q %v", journal, err)
	}
	reload := LoadSeenKeys(path, 100000)
	if got, want := string(SourceJSON(reload.Checkpoint())), string(SourceJSON(seenLazyCheckpoint(0, "a", "b", "c", "d", "e"))); got != want {
		t.Fatalf("reload got%s want%s", got, want)
	}
	if err = seen.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path + ".log"); !os.IsNotExist(err) {
		t.Fatalf("compacted journal retained: %v", err)
	}
	raw, err := os.ReadFile(path)
	var saved []string
	if err != nil || json.Unmarshal(raw, &saved) != nil {
		t.Fatalf("saved array unreadable: %v", err)
	}
	want := []string{}
	for _, key := range []string{"a", "b", "c", "d", "e"} {
		want = append(want, EncodeSeenHash(SeenKeyHash(key)))
	}
	if !reflect.DeepEqual(saved, want) {
		t.Fatalf("save changed hash/FIFO representation: %v want%v", saved, want)
	}
}

// A main file and journal can exceed the cap. Duplicates encountered before
// the final load trim must retain their first position, including an old key
// that a per-entry eviction optimization would otherwise reinsert as new.
func TestSeenKeysLazyOversizedReplayAndCheckpointKeepSourceFIFO(t *testing.T) {
	path := filepath.Join(t.TempDir(), "seen.json")
	raw, err := json.Marshal([]string{"a", "b", "a", "c", "d", "b"})
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path+".log", []byte("e\na\nf\nd\n"), 0600); err != nil {
		t.Fatal(err)
	}
	seen := LoadSeenKeys(path, 3)
	if seen.Len() != 3 || seen.HasPending() || seen.Contains("a") || seen.Contains("b") || seen.Contains("c") {
		t.Fatal("oversized replay did not trim only after dedup")
	}
	for _, key := range []string{"d", "e", "f"} {
		if !seen.Contains(key) {
			t.Fatalf("lost final replay key%s", key)
		}
	}
	if got, want := string(SourceJSON(seen.Checkpoint())), string(SourceJSON(seenLazyCheckpoint(0, "d", "e", "f"))); got != want {
		t.Fatalf("load checkpoint got%s want%s", got, want)
	}
	if seen.Insert("d") || !seen.Insert("g") || seen.Len() != 3 || seen.Contains("d") {
		t.Fatal("FIFO duplicate or first post-load eviction changed")
	}
	checkpoint := seen.Checkpoint()
	if got, want := string(SourceJSON(checkpoint)), string(SourceJSON(seenLazyCheckpoint(1, "e", "f", "g"))); got != want {
		t.Fatalf("advanced checkpoint got%s want%s", got, want)
	}
	restored := LoadSeenKeys(filepath.Join(t.TempDir(), "restore.json"), 3)
	if err = restored.RestoreCheckpoint(checkpoint); err != nil {
		t.Fatal(err)
	}
	if restored.HasPending() || restored.Insert("e") || !restored.Insert("h") || restored.Contains("e") {
		t.Fatal("restored FIFO/dedup changed")
	}
	if got, want := string(SourceJSON(restored.Checkpoint())), string(SourceJSON(seenLazyCheckpoint(2, "f", "g", "h"))); got != want {
		t.Fatalf("second checkpoint got%s want%s", got, want)
	}
	before := string(SourceJSON(restored.Checkpoint()))
	if err = restored.RestoreCheckpoint(map[string]any{"offset": "invalid", "chunks": map[string]any{}}); err == nil || string(SourceJSON(restored.Checkpoint())) != before {
		t.Fatal("invalid checkpoint changed accepted state")
	}
}
