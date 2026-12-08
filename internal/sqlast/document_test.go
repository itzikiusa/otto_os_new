package sqlast

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestSyntaxDocumentKeepsSourceScopesAndRejectsIncompleteProof(t *testing.T) {
	valid := `{"parser_version":"0.63.0","statements":[{"Query":{}}],"visit":[{"phase":"pre","hook":"statement","id":1,"parent":null,"payload":{"kind":"Query","query":{"body":{"kind":"Select","into":false},"with":null}}},{"phase":"post","hook":"statement","id":1,"parent":null}]}`
	doc, err := DecodeDocument([]byte(valid))
	if err != nil || len(doc.Visit) != 2 || doc.Statements[0].Kind != "Query" {
		t.Fatalf("decode %+v %v", doc, err)
	}
	for _, bad := range []string{
		strings.Replace(valid, `"visit":[`, `"visit":[{"phase":"pre","hook":"unknown","id":9,"parent":null},{"phase":"post","hook":"unknown","id":9,"parent":null},`, 1),
		`{"parser_version":"0.63.0","statements":[{"Query":{}}],"visit":[]}`,
		strings.Replace(valid, `"kind":"Select"`, `"kind":"Query"`, 1),
		strings.Replace(valid, `"kind":"Select"`, `"kind":"SetOperation"`, 1),
		strings.Replace(valid, `"kind":"Select"`, `"kind":"Unknown"`, 1),
		strings.Replace(valid, `"body":{"kind":"Select","into":false}`, `"body":null`, 1),
	} {
		if _, err := DecodeDocument([]byte(bad)); err == nil {
			t.Fatalf("accepted incomplete syntax document: %s", bad)
		}
	}
}
func TestSourceSQLLiteralVariantsKeepExactStrings(t *testing.T) {
	for _, kind := range []string{"SingleQuotedString", "DoubleQuotedString", "EscapedStringLiteral", "NationalStringLiteral", "TripleSingleQuotedString", "TripleDoubleQuotedString"} {
		raw, _ := json.Marshal(map[string]string{kind: "SELECT 1"})
		var value Value
		if err := json.Unmarshal(raw, &value); err != nil {
			t.Fatal(err)
		}
		if text, ok := value.StringLiteral(); !ok || text != "SELECT 1" {
			t.Fatalf("%s => %q %v", kind, text, ok)
		}
	}
	var dollar Value
	if err := json.Unmarshal([]byte(`{"DollarQuotedString":{"value":"SELECT 1","tag":"x"}}`), &dollar); err != nil {
		t.Fatal(err)
	}
	if text, ok := dollar.StringLiteral(); !ok || text != "SELECT 1" {
		t.Fatal(text, ok)
	}
	var other Value
	if err := json.Unmarshal([]byte(`{"SingleQuotedByteStringLiteral":"SELECT 1"}`), &other); err != nil {
		t.Fatal(err)
	}
	if _, ok := other.StringLiteral(); ok {
		t.Fatal("byte string was treated as source SQL-text variant")
	}
}
