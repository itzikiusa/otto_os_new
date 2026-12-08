package vault

import (
	"encoding/json"
	"os"
	"reflect"
	"testing"
)

func TestActualSourceGraphOracle(t *testing.T) {
	var inputs []struct {
		Name    string
		Notes   [][]json.RawMessage
		Edges   [][3]string
		Tags    [][2]string
		Ghosts  [][2]string
		Options GraphOpts
	}
	raw, e := os.ReadFile("testdata/graph-inputs.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &inputs); e != nil {
		t.Fatal(e)
	}
	var source []struct {
		Name  string
		Graph json.RawMessage
		Error string
	}
	raw, e = os.ReadFile("testdata/graph-source.json")
	if e != nil {
		t.Fatal(e)
	}
	if e = json.Unmarshal(raw, &source); e != nil {
		t.Fatal(e)
	}
	if len(inputs) != len(source) {
		t.Fatal("oracle count", len(inputs), len(source))
	}
	for i, c := range inputs {
		t.Run(c.Name, func(t *testing.T) {
			if c.Name != source[i].Name {
				t.Fatal("oracle order")
			}
			notes := []NoteSummary{}
			for _, tuple := range c.Notes {
				if len(tuple) != 4 {
					t.Fatal("note tuple")
				}
				var row NoteSummary
				for j, dst := range []any{&row.Path, &row.Title, &row.OKFType, &row.Reserved} {
					if e := json.Unmarshal(tuple[j], dst); e != nil {
						t.Fatal(e)
					}
				}
				notes = append(notes, row)
			}
			edges := []EdgeRow{}
			for _, x := range c.Edges {
				edges = append(edges, EdgeRow{x[0], x[1], x[2]})
			}
			tags := []NoteTag{}
			for _, x := range c.Tags {
				tags = append(tags, NoteTag{x[0], x[1]})
			}
			ghosts := []LinkPair{}
			for _, x := range c.Ghosts {
				ghosts = append(ghosts, LinkPair{x[0], x[1]})
			}
			got, err := assembleGraph(notes, edges, tags, ghosts, c.Options)
			if source[i].Error != "" {
				if err == nil || err.Error() != source[i].Error {
					t.Fatalf("actual=%v source=%s", err, source[i].Error)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			b, err := json.Marshal(got)
			if err != nil {
				t.Fatal(err)
			}
			var actual, want any
			if err = json.Unmarshal(b, &actual); err != nil {
				t.Fatal(err)
			}
			if err = json.Unmarshal(source[i].Graph, &want); err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(actual, want) {
				t.Fatalf("actual=%s source=%s", b, source[i].Graph)
			}
		})
	}
}
