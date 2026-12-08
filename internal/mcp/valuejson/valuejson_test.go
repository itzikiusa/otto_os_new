package valuejson

import (
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestSourceSerdeValueEncodingKindsAndEscapes(t *testing.T) {
	for _, tc := range []struct {
		value any
		want  string
	}{
		{value: map[string]any{"z": "<>&\u2028\u2029é", "a": "\x00\b\f\n\r\t\\\""}, want: "{\"a\":\"\\u0000\\b\\f\\n\\r\\t\\\\\\\"\",\"z\":\"<>&\u2028\u2029é\"}"},
		{value: float64(1), want: "1.0"}, {value: math.Copysign(0, -1), want: "-0.0"},
		{value: json.Number("18446744073709551615"), want: "18446744073709551615"},
		{value: json.Number("18446744073709551616"), want: "1.8446744073709552e+19"},
		{value: json.Number("1e3"), want: "1000.0"},
		{value: "\\u2028", want: `"\\u2028"`},
	} {
		raw, err := Marshal(tc.value)
		if err != nil || string(raw) != tc.want {
			t.Fatalf("source encoding got%q err%v want%q", raw, err, tc.want)
		}
	}
	raw, err := MarshalIndent(map[string]any{"b": []any{1.0, true}, "a": "<>&\u2028"})
	if err != nil || !strings.Contains(string(raw), "1.0") || strings.Contains(string(raw), `\u2028`) {
		t.Fatal(string(raw), err)
	}
}
func TestSourceValueDecodeRejectsInvalidUnicodeAndNormalizesNumbers(t *testing.T) {
	for _, raw := range [][]byte{[]byte(`"\ud800"`), {'"', 0xff, '"'}, []byte(`1e400`)} {
		if _, err := Decode(raw); err == nil {
			t.Fatal("source invalid Value accepted")
		}
	}
	value, err := Decode([]byte(`{"small":1.0,"unsigned":18446744073709551615,"overflow":18446744073709551616}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := Marshal(value)
	if err != nil || string(raw) != `{"overflow":1.8446744073709552e+19,"small":1.0,"unsigned":18446744073709551615}` {
		t.Fatal(string(raw), err)
	}
}
