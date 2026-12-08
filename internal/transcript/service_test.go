package transcript

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPublicFolderFileLimitsAndCheapPeek(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "s1.jsonl")
	raw := []byte("{\"type\":\"user\",\"uuid\":\"u\",\"timestamp\":\"2026-01-01T00:00:00Z\",\"sessionId\":\"s1\",\"cwd\":\"/repo\",\"message\":{\"role\":\"user\",\"content\":\"hello there\"}}\n{\"type\":\"ai-title\",\"aiTitle\":\"Hello\"}\n")
	os.WriteFile(path, raw, 0600)
	fold, err := FoldFile(ProviderClaude, path, FoldOpts{})
	if err != nil {
		t.Fatal(err)
	}
	limited, err := FoldFileLimited(ProviderClaude, path, FoldOpts{}, DefaultFoldReadLimits())
	if err != nil || !reflect.DeepEqual(fold, limited) {
		t.Fatal(err, limited)
	}
	for _, limits := range []FoldReadLimits{{InputBytes: 1, RecordBytes: 1000, ChargeBytes: 10000}, {InputBytes: 1000, RecordBytes: 1, ChargeBytes: 10000}, {InputBytes: 1000, RecordBytes: 1000, ChargeBytes: 1}} {
		if _, err := FoldFileLimited(ProviderClaude, path, FoldOpts{}, limits); err == nil || !strings.HasPrefix(err.Error(), "transcript resource limit exceeded;") {
			t.Fatal(err)
		}
	}
	peek, err := PeekFile(ProviderClaude, path)
	if err != nil || peek.ProviderSessionID == nil || *peek.ProviderSessionID != "s1" || *peek.CWD != "/repo" || *peek.Title != "Hello" || *peek.FirstPrompt != "hello there" || *peek.Turns != 1 {
		t.Fatal(peek, err)
	}
	folder := NewFolder(ProviderClaude, FoldOpts{})
	folder.SeedBytes(raw)
	if !reflect.DeepEqual(folder.Snapshot(), fold) {
		t.Fatal("seed")
	}
	codex := filepath.Join(dir, "rollout-2026-06-18T08-53-25-019ed94a-994a-7010-b01f-9b840c5b7068.jsonl")
	if id := SessionIDFromName(ProviderCodex, codex); id == nil || *id != "019ed94a-994a-7010-b01f-9b840c5b7068" {
		t.Fatal(id)
	}
}
