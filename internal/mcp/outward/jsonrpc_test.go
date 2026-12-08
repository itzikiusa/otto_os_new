package outward

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"otto/internal/auth"
	"reflect"
	"testing"
)

type fixtureTools struct {
	calls    int
	name     string
	args     any
	envelope any
	err      error
}

func (t *fixtureTools) List(context.Context, auth.Context) []any {
	return []any{map[string]any{"name": "otto.synthetic"}}
}
func (t *fixtureTools) Call(_ context.Context, _ auth.Context, name string, args any) (any, error) {
	t.calls++
	t.name = name
	t.args = args
	return t.envelope, t.err
}
func rpcMessage(raw string) any {
	var v any
	if err := json.Unmarshal([]byte(raw), &v); err != nil {
		panic(err)
	}
	return v
}
func rpcResult(t *testing.T, response RPCResponse) map[string]any {
	t.Helper()
	v, ok := response.Body.(map[string]any)
	if !ok {
		t.Fatalf("not JSONRPC object: %T", response.Body)
	}
	return v
}
func errorCode(t *testing.T, response RPCResponse) int {
	t.Helper()
	return rpcResult(t, response)["error"].(map[string]any)["code"].(int)
}

// Source outward/jsonrpc.rs framing_tests and outward/tests.rs negotiation.
func TestRPCSourceFramingCases(t *testing.T) {
	tools := &fixtureTools{}
	parse := RPCParseError("expected value")
	if parse.Status != 400 || errorCode(t, parse) != -32700 || rpcResult(t, parse)["id"] != nil {
		t.Fatal(parse)
	}
	if r := RPCGetResponse(); r.Status != 405 || errorCode(t, r) != -32000 {
		t.Fatal(r)
	}
	run := func(raw string) RPCResponse {
		return RPCPostResponse(context.Background(), tools, auth.Context{}, rpcMessage(raw), "fixture-version")
	}
	if r := run(`[]`); r.Status != 200 || errorCode(t, r) != -32600 {
		t.Fatal(r)
	}
	r := run(`[5]`)
	batch := r.Body.([]any)
	if len(batch) != 1 || batch[0].(map[string]any)["id"] != nil || batch[0].(map[string]any)["error"].(map[string]any)["code"] != -32600 {
		t.Fatal(r)
	}
	if r := run(`{"jsonrpc":"2.0","id":1}`); errorCode(t, r) != -32600 || rpcResult(t, r)["id"] != float64(1) {
		t.Fatal(r)
	}
	if r := run(`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{}}`); errorCode(t, r) != -32602 || tools.calls != 0 {
		t.Fatal(r)
	}
	for _, raw := range []string{`{"method":"tools/call","params":{"name":"otto.x"}}`, `{}`, `{"id":8,"method":"notifications/initialized"}`, `[{"method":"tools/call","params":{"name":"otto.x"}}]`} {
		if r := run(raw); r.Status != 202 || r.Body != nil || tools.calls != 0 {
			t.Fatalf("notification executed/responded: %+v calls=%d", r, tools.calls)
		}
	}
	for _, requested := range []string{"2024-11-05", "2025-03-26", "2025-06-18", "2099-01-01", ""} {
		want := requested
		if requested == "" || requested == "2099-01-01" {
			want = "2025-03-26"
		}
		if got := NegotiateProtocolVersion(requested); got != want {
			t.Fatalf("version=%s want%s", got, want)
		}
	}
	init := rpcResult(t, run(`{"id":4,"method":"initialize","params":{"protocolVersion":"2025-06-18"}}`))["result"].(map[string]any)
	if init["protocolVersion"] != "2025-06-18" || init["serverInfo"].(map[string]any)["version"] != "fixture-version" {
		t.Fatal(init)
	}
	if r := run(`{"id":null,"method":"ping"}`); r.Status != 200 || rpcResult(t, r)["id"] != nil {
		t.Fatal("explicit null id is a request", r)
	}
	if r := run(`{"id":"x","method":"future"}`); errorCode(t, r) != -32601 {
		t.Fatal(r)
	}
	if r := run(`{"id":4,"method":"tools/list"}`); len(rpcResult(t, r)["result"].(map[string]any)["tools"].([]any)) != 1 {
		t.Fatal(r)
	}
}

func TestRPCGovernedEnvelopeAndSourceArgumentSemantics(t *testing.T) {
	for _, tc := range []struct {
		name     string
		envelope any
		err      error
		isError  bool
	}{
		{name: "allowed", envelope: map[string]any{"decision": "allowed", "executed": true}},
		{name: "pending", envelope: map[string]any{"decision": "pending_approval"}},
		{name: "denied", envelope: map[string]any{"decision": "denied"}, isError: true},
		{name: "error", envelope: map[string]any{"decision": "error"}, isError: true},
		{name: "toolerror", envelope: map[string]any{"decision": "allowed", "is_error": true}, isError: true},
		{name: "failure", err: errors.New("synthetic failure"), isError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tools := &fixtureTools{envelope: tc.envelope, err: tc.err}
			response := RPCPostResponse(context.Background(), tools, auth.Context{}, rpcMessage(`{"id":"req","method":"tools/call","params":{"name":"otto.synthetic"}}`), "t")
			result := rpcResult(t, response)["result"].(map[string]any)
			if response.Status != http.StatusOK || result["isError"] != tc.isError || tools.calls != 1 || tools.name != "otto.synthetic" || !reflect.DeepEqual(tools.args, map[string]any{}) {
				t.Fatalf("result=%+v tools=%+v", result, tools)
			}
			text := result["content"].([]any)[0].(map[string]any)["text"].(string)
			var decoded any
			if json.Unmarshal([]byte(text), &decoded) != nil {
				t.Fatal("tool envelope text is not JSON")
			}
		})
	}
	tools := &fixtureTools{envelope: map[string]any{}}
	// Source does not invent an object-only argument restriction or a jsonrpc key check.
	RPCPostResponse(context.Background(), tools, auth.Context{}, rpcMessage(`{"id":1,"method":"tools/call","params":{"name":" ","arguments":null}}`), "t")
	if tools.calls != 1 || tools.name != " " || tools.args != nil {
		t.Fatal("source null/whitespace arguments changed", tools)
	}
}

func TestRPCSourcePrettyToolTextKeepsSerdeScalarEncoding(t *testing.T) {
	tools := &fixtureTools{envelope: map[string]any{"n": 1.0, "text": "<>&\u2028"}}
	response := RPCPostResponse(context.Background(), tools, auth.Context{}, rpcMessage(`{"id":1,"method":"tools/call","params":{"name":"fixture"}}`), "t")
	text := rpcResult(t, response)["result"].(map[string]any)["content"].([]any)[0].(map[string]any)["text"].(string)
	want := "{\n  \"n\": 1.0,\n  \"text\": \"<>&\u2028\"\n}"
	if text != want {
		t.Fatalf("source result text=%q want%q", text, want)
	}
}
