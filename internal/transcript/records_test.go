package transcript

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestRecordsPreserveCompleteIndicesAndSourceNumbers(t *testing.T) {
	raw := []byte("{\"type\":\"a\"}\r\n\n  \nnot json\n{\"n\":18446744073709551616}\n{\"partial\":")
	records := ParseRecords(raw)
	if len(records) != 3 || records[1].(map[string]any)["type"] != UnparseableType {
		t.Fatal(records)
	}
	if records[2].(map[string]any)["n"] != json.Number("1.8446744073709552e+19") {
		t.Fatal(records[2])
	}
	var seen []any
	if n := ForEachRecord(raw, func(v any) { seen = append(seen, v) }); n != 3 || !reflect.DeepEqual(seen, records) {
		t.Fatal(n, seen)
	}
	if len(ParseRecords([]byte(`{"type":"partial"}`))) != 0 {
		t.Fatal("partial line parsed")
	}
	if got := ParseRecords([]byte("{\"s\":\"\xff\"}\n"))[0].(map[string]any)["s"]; got != "�" {
		t.Fatal(got)
	}
	if ParseLine(`{"s":"\ud800"}`).(map[string]any)["type"] != UnparseableType {
		t.Fatal("invalid unicode accepted")
	}
}
func TestReadHeadTailPreservesSourceSeams(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	var s strings.Builder
	for i := 0; i < 200; i++ {
		s.WriteString(`{"type":"r","pad":"` + strings.Repeat("x", 50) + `"}` + "\n")
	}
	if err := os.WriteFile(path, []byte(s.String()), 0600); err != nil {
		t.Fatal(err)
	}
	head, tail, err := ReadHeadTail(path, 300, 300)
	if err != nil || len(head) == 0 || len(head) >= 10 || len(tail) == 0 {
		t.Fatal(len(head), len(tail), err)
	}
	if err := os.WriteFile(path, []byte("{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	head, tail, err = ReadHeadTail(path, 300, 300)
	if err != nil || len(head) != 1 || len(tail) != 0 {
		t.Fatal(head, tail, err)
	}
}
