package mcp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/mcp/valuejson"
)

func TestInstalledCatalogProjectionChecksOrderedMetadataAndPrivacy(t *testing.T) {
	raw, err := valuejson.DecodeOrdered([]byte(`[
		{"name":"fixture","description":"Read <fixture>","annotations":null,"env":{"REFERENCE":"fixture-omit"}},
		{"name":9},
		{"name":"fixture","title":"Second","inputSchema":null,"extra":"fixture-omit"}
	]`))
	if err != nil {
		t.Fatal(err)
	}
	const matches = `[
		{"name":"fixture","title":null,"description":"Read \u003cfixture\u003e","input_schema":{},"annotations":null},
		{"name":"fixture","title":"Second","description":null,"input_schema":null,"annotations":{}}
	]`
	for _, test := range []struct {
		name   string
		output string
		ok     bool
	}{
		{"exact", matches, true},
		{"null versus absent", strings.Replace(matches, `"input_schema":null`, `"input_schema":{}`, 1), false},
		{"changed title", strings.Replace(matches, `"Second"`, `"Changed"`, 1), false},
		{"extra row", strings.Replace(matches, "]", `,{"name":"extra"}]`, 1), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, ok := projectProviderCatalog(context.Background(), raw.([]any), func(_ context.Context, payload []byte) ([]byte, bool) {
				var sent struct {
					Tools []map[string]json.RawMessage `json:"tools"`
				}
				if err := json.Unmarshal(payload, &sent); err != nil || len(sent.Tools) != 2 ||
					len(sent.Tools[0]) != 3 || len(sent.Tools[1]) != 3 ||
					strings.Contains(string(payload), "fixture-omit") {
					t.Fatal("worker input carries private or unrelated provider fields")
				}
				return []byte(test.output), true
			})
			if ok != test.ok {
				t.Fatal("validated provider projection outcome differs")
			}
			if ok && (len(got) != 2 || got[0].Annotations != nil || got[1].InputSchema != nil ||
				got[1].Title == nil || *got[1].Title != "Second") {
				t.Fatal("projection changed catalog order or exact nulls")
			}
		})
	}
}
