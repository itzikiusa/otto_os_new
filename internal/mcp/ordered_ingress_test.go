package mcp_test

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"otto/internal/agentpolicy"
	"otto/internal/mcp"
	"otto/internal/mcp/outward"
	"otto/internal/mcp/valuejson"
	"otto/internal/mcprepo"
	"otto/internal/redact"
	"strings"
	"testing"
)

func TestRawInvokeKeepsOrderThroughPolicyFilterRedactionAndAudit(t *testing.T) {
	raw := `{"arguments":{"z_secret":"synthetic","a_password":"synthetic","account_id":"fixture","filter":{"z_first":1,"a_last":2},"z_content":"` + strings.Repeat("x", 1500) + `"}}`
	var req mcp.InvokeReq
	if err := json.Unmarshal([]byte(raw), &req); err != nil {
		t.Fatal(err)
	}
	reason := agentpolicy.SensitiveReason("create_issue", req.Arguments)
	if reason == nil || !strings.Contains(*reason, "argument `z_secret`") {
		t.Fatal("raw ingress lost first-field policy order")
	}
	call, err := outward.RouteFor("search_issues", req.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(call.Path, "&filter="+outward.Segment(`{"z_first":1,"a_last":2}`)) {
		t.Fatal("raw ingress lost nested filter order")
	}
	redacted := redact.RedactJSON(req.Arguments)
	clean, err := valuejson.Marshal(redacted.Value)
	if err != nil {
		t.Fatal(err)
	}
	audit := mcprepo.CapArgsJSON(string(clean))
	if !strings.HasPrefix(audit, `{"z_secret":"[redacted]","a_password":"[redacted]"`) || !strings.Contains(audit, `"filter":{"z_first":1,"a_last":2}`) {
		t.Fatal("raw ingress/redaction/audit lost order")
	}
	canonical, err := mcp.CanonicalHash(req.Arguments)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := valuejson.Decode([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	want, err := mcp.CanonicalHash(legacy.(map[string]any)["arguments"])
	if err != nil || canonical != want {
		t.Fatal("ordered value changed source explicitly sorted hash")
	}
}

func TestActualSourceOrderedSensitiveAndAuditOracle(t *testing.T) {
	raw, err := os.ReadFile("testdata/ordered-source.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != "b6553c10ff4789aa29e30e1d9bc5199077869ea8aeb9696dba822f415424d5d0" {
		t.Fatal("ordered source fixture changed")
	}
	var results []struct {
		ID     string
		Result string
	}
	if err := json.Unmarshal(raw, &results); err != nil {
		t.Fatal(err)
	}
	inputsRaw, err := os.ReadFile("testdata/ordered-inputs.json")
	if err != nil {
		t.Fatal(err)
	}
	var inputs []struct {
		ID, Op, Raw string
		Value       json.RawMessage
	}
	if err := json.Unmarshal(inputsRaw, &inputs); err != nil {
		t.Fatal(err)
	}
	if len(inputs) != 5 || len(results) != 5 {
		t.Fatal("ordered fixture count changed")
	}
	for i, tc := range inputs {
		t.Run(tc.ID, func(t *testing.T) {
			if tc.ID != results[i].ID {
				t.Fatal("oracle IDs changed")
			}
			want := results[i].Result
			switch tc.Op {
			case "sensitive":
				value, err := valuejson.DecodeOrdered(tc.Value)
				if err != nil {
					t.Fatal(err)
				}
				got := agentpolicy.SensitiveReason("create_issue", value)
				if got == nil || *got != "otto.create_issue looks like an account / credential / sharing change ("+want+")" {
					t.Fatal("source first sensitive field differs")
				}
			case "audit":
				if got := mcprepo.CapArgsJSON(tc.Raw); got != want {
					t.Fatalf("exact source ordered audit differs (synthetic case %s)", tc.ID)
				}
			default:
				t.Fatal("unknown fixture operation")
			}
		})
	}
}

func TestActualSourceDuplicateKeyRetainsFirstPosition(t *testing.T) {
	raw, err := os.ReadFile("testdata/ordered-duplicate-source.json")
	if err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(raw)
	if hex.EncodeToString(sum[:]) != "8f2ba22a324f8e106dc1d66655fc5fa84333a31aa58b8b1b52274bc1f3501362" {
		t.Fatal("duplicate source fixture changed")
	}
	var expected []struct{ ID, Result string }
	if err := json.Unmarshal(raw, &expected); err != nil {
		t.Fatal(err)
	}
	input, err := os.ReadFile("testdata/ordered-duplicate-inputs.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		ID    string
		Value json.RawMessage
	}
	if err := json.Unmarshal(input, &cases); err != nil {
		t.Fatal(err)
	}
	if len(cases) != 1 || len(expected) != 1 || cases[0].ID != expected[0].ID {
		t.Fatal("actual duplicate fixture identity changed")
	}
	value, err := valuejson.DecodeOrdered(cases[0].Value)
	if err != nil {
		t.Fatal(err)
	}
	reason := agentpolicy.SensitiveReason("create_issue", value)
	if reason == nil || *reason != "otto.create_issue looks like an account / credential / sharing change ("+expected[0].Result+")" {
		t.Fatal("source duplicate replacement position differs")
	}
	normalized, err := valuejson.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	if string(normalized) != `{"z_secret":"replacement-synthetic","a_password":"synthetic"}` {
		t.Fatal("duplicate value/position changed")
	}
}
