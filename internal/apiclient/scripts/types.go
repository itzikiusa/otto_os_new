// Package scripts owns one-job child supervision and the source script wire
// protocol. It never evaluates JavaScript or holds API/state/secret services.
package scripts

import (
	"encoding/json"
	"fmt"
	"otto/internal/serdejson"
)

type Job struct {
	Kind    string          `json:"kind"`
	Code    string          `json:"code"`
	Context json.RawMessage `json:"ctx"`
}
type Request struct {
	Method  string          `json:"method"`
	URL     string          `json:"url"`
	Headers json.RawMessage `json:"headers"`
	Body    string          `json:"body"`
}
type Response struct {
	Code         uint16            `json:"code"`
	Status       string            `json:"status"`
	ResponseTime int64             `json:"response_time"`
	Headers      map[string]string `json:"headers"`
	BodyText     string            `json:"body_text"`
}
type Test struct {
	Name   string  `json:"name"`
	Passed bool    `json:"passed"`
	Error  *string `json:"error"`
}
type Outcome struct {
	Logs    []string          `json:"logs"`
	Error   *string           `json:"error"`
	Tests   []Test            `json:"tests"`
	Vars    map[string]string `json:"vars"`
	Request *Request          `json:"request"`
}

func emptyOutcome() Outcome {
	return Outcome{Logs: []string{}, Tests: []Test{}, Vars: map[string]string{}}
}
func failed(message string) Outcome { out := emptyOutcome(); out.Error = &message; return out }

var requestSchema = serdejson.Schema{Name: "ScriptRequest", Fields: []serdejson.Field{
	{Name: "method", Kind: serdejson.String, Required: true},
	{Name: "url", Kind: serdejson.String, Required: true},
	{Name: "headers", Kind: serdejson.Value, Required: true},
	{Name: "body", Kind: serdejson.String, Required: true},
}}
var testSchema = serdejson.Schema{Name: "ScriptTest", Fields: []serdejson.Field{
	{Name: "name", Kind: serdejson.String, Required: true},
	{Name: "passed", Kind: serdejson.Bool, Required: true},
	{Name: "error", Kind: serdejson.String, Nullable: true, Default: true},
}}
var outcomeSchema = serdejson.Schema{Name: "ScriptOutcome", Fields: []serdejson.Field{
	{Name: "logs", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "error", Kind: serdejson.String, Nullable: true, Default: true},
	{Name: "tests", Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &testSchema}, Default: true},
	{Name: "vars", Kind: serdejson.Map, Element: &serdejson.Field{Kind: serdejson.String}, Default: true},
	{Name: "request", Kind: serdejson.Struct, Schema: &requestSchema, Nullable: true, Default: true},
}}

func fields(raw []byte, schema serdejson.Schema) (map[string]json.RawMessage, error) {
	values, err := serdejson.Parse(raw, schema)
	if err != nil {
		return nil, fmt.Errorf("%s", err.Plain())
	}
	return values, nil
}

func decodeFields(raw []byte, schema serdejson.Schema, out any) error {
	values, err := fields(raw, schema)
	if err != nil {
		return err
	}
	normalized, err := json.Marshal(values)
	if err != nil {
		return err
	}
	return json.Unmarshal(normalized, out)
}
func (request *Request) UnmarshalJSON(raw []byte) error {
	type plain Request
	var value plain
	if err := decodeFields(raw, requestSchema, &value); err != nil {
		return err
	}
	*request = Request(value)
	return nil
}
func (test *Test) UnmarshalJSON(raw []byte) error {
	type plain Test
	var value plain
	if err := decodeFields(raw, testSchema, &value); err != nil {
		return err
	}
	*test = Test(value)
	return nil
}

// DecodeOutcome retains source defaults, duplicate-known-field rejection,
// positional Serde structs and plain diagnostics, without HTTP path prefixes.
func DecodeOutcome(raw []byte) (Outcome, error) {
	type plain Outcome
	value := plain(emptyOutcome())
	if err := decodeFields(raw, outcomeSchema, &value); err != nil {
		return Outcome{}, err
	}
	return Outcome(value), nil
}
