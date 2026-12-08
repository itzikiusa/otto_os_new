package transcript

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTailerCarriesPartialsAndRestartsOnShrink(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	tail := NewTailer(path)
	d, err := tail.Poll()
	if err != nil || len(d.Records) != 0 {
		t.Fatal(d, err)
	}
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	file.WriteString("{\"type\":\"a\"}\n{\"type\":\"b\"")
	d, err = tail.Poll()
	if err != nil || len(d.Records) != 1 || string(tail.PartialLine) != "{\"type\":\"b\"" {
		t.Fatal(d, err, tail)
	}
	d, err = tail.Poll()
	if err != nil || len(d.Records) != 0 {
		t.Fatal(d, err)
	}
	file.WriteString("}\n{\"type\":\"c\"}\n")
	d, err = tail.Poll()
	if err != nil || len(d.Records) != 2 || len(tail.PartialLine) != 0 || tail.Offset != CurrentLen(path) {
		t.Fatal(d, err, tail)
	}
	os.WriteFile(path, []byte("{\"type\":\"z\"}\n"), 0600)
	d, err = tail.Poll()
	if err != nil || !d.Restarted || len(d.Records) != 1 {
		t.Fatal(d, err)
	}
}
func TestTailerBudgetsDoNotAdvanceCursorAndPrefixDefersAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	os.WriteFile(path, []byte("{}\n{}\n"), 0600)
	tail := NewTailer(path)
	if _, err := tail.PollLimited(3, 10); err == nil || err.Error() != "transcript tail byte budget" || tail.Offset != 0 {
		t.Fatal(err, tail)
	}
	if _, err := tail.PollLimited(10, 1); err == nil || err.Error() != "transcript tail record budget" || tail.Offset != 0 {
		t.Fatal(err, tail)
	}
	d, err := tail.PollUpTo(3, 10)
	if err != nil || len(d.Records) != 1 || tail.Offset != 3 {
		t.Fatal(d, err, tail)
	}
	d, err = tail.PollUpTo(6, 10)
	if err != nil || len(d.Records) != 1 || tail.Offset != 6 {
		t.Fatal(d, err, tail)
	}
}
