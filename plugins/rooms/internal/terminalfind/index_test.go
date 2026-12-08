package terminalfind

import (
	"reflect"
	"strings"
	"testing"
)

func TestSearchPreservesRoomTerminalRows(t *testing.T) {
	data := "\x1b[32mHello\x1b[0m\r\n" +
		"\x1b]0;hidden marker\x07hello 世界\n" +
		"\x1b]alsohidden\x1b\\hello\n" +
		"\x1bΩHELLO"
	index, err := New([]byte(data))
	if err != nil {
		t.Fatal(err)
	}
	matches, err := index.Search("hELLo")
	want := []Match{{0, "Hello\r\n"}, {1, "hello 世界\n"}, {2, "hello\n"}, {3, "HELLO"}}
	if err != nil || !reflect.DeepEqual(matches, want) {
		t.Fatalf("Search() = %#v, %v, want %#v", matches, err, want)
	}
	for _, q := range []string{"hidden", "alsohidden", "Ω"} {
		got, err := index.Search(q)
		if len(got) != 0 || (err != nil) != (q == "Ω") {
			t.Fatalf("search %q returned %#v, %v", q, got, err)
		}
	}
}

func TestSearchRetainsLatest200InSequence(t *testing.T) {
	index, err := New([]byte(strings.Repeat("match\n", 425)))
	if err != nil {
		t.Fatal(err)
	}
	matches, err := index.Search("MATCH")
	if err != nil || len(matches) != 200 || index.LineCount() != 425 {
		t.Fatalf("index lines = %d, matches = %d, error = %v", index.LineCount(), len(matches), err)
	}
	for i, match := range matches {
		if match.Line != i+225 || match.Text != "match\n" {
			t.Fatalf("unexpected match at %d: %#v", i, match)
		}
	}
}

func TestIndexRejectsUnrepresentableSnapshots(t *testing.T) {
	for _, data := range [][]byte{nil, {0xff}, []byte(strings.Repeat("\n", MaxLines+1)),
		[]byte(strings.Repeat("x", MaxBytes+1))} {
		if _, err := New(data); err == nil {
			t.Fatalf("accepted an invalid %d-byte snapshot", len(data))
		}
	}
}
