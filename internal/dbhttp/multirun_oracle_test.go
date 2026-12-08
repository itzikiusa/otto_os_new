package dbhttp

import (
	"bytes"
	"encoding/json"
	"os"
	"otto/internal/dbviewer"
	"otto/internal/httpjson"
	"otto/internal/serdejson"
	"reflect"
	"strings"
	"testing"
)

func TestMultiRunExtractionFrozenRustOracle(t *testing.T) {
	raw, e := os.ReadFile("../serdejson/testdata/multirun-oracle.json")
	if e != nil {
		t.Fatal(e)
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
	if e = json.Unmarshal(raw, &cases); e != nil {
		t.Fatal(e)
	}
	if len(cases) != 628 {
		t.Fatal("source corpus incomplete", len(cases))
	}
	// Start's ordinary members are visited immediately; flattened Spec content
	// is collected first and validated only after the root object is consumed.
	schemaStart := httpjson.Schema{Name: "StartMultiRunReq", Flatten: &multiRunSpecSchema, Fields: []httpjson.Field{unsignedField("concurrency", 64, "usize", true), {Name: "stop_on_error", Kind: httpjson.Bool, Default: true}, {Name: "confirm_write", Kind: httpjson.Bool, Default: true}, textField("plan_hash", false)}}
	schemas := map[string]httpjson.Schema{"MultiRunSpec": multiRunSpecSchema, "StartMultiRunReq": schemaStart, "MultiRunTarget": multiRunTargetSchema, "MultiRunParam": multiRunParamSchema}
	for _, c := range cases {
		t.Run(c.ID, func(t *testing.T) {
			fields, err := serdejson.Parse(c.Raw, schemas[strings.TrimSuffix(c.Schema, "Plain")])
			if c.Result.Category == "ok" {
				if err != nil {
					t.Fatal(err)
				}
				if fields == nil {
					t.Fatal("missing decoded fields")
				}
				normal, e := normalizeMultiRunFields(schemas[strings.TrimSuffix(c.Schema, "Plain")], fields)
				if e != nil {
					t.Fatal(e)
				}
				var target any
				if strings.HasPrefix(c.Schema, "Start") {
					target = &dbviewer.StartMultiRunRequest{}
				} else {
					target = &dbviewer.MultiRunSpec{}
				}
				if e = json.Unmarshal(normal, target); e != nil {
					t.Fatal(e)
				}
				actual, e := json.Marshal(target)
				if e != nil {
					t.Fatal(e)
				}
				decode := func(raw []byte) any {
					decoder := json.NewDecoder(bytes.NewReader(raw))
					decoder.UseNumber()
					var v any
					if e := decoder.Decode(&v); e != nil {
						t.Fatal(e)
					}
					return v
				}
				if !reflect.DeepEqual(decode(actual), decode(c.Result.Value)) {
					t.Fatalf("decoded value %s want %s", actual, c.Result.Value)
				}
				return
			}
			if err == nil {
				t.Fatal("source error accepted", c.Result.Error)
			}
			wantPath := c.Result.Path
			if wantPath == "." {
				wantPath = ""
			}
			rendered := err.Error()
			pathOK := err.Path == wantPath
			if strings.HasSuffix(c.Schema, "Plain") {
				copy := *err
				copy.Path = ""
				rendered = copy.Error()
				pathOK = true
			}
			if rendered != c.Result.Error || !pathOK || err.Line != c.Result.Line || err.Column != c.Result.Column {
				t.Fatalf("got %+v want %+v", err, c.Result)
			}
			category := "syntax"
			if err.Category == serdejson.Data {
				category = "data"
			} else if strings.HasPrefix(err.Message, "EOF while parsing ") {
				category = "eof"
			}
			if category != c.Result.Category {
				t.Fatal("category", err, c.Result.Category)
			}
			if c.Result.Category == "eof" && !strings.Contains(err.Message, "EOF") {
				t.Fatal(err)
			}
		})
	}
}
