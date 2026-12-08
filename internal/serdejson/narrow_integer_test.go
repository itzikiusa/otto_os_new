package serdejson

import (
	"bufio"
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func TestNarrowIntegerTypedDiagnostics(t *testing.T) {
	for _, v := range []struct {
		kind      Kind
		raw, want string
	}{{Int32, "-2147483648", ""}, {Int32, "2147483647", ""}, {Int32, "2147483648", "invalid value: integer `2147483648`, expected i32"}, {Int32, "-2147483649", "invalid value: integer `-2147483649`, expected i32"}, {Int32, "18446744073709551615", "invalid value: integer `18446744073709551615`, expected i32"}, {Int32, "1.0", "invalid type: floating point `1.0`, expected i32"}, {Int32, "-0", "invalid type: floating point `-0.0`, expected i32"}, {Int32, "[]", "invalid type: sequence, expected i32"}, {Uint16, "65535", ""}, {Uint16, "65536", "invalid value: integer `65536`, expected u16"}, {Uint16, "-1", "invalid value: integer `-1`, expected u16"}, {Uint16, "1.0", "invalid type: floating point `1.0`, expected u16"}, {Uint16, "{}", "invalid type: map, expected u16"}} {
		_, e := ParseField([]byte(v.raw), Field{Kind: v.kind})
		if v.want == "" {
			if e != nil {
				t.Fatal(v, e)
			}
		} else if e == nil || e.Message != v.want {
			t.Fatal(v, e)
		}
	}
}
func TestNarrowIntegersRejectContainersBeforeTheirPayload(t *testing.T) {
	for _, kind := range []Kind{Int32, Uint16} {
		for _, raw := range []string{`["\ud800"]`, `{"bad":"\ud800"}`} {
			_, e := ParseField([]byte(raw), Field{Kind: kind})
			if e == nil || !strings.HasPrefix(e.Message, "invalid type:") || strings.Contains(e.Message, "surrogate") {
				t.Fatal(kind, raw, e)
			}
		}
	}
}
func TestNarrowIntegerActualSourceOracle(t *testing.T) {
	requests := readNarrowJSONLines(t, "testdata/narrow-integer-requests.jsonl")
	results := readNarrowJSONLines(t, "testdata/narrow-integer-source.jsonl")
	if len(requests) != 124 || len(results) != 124 {
		t.Fatal("missing actual source cases", len(requests), len(results))
	}
	for i, request := range requests {
		var req struct {
			ID, Schema string
			Bytes      []byte
		}
		if e := json.Unmarshal(request, &req); e != nil {
			t.Fatal(e)
		}
		var result struct {
			ID           string
			OK           bool
			Error        string
			Line, Column int
		}
		if e := json.Unmarshal(results[i], &result); e != nil {
			t.Fatal(e)
		}
		if req.ID != result.ID {
			t.Fatal(req.ID, result.ID)
		}
		kind := Int32
		if req.Schema == "u16" || req.Schema == "U16Req" {
			kind = Uint16
		}
		var err *Error
		if req.Schema == "i32" || req.Schema == "u16" {
			_, err = ParseField(req.Bytes, Field{Kind: kind})
		} else {
			_, err = Parse(req.Bytes, Schema{Name: req.Schema, Fields: []Field{{Name: "value", Kind: kind, Required: true}}})
		}
		if result.OK {
			if err != nil {
				t.Fatalf("%s %v", req.ID, err)
			}
		} else if err == nil || err.Error() != result.Error || err.Line != result.Line || err.Column != result.Column {
			t.Fatalf("%s got %v want %s", req.ID, err, result.Error)
		}
	}
}
func readNarrowJSONLines(t *testing.T, path string) []json.RawMessage {
	t.Helper()
	f, e := os.Open(path)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	var rows []json.RawMessage
	for s.Scan() {
		rows = append(rows, append(json.RawMessage{}, s.Bytes()...))
	}
	if e = s.Err(); e != nil {
		t.Fatal(e)
	}
	return rows
}
