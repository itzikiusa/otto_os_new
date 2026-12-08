package serdejson

import (
	"bytes"
	"crypto/sha256"
	hexcodec "encoding/hex"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestDenyUnknownIsOptInAndPrecedesUnknownValue(t *testing.T) {
	schema := Schema{Name: "UiControlReq", DenyUnknown: true, Fields: []Field{{Name: "enabled", Kind: Bool, Required: true}}}
	for _, raw := range []string{`{"future":}`, `{"future"}`, `{"future"`, `{"enabled":false,"future":"\ud800"}`, `{"future":` + strings.Repeat("[", 140) + strings.Repeat("]", 140) + `}`} {
		_, e := Parse([]byte(raw), schema)
		if e == nil || e.Category != Data || e.Message != "unknown field `future`, expected `enabled`" {
			t.Fatalf("unknown key must reject before value %q: %v", raw, e)
		}
	}
	schema.DenyUnknown = false
	if _, e := Parse([]byte(`{"enabled":true,"future":"\ud800"}`), schema); e != nil {
		t.Fatal("ordinary ignored-field behavior changed", e)
	}
	schema.StrictUnknown = true
	if _, e := Parse([]byte(`{"enabled":true,"future":"\ud800"}`), schema); e == nil || e.Category != Syntax {
		t.Fatal("StrictUnknown lost its separate Content meaning", e)
	}
}
func TestDenyUnknownExpectedFieldsKeepSourceOrder(t *testing.T) {
	schema := Schema{Name: "CatalogFile", DenyUnknown: true, Fields: []Field{{Name: "$comment", Kind: String, Nullable: true, Default: true}, {Name: "version", Kind: Uint32, Required: true}, {Name: "commands", Kind: Array, Required: true, Element: &Field{Kind: Value}}}}
	_, e := Parse([]byte(`{"future":0}`), schema)
	if e == nil || e.Message != "unknown field `future`, expected one of `$comment`, `version`, `commands`" {
		t.Fatal(e)
	}
	_, e = Parse([]byte(`{"x":0}`), Schema{Name: "Empty", DenyUnknown: true})
	if e == nil || e.Message != "unknown field `x`, there are no fields" {
		t.Fatal(e)
	}
	schema = Schema{Name: "UiControlReq", DenyUnknown: true, Fields: []Field{{Name: "enabled", Kind: Bool, Required: true}}}
	_, e = Parse([]byte(`{"enabled":true,"enabled":false}`), schema)
	if e == nil || e.Message != "duplicate field `enabled`" {
		t.Fatal("known duplicate handling changed", e)
	}
}

func TestDenyUnknownPinnedSourceDTOOracle(t *testing.T) {
	raw, e := os.ReadFile("testdata/deny-unknown-source.ndjson")
	if e != nil {
		t.Fatal(e)
	}
	sum := sha256.Sum256(raw)
	if hexcodec.EncodeToString(sum[:]) != "aa1cbdb3aa5bcae69730edb7099484cd31f5afbf815f6d3d61bde03f062134ec" {
		t.Fatal("source fixture changed")
	}
	inputs, e := os.ReadFile("testdata/deny-unknown-inputs.ndjson")
	if e != nil {
		t.Fatal(e)
	}
	rows := bytes.Split(bytes.TrimSpace(raw), []byte{'\n'})
	control := Schema{Name: "UiControlReq", DenyUnknown: true, Fields: []Field{{Name: "enabled", Kind: Bool, Required: true}}}
	spec := Schema{Name: "UiCommandSpec", DenyUnknown: true, Fields: []Field{{Name: "name", Kind: String, Required: true}, {Name: "module", Kind: String, Required: true}, {Name: "route", Kind: String, Required: true}, {Name: "risk", Kind: Enum, Variants: []string{"read", "navigate", "local_write", "outward"}, Required: true}, {Name: "timeout_ms", Kind: Uint64, Required: true}, {Name: "headless", Kind: String, Nullable: true, Default: true}, {Name: "description", Kind: String, Required: true}, {Name: "input_schema", Kind: Value, Required: true}, {Name: "$comment", Kind: String, Nullable: true, Default: true}}}
	catalog := Schema{Name: "CatalogFile", DenyUnknown: true, Fields: []Field{{Name: "$comment", Kind: String, Nullable: true, Default: true}, {Name: "version", Kind: Uint32, Required: true}, {Name: "commands", Kind: Array, Required: true, Element: &Field{Kind: Struct, Schema: &spec}}}}
	for i, line := range bytes.Split(bytes.TrimSpace(inputs), []byte{'\n'}) {
		var in struct {
			ID, Schema string
			Bytes      []byte
		}
		if e := json.Unmarshal(line, &in); e != nil {
			t.Fatal(e)
		}
		var out struct {
			Result struct {
				Category, Error, Path string
				Line, Column          int
			}
		}
		if e := json.Unmarshal(rows[i], &out); e != nil {
			t.Fatal(e)
		}
		s := control
		if in.Schema == "CatalogFile" {
			s = catalog
		} else if in.Schema == "UiCommandSpec" {
			s = spec
		}
		_, got := Parse(in.Bytes, s)
		if out.Result.Category == "ok" {
			if got != nil {
				t.Errorf("%s source accepted, Go %v", in.ID, got)
			}
			continue
		}
		if got == nil {
			t.Errorf("%s source rejected, Go accepted", in.ID)
			continue
		}
		message, path := got.Error(), got.Path
		if in.Schema != "UiControlReq" {
			message = got.Plain()
			path = ""
		} else if path == "" {
			path = "."
		}
		category := "syntax"
		if got.Category == Data {
			category = "data"
		}
		if strings.HasPrefix(got.Message, "EOF ") {
			category = "eof"
		}
		if message != out.Result.Error || path != out.Result.Path || got.Line != out.Result.Line || got.Column != out.Result.Column || category != out.Result.Category {
			t.Errorf("%s got%q (%s path%q %d:%d) source%q (%s path%q %d:%d)", in.ID, message, category, path, got.Line, got.Column, out.Result.Error, out.Result.Category, out.Result.Path, out.Result.Line, out.Result.Column)
		}
	}
}
