package outward

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/auth"
	"otto/internal/mcp/valuejson"
	"strings"
	"testing"
)

func TestSourceOrderedIssueFilterSerialization(t *testing.T) {
	args, err := valuejson.DecodeOrdered([]byte(`{"account_id":"fixture","filter":{"z_first":1,"a_second":2}}`))
	if err != nil {
		t.Fatal(err)
	}
	call, err := RouteFor("search_issues", args)
	if err != nil {
		t.Fatal(err)
	}
	want := "/api/v1/issue/search?account_id=fixture&filter=" + Segment(`{"z_first":1,"a_second":2}`)
	if call.Path != want {
		t.Fatalf("ordered source filter=%q want %q", call.Path, want)
	}
}

func TestExactSourceOrderedFilterOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/route-order-source.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != "2910ddcd0d542ec7cb7f52a4b971cb01f3edc2b1ef883ffd3b8d20629216bacd" {
		t.Fatal("ordered route oracle changed")
	}
	var cases []struct {
		Args   json.RawMessage
		Tool   string
		Result struct {
			Path string
			OK   bool
		}
	}
	if err := json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 2 {
		t.Fatal("source ordered fixture count changed")
	}
	for _, tc := range cases {
		args, err := valuejson.DecodeOrdered(tc.Args)
		if err != nil {
			t.Fatal(err)
		}
		got, err := RouteFor(tc.Tool, args)
		if err != nil || !tc.Result.OK || got.Path != tc.Result.Path {
			t.Fatalf("ordered source differential mismatch: %v", err)
		}
	}
}

func TestOrderedAliasNormalizationAndStoredMerge(t *testing.T) {
	args, err := valuejson.DecodeOrdered([]byte(`{"pr_number":"7","nested":{"z_secret":"synthetic","a_password":"synthetic"},"last":true}`))
	if err != nil {
		t.Fatal(err)
	}
	normalized := NormalizeValueArgs("get_pr", args)
	if normalized == nil {
		t.Fatal("source alias was not normalized")
	}
	raw, err := valuejson.Marshal(normalized)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"last":true,"nested":{"z_secret":"synthetic","a_password":"synthetic"},"number":7}`
	if string(raw) != want {
		t.Fatalf("source alias removal/reinsert order=%s", raw)
	}
	original, _ := valuejson.Marshal(args)
	if !strings.HasPrefix(string(original), `{"pr_number":"7"`) {
		t.Fatal("normalizer mutated original")
	}
	stored, err := valuejson.DecodeOrdered([]byte(`{"headers":{"z_first":"1","a_last":"2"},"body":"stored","environment_id":"e"}`))
	if err != nil {
		t.Fatal(err)
	}
	input, err := valuejson.DecodeOrdered([]byte(`{"workspace_id":"w","body":null}`))
	if err != nil {
		t.Fatal(err)
	}
	merged := MergeStoredRequest(input, stored)
	raw, err = valuejson.Marshal(merged)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"workspace_id":"w","body":null,"headers":{"z_first":"1","a_last":"2"}}` {
		t.Fatalf("source ordered stored merge=%s", raw)
	}
}

func TestOrderedRPCArgumentsAndErrorEnvelopeAuthority(t *testing.T) {
	body, err := valuejson.DecodeOrdered([]byte(`{"id":7,"method":"tools/call","params":{"name":"otto.synthetic","arguments":{"z_secret":"synthetic","a_password":"synthetic"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	envelope, err := valuejson.DecodeOrdered([]byte(`{"decision":"denied","is_error":true}`))
	if err != nil {
		t.Fatal(err)
	}
	tools := &fixtureTools{envelope: envelope}
	response := RPCPostResponse(context.Background(), tools, auth.Context{}, body, "fixture")
	if tools.calls != 1 {
		t.Fatal("ordered JSON-RPC object did not dispatch")
	}
	raw, err := valuejson.Marshal(tools.args)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"z_secret":"synthetic","a_password":"synthetic"}` {
		t.Fatal("RPC arguments lost insertion order")
	}
	result := rpcResult(t, response)["result"].(map[string]any)
	if result["isError"] != true {
		t.Fatal("ordered denied envelope lost source error classification")
	}
}

func TestSourceSelfCallSuccessPreservesResponseObjectOrder(t *testing.T) {
	value := ParseSelfOK(`{"z_first":{"z_nested":1,"a_nested":2},"a_last":true}`)
	raw, err := valuejson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if string(raw) != `{"z_first":{"z_nested":1,"a_nested":2},"a_last":true}` {
		t.Fatal("source self-call response order lost")
	}
}
