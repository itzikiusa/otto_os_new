package workflows

import (
	"bufio"
	"bytes"
	"encoding/json"
	"os"
	"otto/internal/orderedjson"
	"otto/internal/serdejson"
	"strings"
	"testing"
)

func TestActualSourceStoredDTOOracle(t *testing.T) {
	input, e := os.Open("testdata/state-oracle-input.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer input.Close()
	output, e := os.Open("testdata/state-oracle-output.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	defer output.Close()
	a, b := bufio.NewScanner(input), bufio.NewScanner(output)
	a.Buffer(nil, 2<<20)
	b.Buffer(nil, 2<<20)
	count := 0
	for a.Scan() {
		if !b.Scan() {
			t.Fatal("missing actual oracle row")
		}
		var req struct {
			ID, Schema string
			Bytes      []byte
		}
		var expected struct {
			ID, Schema string
			Result     struct {
				Category, Error, Path string
				Line, Column          int
				Value                 json.RawMessage
			}
		}
		if e = json.Unmarshal(a.Bytes(), &req); e != nil {
			t.Fatal(e)
		}
		if e = json.Unmarshal(b.Bytes(), &expected); e != nil {
			t.Fatal(e)
		}
		if req.ID != expected.ID {
			t.Fatal("oracle alignment")
		}
		schema, flavor, _ := strings.Cut(req.Schema, ":")
		value, failure := decodeStateDTO(req.Bytes, schema, flavor)
		if failure != nil {
			text, path := failure.Error(), failure.Path
			if flavor == "plain" || flavor == "value" {
				text, path = failure.Plain(), ""
			}
			if flavor == "path" && path == "" {
				path = "."
			}
			category := "data"
			if failure.Category == serdejson.Syntax {
				category = "syntax"
				if strings.HasPrefix(failure.Message, "EOF while parsing") {
					category = "eof"
				}
			}
			if category != expected.Result.Category || text != expected.Result.Error || path != expected.Result.Path || failure.Line != expected.Result.Line || failure.Column != expected.Result.Column {
				t.Errorf("%s %s raw=%s\ngot: %s path=%q %d:%d\nwant: %s path=%q %d:%d", req.ID, req.Schema, req.Bytes, text, path, failure.Line, failure.Column, expected.Result.Error, expected.Result.Path, expected.Result.Line, expected.Result.Column)
			}
		} else {
			if expected.Result.Category != "ok" {
				t.Errorf("%s %s accepted %s want %s", req.ID, req.Schema, req.Bytes, expected.Result.Error)
				continue
			}
			got, e := orderedjson.Marshal(value)
			if e != nil {
				t.Fatal(e)
			}
			if !bytes.Equal(got, expected.Result.Value) {
				t.Errorf("%s %s got %s want %s", req.ID, req.Schema, got, expected.Result.Value)
			}
		}
		count++
	}
	if e = a.Err(); e != nil {
		t.Fatal(e)
	}
	if e = b.Err(); e != nil {
		t.Fatal(e)
	}
	if b.Scan() || count != 702 {
		t.Fatal("oracle row count", count)
	}
}
