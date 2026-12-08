package graph

import (
	"encoding/json"
	"reflect"
	"testing"
	"unicode"
)

func TestProjectGraph(t *testing.T) {
	input := Input{
		Notes: []Note{
			{Path: "svc/a.md", Title: "A", Type: " Flow "},
			{Path: "b.md", Title: "B", Type: "flow"},
			{Path: "index.md", Title: "Index", Reserved: true},
			{Path: "orphan.md", Title: "Orphan"},
		},
		Edges: []Edge{
			{Source: "svc/a.md", Target: "b.md"},
			{Source: "svc/a.md", Target: "b.md"},
			{Source: "b.md", Target: "svc/a.md"},
			{Source: "b.md", Target: "b.md"},
			{Source: "b.md", Target: "index.md"},
			{Source: "b.md", Target: "unknown.md"},
		},
		Tags: []NoteTag{
			{Path: "svc/a.md", Tag: "ops"},
			{Path: "b.md", Tag: "ops"},
			{Path: "b.md", Tag: "security"},
			{Path: "index.md", Tag: "reserved"},
		},
		Ghosts: []Edge{
			{Source: "b.md", Target: "ÖZ"},
			{Source: "svc/a.md", Target: " öz "},
			{Source: "index.md", Target: "Excluded"},
		},
		Options: Options{Tags: true, Ghosts: true, Orphans: boolPointer(false)},
	}
	got, err := Project(input)
	if err != nil {
		t.Fatal(err)
	}
	want := Payload{
		Paths:  []string{"svc/a.md", "b.md", "ghost:ÖZ", "tag:ops", "tag:security"},
		Titles: []string{"A", "B", "ÖZ", "#ops", "#security"},
		Types:  []uint16{0, 0, 1, 2, 2}, TypeLabels: []string{"Flow", "unresolved", "tag"},
		Services: []uint16{0, 1, 2, 3, 3}, ServiceLabels: []string{"svc", "/", "unresolved", "tags"},
		TagOffsets: []uint32{0, 1, 3, 3, 3, 3}, TagIDs: []uint16{0, 0, 1}, TagLabels: []string{"ops", "security"},
		Flags: []uint16{0, 0, 1, 2, 2},
		Edges: []uint32{0, 1, 0, 1, 1, 0, 1, 2, 0, 2, 0, 3, 1, 3, 1, 4},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("graph mismatch\ngot  %+v\nwant %+v", got, want)
	}
}

func TestEdgeBudgetUsesDegreeAndOriginalNodeIDs(t *testing.T) {
	input := Input{
		Notes: []Note{{Path: "z.md"}, {Path: "a.md"}, {Path: "b.md"}, {Path: "c.md"}, {Path: "leaf.md"}},
		Edges: []Edge{
			{Source: "c.md", Target: "leaf.md"},
			{Source: "a.md", Target: "b.md"},
			{Source: "z.md", Target: "c.md"},
			{Source: "z.md", Target: "a.md"},
			{Source: "b.md", Target: "z.md"},
			{Source: "c.md", Target: "a.md"},
		},
		Options: Options{EdgeBudget: 2, Orphans: boolPointer(false)},
	}
	got, err := Project(input)
	if err != nil {
		t.Fatal(err)
	}
	if !got.Truncated || got.TotalEdges != 6 || !reflect.DeepEqual(got.Paths, []string{"z.md", "a.md", "c.md"}) {
		t.Fatalf("invalid graph after cap: %+v", got)
	}
	remaining := make(map[[2]uint32]int)
	for i := 0; i < len(got.Edges); i += 2 {
		remaining[[2]uint32{got.Edges[i], got.Edges[i+1]}]++
	}
	want := map[[2]uint32]int{{0, 1}: 1, {0, 2}: 1}
	if !reflect.DeepEqual(remaining, want) {
		t.Fatalf("wrong edges retained: got %v want %v", remaining, want)
	}
}

func TestEmptyWirePayloadHasArrays(t *testing.T) {
	got, err := Project(Input{})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"paths":[],"titles":[],"types":[],"type_labels":[],"services":[],"service_labels":[],"tag_off":[0],"tag_ids":[],"tag_labels":[],"flags":[],"edges":[],"truncated":false}`
	if string(body) != want {
		t.Fatalf("graph wire payload = %s, want %s", body, want)
	}
}

func TestRustUnicodeTypeGrouping(t *testing.T) {
	got, err := Project(Input{Notes: []Note{
		{Path: "a.md", Type: " İ "},
		{Path: "b.md", Type: "i\u0307"},
		{Path: "c.md", Type: "ΟΣ"},
		{Path: "d.md", Type: "ος"},
		{Path: "e.md", Type: "ΟΣΑ"},
		{Path: "f.md", Type: "οσα"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.Types, []uint16{0, 0, 1, 1, 2, 2}) || !reflect.DeepEqual(got.TypeLabels, []string{"i\u0307", "ΟΣ", "ΟΣΑ"}) {
		t.Fatalf("wrong type normalization: %+v", got)
	}
}

func TestRustUnicode17Casing(t *testing.T) {
	if unicode.Version != "17.0.0" {
		t.Fatalf("Go uses Unicode %s; verify against the pinned Vault Rust toolchain", unicode.Version)
	}
	for input, want := range map[string]string{
		"A\ufe13Σ":     "a\ufe13ς",
		"A\U0001171eΣ": "a\U0001171eσ",
		"ʕΣ":           "ʕσ",
		"\u1c89Σ":      "\u1c8aς",
		"\U0001df40":   "\U0001df40",
		"\U00016ea0":   "\U00016ebb",
		"ΟΣ’Α":         "οσ’α",
		"ΟΣ’":          "ος’",
	} {
		if got := lower(input); got != want {
			t.Errorf("lower(%q) = %q, want %q", input, got, want)
		}
	}
}

func boolPointer(value bool) *bool { return &value }
