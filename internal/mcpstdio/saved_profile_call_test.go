package mcpstdio

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

type savedProfileCallTransport func(*http.Request) (*http.Response, error)

func (f savedProfileCallTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestBoundToolsCallRequiresResolvedProfileBeforeGateway(t *testing.T) {
	const enabled = `{"enabled":[],"profile":{"ids":["fixture"],"label":"Fixture scope","profiles":[{"id":"fixture","name":"Fixture scope","groups":["external"],"exclude_tools":["mcp__fixture__read"]}]}}`
	for _, tc := range []struct {
		name, enabledBody string
		code              int
		profile           bool
		want              string
	}{
		{"resolved exclusion", enabled, 200, true, "is not in the MCP profile"},
		{"old status", `{}`, 404, true, "cannot verify MCP profile restriction for this session"},
		{"malformed profile", `{"profile":{}}`, 200, true, "cannot verify MCP profile restriction for this session"},
		{"status unavailable", `{}`, 503, true, "cannot verify MCP profile restriction for this session"},
		{"unprofiled control", `{}`, 404, false, "pending_approval"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var audits, gatewayCalls atomic.Int32
			transport := savedProfileCallTransport(func(r *http.Request) (*http.Response, error) {
				if r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("X-Otto-Session") != "fixture-session" {
					t.Error("wrong authentication on fixture request")
				}
				status, body := http.StatusOK, `{}`
				switch r.Method + " " + r.URL.RequestURI() {
				case "GET /api/v1/mcp/otto-server/enabled?profiles=fixture":
					status, body = tc.code, tc.enabledBody
				case "GET /api/v1/mcp/otto-server":
					body = `{"tools":[]}`
				case "GET /api/v1/mcp/gateway/tools?workspace_id=fixture-workspace":
					body = `{"tools":[{"server_id":"fixture-server","name":"mcp__fixture__read","tool":"read"}]}`
				case "POST /api/v1/mcp/gateway/invoke":
					gatewayCalls.Add(1)
					body = `{"decision":"pending_approval","executed":false,"approval_id":"fixture-approval"}`
				case "POST /api/v1/mcp/tool-calls":
					audits.Add(1)
					var record struct {
						Tool string `json:"tool"`
						OK   *bool  `json:"ok"`
					}
					if err := json.NewDecoder(r.Body).Decode(&record); err != nil || record.Tool != "mcp__fixture__read" || record.OK == nil || *record.OK {
						t.Error("profile refusal did not retain the failed-call audit")
					}
					status, body = http.StatusNoContent, ""
				default:
					t.Error("unexpected host request")
					status = http.StatusNotFound
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			env := map[string]string{"OTTO_MCP_TOKEN": "fixture", "OTTO_MCP_BASE": "http://127.0.0.1:1", "OTTO_SESSION_ID": "fixture-session", "OTTO_WORKSPACE_ID": "fixture-workspace"}
			if tc.profile {
				env["OTTO_MCP_PROFILES"] = "fixture"
			}
			options, _ := serverOptions(t, env)
			options.HTTPClient = func(_ context.Context) (*http.Client, func(), error) {
				return &http.Client{Transport: transport}, func() {}, nil
			}
			var output bytes.Buffer
			input := strings.NewReader(`{"id":"bound-call","method":"tools/call","params":{"name":"mcp__fixture__read"}}` + "\n")
			if err := RunTools(t.Context(), ToolsIO{Reader: input, Writer: &output, InterruptRead: func() {}, InterruptWrite: func() {}}, options); err != nil {
				t.Fatal(err)
			}
			frames := stdioFrames(t, output.Bytes())
			if len(frames) != 1 || textField(t, frames[0], "id") != "bound-call" {
				t.Fatal("expected one ordinary JSON-RPC response")
			}
			text, failed := frameToolResult(t, frames[0])
			if failed != tc.profile || !strings.Contains(text, tc.want) ||
				(tc.profile && (gatewayCalls.Load() != 0 || audits.Load() != 1)) ||
				(!tc.profile && (gatewayCalls.Load() != 1 || audits.Load() != 0)) {
				t.Fatalf("profile result=%s invoke=%d audit=%d", text, gatewayCalls.Load(), audits.Load())
			}
		})
	}
}

func TestBoundGovernedToolsCallForwardsProfileToHost(t *testing.T) {
	const enabled = `{"enabled":["otto.create_pr"],"profile":{"ids":["fixture"],"label":"Fixture scope","profiles":[{"id":"fixture","name":"Fixture scope","include_tools":["create_pr"]}]}}`
	var calls atomic.Int32
	transport := savedProfileCallTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer fixture" || r.Header.Get("X-Otto-Session") != "fixture-session" {
			t.Error("wrong authentication on fixture request")
		}
		status, body := http.StatusOK, enabled
		switch r.Method + " " + r.URL.RequestURI() {
		case "GET /api/v1/mcp/otto-server/enabled?profiles=fixture":
		case "POST /api/v1/mcp/otto-tools/invoke":
			calls.Add(1)
			var invoke struct {
				Tool        string `json:"tool"`
				Profile     string `json:"profile"`
				WaitSeconds int    `json:"wait_seconds"`
			}
			if err := json.NewDecoder(r.Body).Decode(&invoke); err != nil ||
				invoke.Tool != "otto.create_pr" || invoke.Profile != "fixture" || invoke.WaitSeconds != 15 {
				t.Error("governed invoke did not carry the bound profile and existing request fields")
			}
			body = `{"decision":"pending_approval","executed":false,"approval_id":"fixture-approval"}`
		default:
			t.Error("unexpected host request")
			status, body = http.StatusNotFound, `{}`
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	options, _ := serverOptions(t, map[string]string{
		"OTTO_MCP_TOKEN": "fixture", "OTTO_MCP_BASE": "http://127.0.0.1:1",
		"OTTO_SESSION_ID": "fixture-session", "OTTO_WORKSPACE_ID": "fixture-workspace", "OTTO_MCP_PROFILES": "fixture",
	})
	options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		return &http.Client{Transport: transport}, func() {}, nil
	}
	var output bytes.Buffer
	input := strings.NewReader(`{"id":"governed-call","method":"tools/call","params":{"name":"otto_create_pr"}}` + "\n")
	if err := RunTools(t.Context(), ToolsIO{Reader: input, Writer: &output, InterruptRead: func() {}, InterruptWrite: func() {}}, options); err != nil {
		t.Fatal(err)
	}
	frames := stdioFrames(t, output.Bytes())
	if len(frames) != 1 || textField(t, frames[0], "id") != "governed-call" {
		t.Fatal("expected one ordinary JSON-RPC response")
	}
	text, failed := frameToolResult(t, frames[0])
	if failed || !strings.Contains(text, "pending_approval") || calls.Load() != 1 {
		t.Fatalf("profiled governed call got %s, calls=%d", text, calls.Load())
	}
}
