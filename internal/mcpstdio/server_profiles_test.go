package mcpstdio

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestServerSourceProfileFlagNormalizationAndInvalidID(t *testing.T) {
	for _, tc := range []struct {
		args []string
		env  string
		want *string
		bad  string
	}{
		{nil, "", nil, ""},
		{[]string{"--profile", "database, issues"}, "git", ptrString("database,issues"), ""},
		{[]string{"--profile= git ,, cloud\n"}, "", ptrString("git,cloud"), ""},
		{[]string{"--profile", ""}, "git", nil, ""},
		{[]string{"--profile"}, "git", ptrString("git"), ""},
		{nil, "database,is.sues", nil, `"is.sues"`},
		{nil, "data base", nil, `"data base"`},
		{nil, strings.Repeat("db,", 20), ptrString(strings.TrimSuffix(strings.Repeat("db,", 16), ",")), ""},
	} {
		got, err := serverProfiles(tc.args, func(key string) (string, bool) { return tc.env, key == "OTTO_MCP_PROFILE" })
		if tc.bad != "" {
			if err == nil || !strings.Contains(err.Error(), tc.bad) {
				t.Errorf("bad profile got%v", err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if (got == nil) != (tc.want == nil) || got != nil && *got != *tc.want {
			t.Errorf("profiles=%v want%v", got, tc.want)
		}
	}
}
func ptrString(v string) *string { return &v }

func TestServerActualProfileNarrowingAndFreshAuthority(t *testing.T) {
	var listings, enabled, posts atomic.Int32
	transport := savedProfileCallTransport(func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			t.Error("wrong authentication on fixture request")
		}
		status, body := http.StatusOK, "{}"
		switch r.Method + " " + r.URL.RequestURI() {
		case "POST /api/v1/mcp/http?profile=database,issues":
			listings.Add(1)
			raw, err := io.ReadAll(r.Body)
			if err != nil || string(raw) != `{"jsonrpc":"2.0","id":"stdio-tools-list","method":"tools/list"}` {
				t.Error("unexpected request to the scoped outward projection")
			}
			body = `{"jsonrpc":"2.0","id":"stdio-tools-list","result":{"tools":[{"name":"otto.query_db_readonly"}]}}`
		case "GET /api/v1/mcp/otto-server/enabled?profiles=database,issues":
			switch enabled.Add(1) {
			case 1, 4:
				body = `{"enabled":["otto.query_db_readonly","otto.create_pr"],"profile":{"ids":["database"],"label":"Database","profiles":[{"id":"database","name":"Database","groups":["database"]}]}}`
			case 2:
				status = http.StatusNotFound
			case 3:
				body = `{"profile":{}}`
			default:
				t.Error("unexpected profile lookup")
			}
		case "POST /api/v1/mcp/otto-tools/invoke":
			posts.Add(1)
			raw, err := io.ReadAll(r.Body)
			if err != nil || string(raw) != `{"tool":"otto.query_db_readonly","arguments":{},"profile":"database,issues"}` {
				t.Error("standalone request omitted the normalized selected profile")
			}
			body = `{"decision":"pending_approval","executed":false,"approval_id":"fixture-approval"}`
		default:
			t.Errorf("unexpected route %s", r.URL.Path)
			status = http.StatusNotFound
		}
		return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	options, _ := serverOptions(t, map[string]string{"OTTO_API_TOKEN": "fixture-token", "OTTO_MCP_BASE": "http://127.0.0.1:1"})
	options.HTTPClient = func(context.Context) (*http.Client, func(), error) {
		return &http.Client{Transport: transport}, func() {}, nil
	}
	options.Args = []string{"--profile=database, issues"}
	input := strings.Join([]string{
		`{"id":1,"method":"tools/list"}`,
		`{"id":"excluded","method":"tools/call","params":{"name":"otto.get_session"}}`,
		`{"id":"legacy","method":"tools/call","params":{"name":"otto.get_session"}}`,
		`{"id":"invalid","method":"tools/call","params":{"name":"otto.get_session"}}`,
		`{"id":"admitted","method":"tools/call","params":{"name":"otto.query_db_readonly"}}`,
	}, "\n")
	var output bytes.Buffer
	if err := RunServer(context.Background(), strings.NewReader(input), &output, options); err != nil {
		t.Fatal(err)
	}
	frames := stdioFrames(t, output.Bytes())
	if len(frames) != 5 {
		t.Fatalf("frames=%d", len(frames))
	}
	value, _ := objectField(t, frames[0], "result").Get("tools")
	tools := value.([]any)
	if len(tools) != 1 {
		t.Fatalf("profile tools=%d", len(tools))
	}
	for i, expected := range []struct{ id, text string }{
		{"excluded", "is not in the MCP profile"},
		{"legacy", "cannot verify MCP profile restriction: daemon returned 404 Not Found"},
		{"invalid", "daemon did not resolve the configured MCP profile"},
		{"admitted", "fixture-approval"},
	} {
		frame := frames[i+1]
		text, failed := frameToolResult(t, frame)
		if textField(t, frame, "id") != expected.id || failed != (expected.id != "admitted") || !strings.Contains(text, expected.text) {
			t.Fatalf("profile result %s: %s", expected.id, text)
		}
	}
	if listings.Load() != 1 || enabled.Load() != 4 || posts.Load() != 1 {
		t.Fatalf("lists=%d profile reads=%d effects=%d", listings.Load(), enabled.Load(), posts.Load())
	}
}
