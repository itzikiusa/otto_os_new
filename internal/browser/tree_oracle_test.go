package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	html "otto/internal/htmlsyntax"
	"reflect"
	"testing"
)

// This tree-only gate tests all extraction fields for all frozen rows, and
// allocation-order serialization for the universal selector controls. It does
// not claim CSS grammar/errors or matching is implemented.
func TestGoTreeActualSourceExtractionOracle(t *testing.T) {
	for _, set := range []struct {
		input, output string
		count         int
	}{
		{"extract-input.jsonl", "extract-output.jsonl", 20},
		{"extract-extra-input.jsonl", "extract-extra-output.jsonl", 85},
		{"css-diagnostic-input.jsonl", "css-diagnostic-output.jsonl", 56},
	} {
		read := func(path string, visit func([]byte)) {
			f, e := os.Open("testdata/" + path)
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			s := bufio.NewScanner(f)
			s.Buffer(nil, 10<<20)
			for s.Scan() {
				visit(s.Bytes())
			}
			if e = s.Err(); e != nil {
				t.Fatal(e)
			}
		}
		inputs := map[string]extractionInput{}
		read(set.input, func(raw []byte) {
			var v extractionInput
			if e := json.Unmarshal(raw, &v); e != nil {
				t.Fatal(e)
			}
			inputs[v.ID] = v
		})
		count := 0
		read(set.output, func(raw []byte) {
			var want extractionOutput
			if e := json.Unmarshal(raw, &want); e != nil {
				t.Fatal(e)
			}
			input, ok := inputs[want.ID]
			if !ok {
				t.Fatal(want.ID)
			}
			count++
			t.Run(want.ID, func(t *testing.T) {
				for _, p := range []struct{ name, got, want string }{
					{"title", treeExtractTitle(input.HTML), want.Title},
					{"readability", treeReadability(input.HTML), want.Readability},
					{"markdown", treeHTMLToMarkdown(treeReadability(input.HTML)), want.Markdown},
					{"direct_markdown", treeHTMLToMarkdown(input.HTML), want.DirectMarkdown},
				} {
					if p.got != p.want {
						t.Errorf("%s got=%q want=%q", p.name, difference(p.got, p.want), difference(p.want, p.got))
					}
				}
				if input.Selector != "*" {
					return
				}
				doc, e := html.ParseDocument(context.Background(), input.HTML)
				if e != nil {
					t.Fatal(e)
				}
				got := []MatchedNode{}
				total := 0
				for _, n := range doc.Created {
					if len(got) >= QueryMaxMatches || total >= QueryTotalBytes {
						break
					}
					if n.Type != html.ElementNode || n.Parent == nil {
						continue
					}
					outer := treeBoundedOuter(n, QueryOuterHTMLBytes)
					text := treeBoundedNodeText(n, QueryTotalBytes-total)
					total += len(outer) + len(text)
					got = append(got, MatchedNode{"*", outer, text})
				}
				if !reflect.DeepEqual(got, want.Matches) {
					t.Errorf("universal allocation-order serialization differs: got %d want %d", len(got), len(want.Matches))
				}
			})
		})
		if count != set.count {
			t.Fatal(count, set.count)
		}
	}
}
