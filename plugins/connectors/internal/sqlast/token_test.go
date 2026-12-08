package sqlast

import (
	"encoding/json"
	"testing"
)

func TestTypedTokenPreservesLiteralKindsAndRuneSpans(t *testing.T) {
	raw := []byte(`{"token":{"Word":{"value":"SELECT","quote_style":null,"keyword":"SELECT"}},"span":{"start":{"line":2,"column":3},"end":{"line":2,"column":9}},"display":"SELECT"}`)
	token, err := DecodeTokenWithSpan(raw)
	if err != nil {
		t.Fatal(err)
	}
	if token.Token.Kind != "Word" || token.Token.Word == nil || token.Token.Word.Value != "SELECT" || token.Token.Word.Keyword != "SELECT" || token.Span.Start.Line != 2 || token.Span.Start.Column != 3 {
		t.Fatalf("lost token fields: %+v", token)
	}
	for _, raw := range []string{`{"Number":["18446744073709551615",false]}`, `{"SingleQuotedString":"a\\n"}`, `{"Word":{"value":"quoted","quote_style":"\"","keyword":"NoKeyword"}}`, `{"Whitespace":{"SingleLineComment":{"comment":"hello","prefix":"--"}}}`} {
		var token Token
		if err := json.Unmarshal([]byte(raw), &token); err != nil {
			t.Fatal(err)
		}
		if string(token.Raw) != raw {
			t.Fatalf("raw enum not retained: %s", token.Raw)
		}
	}
	var number Token
	if err := json.Unmarshal([]byte(`{"Number":["18446744073709551615",false]}`), &number); err != nil || number.Number == nil || number.Number.Text != "18446744073709551615" {
		t.Fatalf("numeric lexeme changed: %+v %v", number, err)
	}
	var malformed Token
	for _, bad := range []string{`null`, `{}`, `{"Word":{},"Number":["1",false]}`, `{"Number":[1,false]}`, `{"Word":{"value":"x","quote_style":"too long","keyword":"NoKeyword"}}`} {
		if err := json.Unmarshal([]byte(bad), &malformed); err == nil {
			t.Fatalf("accepted malformed token: %s", bad)
		}
	}
}
