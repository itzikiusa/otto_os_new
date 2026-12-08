package serdejson

import (
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func mapValueSchema() *Schema {
	return &Schema{Name: "TypedMapValue", Fields: []Field{{Name: "name", Kind: String, Required: true}, {Name: "count", Kind: Uint32, Default: true}}}
}
func TestTypedMapValidatesAllDuplicateValuesAndRetainsLast(t *testing.T) {
	element := Field{Kind: Struct, Schema: mapValueSchema()}
	values, e := ParseMap([]byte(`{"one":{"name":"first"},"one":{"name":"second","count":2}}`), element)
	if e != nil {
		t.Fatal(e)
	}
	if string(values["one"]) != `{"name":"second","count":2}` {
		t.Fatal(values)
	}
	_, e = ParseMap([]byte(`{"one":{"name":1},"one":{"name":"ok"}}`), element)
	if e == nil || !strings.Contains(e.Message, "expected a string") {
		t.Fatal(e)
	}
	_, e = ParseMap([]byte(`{"one":{"name":"ok","future":"\ud800"}}`), element)
	if e != nil {
		t.Fatal("typed struct unknown must use IgnoredAny", e)
	}
	_, e = ParseMap([]byte(`{"one":{"name":"\ud800"}}`), element)
	if e == nil {
		t.Fatal("known invalid Unicode accepted")
	}
	_, e = ParseMap([]byte(`{"\ud800":{"name":"ok"}}`), element)
	if e == nil {
		t.Fatal("invalid Unicode map key accepted")
	}
}
func TestTypedMapFieldAndRootTypeBoundaries(t *testing.T) {
	schema := Schema{Name: "TypedMapReq", Fields: []Field{{Name: "containers", Kind: Map, Required: true, Element: &Field{Kind: Struct, Schema: mapValueSchema()}}}}
	for _, raw := range []string{`{"containers":{}}`, `{"containers":{"one":{"name":"ok"}}}`} {
		if _, e := Parse([]byte(raw), schema); e != nil {
			t.Fatal(raw, e)
		}
	}
	for _, raw := range []string{`{"containers":null}`, `{"containers":[]}`, `{"containers":{"one":null}}`, `{"containers":{"one":[]}}`} {
		if _, e := Parse([]byte(raw), schema); e == nil {
			t.Fatal("wrong map value type accepted", raw)
		}
	}
	for _, raw := range []string{`[]`, `null`, `"map"`} {
		if _, e := ParseMap([]byte(raw), Field{Kind: String}); e == nil || !strings.Contains(e.Message, "expected a map") {
			t.Fatal(raw, e)
		}
	}
	values, e := ParseMap([]byte(`{"one":"first","one":"last"}`), Field{Kind: String})
	if e != nil {
		t.Fatal(e)
	}
	var got string
	if decodeError := json.Unmarshal(values["one"], &got); decodeError != nil || got != "last" {
		t.Fatal(got)
	}
}

func TestTypedMapFrozenRustOracle(t *testing.T) {
	raw, readError := os.ReadFile("testdata/typed-map-oracle.json")
	if readError != nil {
		t.Fatal(readError)
	}
	var cases []struct {
		ID, Schema string
		Raw        []byte
		Result     struct {
			Category, Error, Path string
			Line, Column          int
			Value                 json.RawMessage
		}
	}
	if e := json.Unmarshal(raw, &cases); e != nil {
		t.Fatal(e)
	}
	if len(cases) != 72 {
		t.Fatal(len(cases))
	}
	element := Field{Kind: Struct, Schema: mapValueSchema()}
	schema := Schema{Name: "TypedMapReq", Fields: []Field{{Name: "containers", Kind: Map, Required: true, Element: &element}}}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			var values map[string]json.RawMessage
			var err *Error
			if c.Schema == "TypedMapRoot" {
				values, err = ParseMap(c.Raw, element)
			} else {
				fields, e := Parse(c.Raw, schema)
				err = e
				if err == nil {
					values, err = ParseMap(fields["containers"], element)
				}
			}
			if c.Result.Category == "ok" {
				if err != nil {
					t.Fatal(err)
				}
				type value struct {
					Name  string `json:"name"`
					Count uint32 `json:"count"`
				}
				actual := map[string]value{}
				for key, raw := range values {
					var v value
					if e := json.Unmarshal(raw, &v); e != nil {
						t.Fatal(e)
					}
					actual[key] = v
				}
				var want map[string]value
				if c.Schema == "TypedMapRoot" {
					if e := json.Unmarshal(c.Result.Value, &want); e != nil {
						t.Fatal(e)
					}
				} else {
					var wrapper struct {
						Containers map[string]value `json:"containers"`
					}
					if e := json.Unmarshal(c.Result.Value, &wrapper); e != nil {
						t.Fatal(e)
					}
					want = wrapper.Containers
				}
				if !reflect.DeepEqual(actual, want) {
					t.Fatal(actual, want)
				}
				return
			}
			if err == nil {
				t.Fatal("source failure accepted", c.Result.Error)
			}
			path := c.Result.Path
			if path == "." {
				path = ""
			}
			if err.Error() != c.Result.Error || err.Path != path || err.Line != c.Result.Line || err.Column != c.Result.Column {
				t.Fatalf("got %v want %+v", err, c.Result)
			}
			category := "syntax"
			if err.Category == Data {
				category = "data"
			} else if strings.HasPrefix(err.Message, "EOF while parsing ") {
				category = "eof"
			}
			if category != c.Result.Category {
				t.Fatal(category, c.Result.Category)
			}
		})
	}
}
