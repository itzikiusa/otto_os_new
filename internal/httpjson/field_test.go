package httpjson

import (
	"net/http/httptest"
	"otto/internal/serdejson"
	"strings"
	"testing"
)

func TestDecodeFieldRootVectorUsesExistingSourceExtractor(t *testing.T) {
	field := Field{Kind: serdejson.Array, Element: &Field{Kind: serdejson.Struct, Schema: &Schema{Name: "Row", Fields: []Field{{Name: "id", Kind: String, Required: true}}}}}
	for _, tc := range []struct {
		raw     string
		status  int
		message string
	}{{`[{"id":"x"}]`, 200, ""}, {`[{"id":1}]`, 422, "Failed to deserialize the JSON body into the target type: [0].id: invalid type: integer `1`, expected a string at line 1 column 8"}, {`[`, 400, "Failed to parse the request body as JSON: [0]: EOF while parsing a value at line 1 column 1"}} {
		req := httptest.NewRequest("PUT", "/private", strings.NewReader(tc.raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		raw, ok := DecodeField(w, req, field)
		if tc.status == 200 {
			if !ok || string(raw) != tc.raw {
				t.Fatal(string(raw), ok)
			}
		} else if ok || w.Code != tc.status || w.Body.String() != tc.message {
			t.Fatalf("%q: %d %s", tc.raw, w.Code, w.Body.String())
		}
	}
}
func TestDecodeFieldPreservesMediaPrecedenceAndDefaultBodyCap(t *testing.T) {
	body := &countFieldBody{}
	req := httptest.NewRequest("PUT", "/private", body)
	w := httptest.NewRecorder()
	_, ok := DecodeField(w, req, Field{Kind: String})
	if ok || w.Code != 415 || body.read != 0 {
		t.Fatal(ok, w.Code, body.read)
	}
	req = httptest.NewRequest("PUT", "/private", strings.NewReader(`"`+strings.Repeat("x", DefaultBodyLimit)+`"`))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	_, ok = DecodeField(w, req, Field{Kind: String})
	if ok || w.Code != 413 {
		t.Fatal(ok, w.Code, w.Body.String())
	}
}

type countFieldBody struct{ read int }

func (b *countFieldBody) Read([]byte) (int, error) { b.read++; panic("rejected media body read") }
