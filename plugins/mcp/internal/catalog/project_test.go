package catalog

import (
	"encoding/json"
	"testing"
)

func TestProjectPreservesToolOrderOptionalFieldsAndRawValues(t *testing.T) {
	raw := json.RawMessage(`{"tools":[
		{"name":"clock_read","title":"","description":"Read a fixture clock","inputSchema":{"type":"object","properties":{"number":{"const":9007199254740993}}},"annotations":{"readOnlyHint":true}},
		{"NAME":"invalid"},"invalid",null,{"name":42},
		{"name":"","title":true,"description":null,"inputSchema":null,"annotations":["unexpected"]},
		{"name":"clock_read","description":42,"InputSchema":{"wrongCase":true}}
	]}`)
	rows, err := Project(raw)
	if err != nil {
		t.Fatal(err)
	}
	actual, err := json.Marshal(rows)
	if err != nil {
		t.Fatal(err)
	}
	want := `[{"name":"clock_read","title":"","description":"Read a fixture clock","input_schema":{"type":"object","properties":{"number":{"const":9007199254740993}}},"annotations":{"readOnlyHint":true}},{"name":"","title":null,"description":null,"input_schema":null,"annotations":["unexpected"]},{"name":"clock_read","title":null,"description":null,"input_schema":{},"annotations":{}}]`
	if string(actual) != want {
		t.Fatalf("catalog\n got %s\nwant %s", actual, want)
	}
}

func TestProjectRejectsMalformedCatalogEnvelopes(t *testing.T) {
	for _, input := range []string{`{}`, `{"tools":null}`, `{"tools":{}}`, `{"Tools":[]}`, `[]`, `{"tools":[}`} {
		if _, err := Project(json.RawMessage(input)); err == nil {
			t.Errorf("accepted malformed input %s", input)
		}
	}
	rows, err := Project(json.RawMessage(`{"tools":[]}`))
	if err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("empty catalog returned %#v, %v", rows, err)
	}
}
