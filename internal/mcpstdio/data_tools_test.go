package mcpstdio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"otto/internal/orderedjson"
)

// Exact branches from frozen dispatch.rs run_data_tool (1163–1320).
func TestToolsDataActualSourceRequestsAndResults(t *testing.T) {
	cases := []struct{ name, args, method, path, body, response, want string }{
		{"otto_db_schema", `{"connection_id":"conn"}`, "GET", "/connections/conn/db/schema", "", `["table"]`, `{"connection_id":"conn","schema":["table"]}`},
		{"otto_db_children", `{"connection_id":"conn","path":"db/table","filter":"needle"}`, "POST", "/connections/conn/db/schema/children", `{"path":"db/table","filter":"needle"}`, `[]`, `{"connection_id":"conn","path":"db/table","children":[]}`},
		{"otto_db_object", `{"connection_id":"conn","path":"db/table"}`, "POST", "/connections/conn/db/object", `{"path":"db/table"}`, `{"name":"table"}`, `{"connection_id":"conn","path":"db/table","object":{"name":"table"}}`},
		{"otto_db_query", `{"connection_id":"conn","statement":"SELECT 1","node":"raw-node","database":"ignored","max_rows":"+9999"}`, "POST", "/connections/conn/db/mcp-query", `{"statement":"SELECT 1","node":"raw-node","max_rows":9999}`, `{"rows":[1]}`, `{"connection_id":"conn","result":{"rows":[1]}}`},
		{"otto_db_query", `{"connection_id":"conn","statement":"SELECT 1","node":"","database":"db","max_rows":1.0}`, "POST", "/connections/conn/db/mcp-query", `{"statement":"SELECT 1","node":"db"}`, `[]`, `{"connection_id":"conn","result":[]}`},
	}
	for _, tc := range cases {
		t.Run(tc.name+tc.body, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if r.Method != tc.method || r.URL.RequestURI() != "/api/v1"+tc.path || string(raw) != tc.body {
					t.Errorf("synthetic source request differs: method=%s path=%s body=%s", r.Method, r.URL.RequestURI(), raw)
				}
				io.WriteString(w, tc.response)
			}))
			defer peer.Close()
			value, rows, err := toolsRunData(context.Background(), privateToolsHTTP(t, peer), tc.name, toolsValue(t, tc.args))
			if err != nil || rows == nil {
				t.Fatalf("result rows missing: %v", err)
			}
			raw, _ := orderedjson.Marshal(value)
			if string(raw) != tc.want {
				t.Fatalf("synthetic result=%s want=%s", raw, tc.want)
			}
		})
	}
}
func TestToolsDataConnectionProjectionAndEmptyKind(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/api/v1/refs/directory?kind=connection&prefer_workspace_id=ws" {
			t.Error(r.URL.RequestURI())
		}
		io.WriteString(w, `{"items":[{"id":"c","name":"db","kind":"postgres","params":{"password":"synthetic-secret"}},{"id":"ssh","kind":"ssh"},{"kind":"MYSQL"}]}`)
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	for _, tc := range []struct{ args, want string }{{`{}`, `{"connections":[{"id":"c","name":"db","kind":"postgres","environment":null,"read_only":null,"workspace_id":null,"workspace_name":null}]}`}, {`{"kind":""}`, `{"connections":[]}`}} {
		v, _, err := toolsRunData(context.Background(), h, "otto_list_connections", toolsValue(t, tc.args))
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := orderedjson.Marshal(v)
		if string(raw) != tc.want {
			t.Fatalf("connection projection=%s", raw)
		}
	}
}
func TestToolsDataBestEffortSecondaryAndFatalPrimary(t *testing.T) {
	for _, name := range []string{"otto_git_pr_review", "otto_product_story"} {
		t.Run(name, func(t *testing.T) {
			calls := 0
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if strings.HasSuffix(r.URL.Path, "/reviews") || strings.HasSuffix(r.URL.Path, "/inject") {
					w.WriteHeader(503)
					io.WriteString(w, `{"message":"secondary unavailable"}`)
					return
				}
				if name == "otto_git_pr_review" && r.URL.Path != "/api/v1/repos/repo/prs/-2" {
					t.Error(r.URL.Path)
				}
				io.WriteString(w, `{"title":"synthetic"}`)
			}))
			defer peer.Close()
			v, _, err := toolsRunData(context.Background(), privateToolsHTTP(t, peer), name, toolsValue(t, `{"repo_id":"repo","pr_number":" -2 ","story_id":"story"}`))
			if err != nil || calls != 2 {
				t.Fatalf("best effort changed: %v calls=%d", err, calls)
			}
			raw, _ := orderedjson.Marshal(v)
			want := `{"repo_id":"repo","pr_number":-2,"pull_request":{"title":"synthetic"},"reviews":[]}`
			if name == "otto_product_story" {
				want = `{"story_id":"story","story":{"title":"synthetic"},"inject":null}`
			}
			if string(raw) != want {
				t.Fatalf("synthetic result=%s", raw)
			}
		})
	}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		io.WriteString(w, `{"message":"primary denied"}`)
	}))
	defer peer.Close()
	_, _, err := toolsRunData(context.Background(), privateToolsHTTP(t, peer), "otto_product_story", toolsValue(t, `{"story_id":"s"}`))
	if err == nil || !strings.Contains(err.Error(), "primary denied") {
		t.Fatal(err)
	}
}
func TestToolsDataSourceValidationBeforeNetwork(t *testing.T) {
	for _, tc := range []struct{ name, args, want string }{
		{"otto_db_query", `{}`, "missing required string argument `connection_id`"},
		{"otto_db_children", `{"connection_id":"c"}`, "missing required string argument `path`"},
		{"otto_git_pr_review", `{"repo_id":"r","pr_number":1.0}`, "missing required integer argument `pr_number`"},
		{"unknown", `{}`, "unknown tool `unknown`"},
	} {
		_, _, err := toolsRunData(context.Background(), nil, tc.name, toolsValue(t, tc.args))
		if err == nil || err.Error() != tc.want {
			t.Fatalf("%s: %v", tc.name, err)
		}
	}
}
