//go:build darwin || linux

package journal

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const fixtureID = "875ad388-9512-49e8-a61a-c5365a5824dc"

func fixture(t *testing.T, body string) (Input, string) {
	t.Helper()
	root := t.TempDir()
	idPath := filepath.Join(root, fixtureID)
	if err := os.Mkdir(idPath, 0700); err != nil {
		t.Fatal(err)
	}
	journal := filepath.Join(idPath, "events.jsonl")
	if err := os.WriteFile(journal, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(journal)
	if err != nil {
		t.Fatal(err)
	}
	return Input{Root: root, Archive: fixtureID, Expected: scanIdentity(info)}, journal
}

func terminal(seq uint64, data string) string {
	return fmt.Sprintf(`{"seq":%d,"created_at":"fixture","capture_epoch":2,"payload":{"type":"terminal","data_base64":"%s"}}`+"\n", seq, data)
}

func TestSparseIndexPreservesUnknownRowsAndStopsOnInvalidSyntax(t *testing.T) {
	var journal strings.Builder
	var offsets []Record
	for seq := uint64(1); seq <= 129; seq++ {
		if (seq-1)%128 == 0 {
			offsets = append(offsets, Record{Sequence: seq, Offset: uint64(journal.Len())})
		}
		journal.WriteString(terminal(seq, "YWJj"))
	}
	unknownStart := uint64(journal.Len())
	unknown := terminal(130, `\u000a`)
	journal.WriteString(unknown)
	badStart := uint64(journal.Len())
	bad := "{malformed}\n"
	journal.WriteString(bad)
	extent := uint64(journal.Len())
	journal.WriteString(terminal(132, "c3VmZml4"))
	input, _ := fixture(t, journal.String())
	got, err := Scan(input)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Offsets, offsets) || got.Rows != 131 ||
		got.Extent != extent || !got.SuspectBreak || got.FileBytes != uint64(journal.Len()) {
		t.Fatalf("journal index: %+v", got)
	}
	wantOther := []Record{
		{Sequence: 130, Offset: unknownStart, Length: uint64(len(unknown))},
		{Sequence: 131, Offset: badStart, Length: uint64(len(bad))},
	}
	if !reflect.DeepEqual(got.Other, wantOther) {
		t.Fatalf("unrecognized rows: got %+v, want %+v", got.Other, wantOther)
	}
}

func TestScanRejectsChangedIdentityAndLinks(t *testing.T) {
	input, path := fixture(t, terminal(1, "YWJj"))
	changed := input
	changed.Expected.ChangedNano++
	if _, err := Scan(changed); err == nil {
		t.Fatal("accepted changed identity")
	}
	linkTarget := path + ".moved"
	if err := os.Rename(path, linkTarget); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(linkTarget, path); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	input.Expected = scanIdentity(info)
	if _, err := Scan(input); err == nil {
		t.Fatal("accepted symlink journal")
	}
	input.Archive = "../" + fixtureID
	if _, err := Scan(input); err == nil {
		t.Fatal("accepted archive traversal")
	}
}

func TestScanRetainsOnlyNewlineTerminatedRows(t *testing.T) {
	first := terminal(1, "YWJj")
	input, _ := fixture(t, first+strings.TrimSuffix(terminal(2, "ZA=="), "\n"))
	got, err := Scan(input)
	if err != nil {
		t.Fatal(err)
	}
	if got.Rows != 1 || got.Extent != uint64(len(first)) || got.SuspectBreak || len(got.Other) != 0 {
		t.Fatalf("partial tail: %+v", got)
	}
}
