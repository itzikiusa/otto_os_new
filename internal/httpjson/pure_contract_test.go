package httpjson_test

import (
	"otto/internal/serdejson"
	"testing"
)

func TestPureStringMapMatchesSerdeUnicodeAndDuplicateLastWins(t *testing.T) {
	for _, raw := range []string{`{"key":"\ud800"}`, `{"\udc00":"value"}`, "{\"key\":\"\xff\"}", `{"key":null}`} {
		if _, e := serdejson.ParseStringMap([]byte(raw)); e == nil {
			t.Fatalf("invalid string map accepted (%d bytes)", len(raw))
		}
	}
	v, e := serdejson.ParseStringMap([]byte(`{"same":"first","same":"last","rocket":"\ud83d\ude80"}`))
	if e != nil || v["same"] != "last" || v["rocket"] != "🚀" {
		t.Fatalf("duplicate/Unicode map contract failed: %v", e)
	}
	if e = serdejson.ValidateStringMap([]byte(`{"safe":"value"}`)); e != nil {
		t.Fatal(e)
	}
}
