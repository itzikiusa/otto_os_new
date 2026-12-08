package improve

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func writeEvidence(t *testing.T, path, body string) {
	t.Helper()
	if e := os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
}
func readEvidence(t *testing.T, path string, prev evidenceCheckpoint) (string, evidenceCheckpoint) {
	t.Helper()
	body, next, e := readEvidenceDelta(path, prev)
	if e != nil {
		t.Fatal(e)
	}
	return body, next
}
func TestSourceEvidenceCursorsSkipConsumedRetryIncompleteAndReplacement(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	writeEvidence(t, p, "first\npartial")
	first, c := readEvidence(t, p, evidenceCheckpoint{})
	if first != "first\n" {
		t.Fatal(first)
	}
	if delta, _ := readEvidence(t, p, c); delta != "" {
		t.Fatal(delta)
	}
	writeEvidence(t, p, "first\npartial done\n")
	delta, next := readEvidence(t, p, c)
	if delta != "partial done\n" {
		t.Fatal(delta)
	}
	writeEvidence(t, p, "other\nreplaced all\n")
	if body, _ := readEvidence(t, p, next); body != "other\nreplaced all\n" {
		t.Fatal(body)
	}
}
func TestSourceEvidenceReplacementWithIdenticalEOFAnchorReread(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p := filepath.Join(dir, "s.jsonl")
	footer := strings.Repeat("footer\n", 100)
	writeEvidence(t, p, "old correction\n"+footer)
	_, c := readEvidence(t, p, evidenceCheckpoint{})
	other := filepath.Join(dir, "replacement")
	writeEvidence(t, other, "new correction\n"+footer)
	if e := os.Rename(other, p); e != nil {
		t.Fatal(e)
	}
	body, _ := readEvidence(t, p, c)
	if !strings.HasPrefix(body, "new correction") {
		t.Fatal(body)
	}
}
func TestSourceEvidenceLargeSourcesReadRecentCompleteTail(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s.jsonl")
	writeEvidence(t, p, strings.Repeat("old\n", int(evidenceMaxRead))+"\nlatest correction\n")
	body, c := readEvidence(t, p, evidenceCheckpoint{})
	if !strings.HasSuffix(body, "latest correction\n") || len(body) > int(evidenceMaxRead) {
		t.Fatal(len(body))
	}
	if again, _ := readEvidence(t, p, c); again != "" {
		t.Fatal(again)
	}
}
func TestEvidenceSameLengthRewriteAndNoCompleteTailPreserveCursorRules(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s")
	footer := strings.Repeat("z", 300) + "\n"
	writeEvidence(t, p, "old\n"+footer)
	_, c := readEvidence(t, p, evidenceCheckpoint{})
	info, e := os.Stat(p)
	if e != nil {
		t.Fatal(e)
	}
	writeEvidence(t, p, "new\n"+footer)
	at := info.ModTime().Add(time.Second)
	if e := os.Chtimes(p, at, at); e != nil {
		t.Fatal(e)
	}
	body, next := readEvidence(t, p, c)
	if !strings.HasPrefix(body, "new\n") {
		t.Fatal("same-size changed mtime not reset")
	}
	c = next
	c.TrailID = new(string)
	*c.TrailID = "trail"
	c.Skills = []string{"correctness-review"}
	writeEvidence(t, p, strings.Repeat("x", int(evidenceMaxRead)+30))
	body, next = readEvidence(t, p, c)
	if body != "" || next.Offset != 0 || next.TrailID == nil || *next.TrailID != "trail" || len(next.Skills) != 1 {
		t.Fatalf("%q %+v", body, next)
	}
	next.Skills[0] = "mutated"
	if c.Skills[0] != "correctness-review" {
		t.Fatal("checkpoint aliases skills")
	}
}
func TestEvidenceUsesSourceLossyUTF8AndEmptyAnchor(t *testing.T) {
	t.Parallel()
	p := filepath.Join(t.TempDir(), "s")
	if e := os.WriteFile(p, []byte{0xff, 0xfe, 0xe2, 0x82, '\n'}, 0600); e != nil {
		t.Fatal(e)
	}
	body, c := readEvidence(t, p, evidenceCheckpoint{})
	if body != "���\n" || c.Offset != 5 || len(c.Anchor) != 64 {
		t.Fatalf("%q %+v", body, c)
	}
	writeEvidence(t, p, "")
	body, c = readEvidence(t, p, c)
	if body != "" || c.Offset != 0 || c.Anchor != "e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855" {
		t.Fatalf("%q %+v", body, c)
	}
}
