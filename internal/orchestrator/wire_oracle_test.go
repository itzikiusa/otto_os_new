package orchestrator

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/serdejson"
	"reflect"
	"strings"
	"testing"
)

// Frozen outputs are from root's actual offline Rust execution of the exact
// copied source types, never generated from this implementation.
func TestSourceOrchestratorWireOracle(t *testing.T) {
	runSourceWireOracle(t, "oracle-input.jsonl", "oracle-output.jsonl", 272)
}
func TestSourceOrchestratorExtraWireOracle(t *testing.T) {
	runSourceWireOracle(t, "oracle-extra-input.jsonl", "oracle-extra-output.jsonl", 78)
}
func TestSourceOrchestratorRawWireOracle(t *testing.T) {
	runSourceWireOracle(t, "oracle-raw-input.jsonl", "oracle-raw-output.jsonl", 40)
}
func runSourceWireOracle(t *testing.T, inputName, outputName string, want int) {
	type request struct {
		ID, Schema string
		Bytes      []byte
	}
	type output struct {
		ID     string
		Result map[string]any
	}
	inputs, e := os.Open("testdata/" + inputName)
	if e != nil {
		t.Fatal(e)
	}
	defer inputs.Close()
	outputs, e := os.Open("testdata/" + outputName)
	if e != nil {
		t.Fatal(e)
	}
	defer outputs.Close()
	expected := map[string]map[string]any{}
	scan := bufio.NewScanner(outputs)
	for scan.Scan() {
		var o output
		if e = json.Unmarshal(scan.Bytes(), &o); e != nil {
			t.Fatal(e)
		}
		expected[o.ID] = o.Result
	}
	if e = scan.Err(); e != nil {
		t.Fatal(e)
	}
	n := 0
	scan = bufio.NewScanner(inputs)
	for scan.Scan() {
		var req request
		if e = json.Unmarshal(scan.Bytes(), &req); e != nil {
			t.Fatal(e)
		}
		n++
		t.Run(req.ID, func(t *testing.T) {
			var target any
			var source *serdejson.Error
			switch strings.TrimSuffix(req.Schema, "Plain") {
			case "Action":
				target, source = ParseAction(req.Bytes)
			case "ActionPlan":
				target, source = ParseActionPlan(req.Bytes)
			case "OrchestrateReq":
				target, source = ParseOrchestrateRequest(req.Bytes)
			case "ExecutePlanReq":
				target, source = ParseExecutePlanRequest(req.Bytes)
			default:
				t.Fatal(req.Schema)
			}
			var err error
			if source != nil {
				err = source
			}
			result := map[string]any{}
			if err == nil {
				raw, e := json.Marshal(target)
				if e != nil {
					t.Fatal(e)
				}
				var value any
				if e = json.Unmarshal(raw, &value); e != nil {
					t.Fatal(e)
				}
				result = map[string]any{"category": "ok", "value": value}
			} else {
				category, message, path, line, column := "data", err.Error(), "", 0, 0
				var source *serdejson.Error
				if errors.As(err, &source) {
					message = source.Message
					path = source.Path
					line, column = source.Line, source.Column
					if source.Category == serdejson.Syntax {
						category = "syntax"
					}
					if line > 0 {
						message += fmt.Sprintf(" at line %d column %d", line, column)
					}
				}
				if !strings.HasSuffix(req.Schema, "Plain") {
					if path == "" && !oracleEndError(req.Bytes, source) {
						path = "."
					} else if path != "" {
						message = path + ": " + message
					}
				}
				result = map[string]any{"category": category, "error": message, "path": path, "line": float64(line), "column": float64(column)}
				if strings.HasSuffix(req.Schema, "Plain") {
					result["path"] = ""
				}
			}
			if !reflect.DeepEqual(result, expected[req.ID]) {
				t.Fatalf("source mismatch %s bytes=%s\ngot  %v\nwant %v", req.Schema, req.Bytes, result, expected[req.ID])
			}
		})
	}
	if e = scan.Err(); e != nil {
		t.Fatal(e)
	}
	if n != want || len(expected) != want {
		t.Fatalf("truncated oracle %d/%d", n, len(expected))
	}
}

// The Rust oracle runs de.end() outside serde_path_to_error. An error at the
// first byte after a successfully captured document therefore has path "",
// while errors raised inside the typed visitor at root have path ".".
func oracleEndError(raw []byte, e *serdejson.Error) bool {
	if e == nil || e.Message != "trailing characters" || e.Path != "" {
		return false
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	var document json.RawMessage
	if decoder.Decode(&document) != nil {
		return false
	}
	at := int(decoder.InputOffset())
	for at < len(raw) && bytes.ContainsRune([]byte(" \t\r\n"), rune(raw[at])) {
		at++
	}
	if at == len(raw) {
		return false
	}
	line, column := 1, 0
	for _, b := range raw[:at+1] {
		if b == '\n' {
			line++
			column = 0
		} else {
			column++
		}
	}
	return e.Line == line && e.Column == column
}
