package orderedjson

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestExactNumberOptInPreservesOrderedNestedTokensAndDefaultDecode(t *testing.T) {
	const raw = `{"z":1,"a":[999999999999.999999,null,-999999999999.999999,1.230000],"z":999999999999.999998}`
	exact, err := DecodeExactNumbers([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := Marshal(exact)
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"z":999999999999.999998,"a":[999999999999.999999,null,-999999999999.999999,1.230000]}`
	if string(encoded) != want {
		t.Fatalf("ordered nested exact tokens changed: %s", encoded)
	}
	ordinary, err := Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	before, err := Marshal(ordinary)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(before), "999999999999.999999") {
		t.Fatal("default source parser was accidentally changed to exact mode")
	}
	after, err := Marshal(ordinary)
	if err != nil || string(before) != string(after) {
		t.Fatal("opt-in changed existing source value", err)
	}
}

func TestExactNumberOptInRetainsSourceAcceptanceAndRejectsInvalidConstructedTokens(t *testing.T) {
	for _, raw := range []string{`{"n":1e400}`, `{"n":"\ud800"}`, `{"n":` + strings.Repeat("[", 129) + "0" + strings.Repeat("]", 129) + `}`} {
		_, ordinary := Decode([]byte(raw))
		_, exact := DecodeExactNumbers([]byte(raw))
		if ordinary == nil || exact == nil || ordinary.Error() != exact.Error() {
			t.Fatalf("source rejection differs: %q %v %v", raw, ordinary, exact)
		}
	}
	for _, raw := range []string{"1); DROP TABLE t", "true", "null", "01", "1e400", "+1"} {
		if _, err := json.Marshal(ExactNumber(raw)); err == nil {
			t.Fatalf("invalid exact number accepted: %q", raw)
		}
	}
}
