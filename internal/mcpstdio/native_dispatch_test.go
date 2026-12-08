package mcpstdio

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func TestToolsNativeSourceResolutionOrderAndScopedWrites(t *testing.T) {
	paths := []string{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.RequestURI())
		raw, _ := io.ReadAll(r.Body)
		switch {
		case strings.Contains(r.URL.Path, "/refs/resolve"):
			io.WriteString(w, `{"id":"canonical-cluster"}`)
		case r.URL.Path == "/api/v1/mcp/otto-tools/invoke":
			want := `{"tool":"otto.k8s_action","arguments":{"cluster_id":"canonical-cluster","action":"restart","kind":"deployment","namespace":"ns","name":"app","params":{"replicas":2}},"wait_seconds":15}`
			if string(raw) != want {
				t.Errorf("governed canonical arguments %s", raw)
			}
			io.WriteString(w, `{"decision":"pending_approval","approval_id":"a"}`)
		default:
			t.Error("unexpected endpoint")
			w.WriteHeader(500)
		}
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	v, _, err := toolsRunNative(context.Background(), h, "k8s_action", toolsValue(t, `{"cluster_id":"Friendly","action":"restart","kind":"deployment","namespace":"ns","name":"app","params":{"replicas":2}}`))
	if err != nil || len(paths) != 2 {
		t.Fatalf("source order %v %v", paths, err)
	}
	if serverString(v, "decision") != "pending_approval" {
		t.Fatal("pending envelope dropped")
	}
}
func TestToolsNativeSourceTwinDeleteAndAssistantBinding(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		switch r.Method {
		case "DELETE":
			if !strings.Contains(r.URL.Path, "/vault/") {
				t.Error(r.URL)
			}
			w.WriteHeader(204)
		case "POST":
			if r.URL.Path != "/api/v1/assistant/agent/remember" || string(raw) != `{"z":1,"session_id":"native-session"}` {
				t.Errorf("assistant scoped body %s %s", r.URL, raw)
			}
			io.WriteString(w, `{"ok":true}`)
		default:
			t.Error("unexpected request")
		}
	}))
	defer peer.Close()
	h := privateToolsHTTP(t, peer)
	h.creds.workspaceID = ptrString("ws")
	value, _, err := toolsRunNative(context.Background(), h, "otto_vault_delete", toolsValue(t, `{"vault_id":1,"path":"note.md"}`))
	if err != nil {
		t.Fatal(err)
	}
	raw, _ := orderedjson.Marshal(value)
	if string(raw) != `{"ok":true,"trashed":"note.md"}` {
		t.Fatal(string(raw))
	}
	_, _, err = toolsRunNative(context.Background(), h, "assistant_remember", toolsValue(t, `{"z":1,"session_id":"spoof"}`))
	if err != nil {
		t.Fatal(err)
	}
}
func TestToolsNativeSourceSwarmAthenaAndReadBindings(t *testing.T) {
	cases := []struct{ name, args, method, path, body string }{
		{"swarm_create_task", `{"project_id":"p","title":"T","priority":"high","description":"","assignee_agent_id":1}`, "POST", "/swarm/projects/p/tasks", `{"title":"T","priority":"high"}`},
		{"swarm_update_task", `{"task_id":"t","description":"D","title":"T","status":"done"}`, "PATCH", "/swarm/tasks/t", `{"status":"done","title":"T","description":"D"}`},
		{"swarm_run_task", `{"task_id":"t"}`, "POST", "/swarm/tasks/t/run", `{}`},
		{"swarm_stop_run", `{"run_id":"r"}`, "POST", "/swarm/runs/r/stop", `{}`},
		{"aws_athena_query", `{"account_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV","sql":"SELECT 1","database":"d","region":"r"}`, "POST", "/aws/accounts/01ARZ3NDEKTSV4RRFFQ69G5FAV/athena/query?region=r", `{"sql":"SELECT 1","database":"d"}`},
		{"otto_list_workspaces", `{}`, "GET", "/refs/directory?kind=workspace&prefer_workspace_id=ws", ""},
		{"otto_list_sessions", `{"workspace_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV"}`, "GET", "/workspaces/01ARZ3NDEKTSV4RRFFQ69G5FAV/sessions", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, _ := io.ReadAll(r.Body)
				if r.Method != tc.method || r.URL.RequestURI() != "/api/v1"+tc.path || string(raw) != tc.body {
					t.Errorf("source dispatch %s %s %s", r.Method, r.URL, raw)
				}
				io.WriteString(w, `[]`)
			}))
			defer peer.Close()
			h := privateToolsHTTP(t, peer)
			h.creds.workspaceID = ptrString("ws")
			_, _, err := toolsRunNative(context.Background(), h, tc.name, toolsValue(t, tc.args))
			if err != nil {
				t.Fatal(err)
			}
		})
	}
}
func TestToolsNativeSourceLogsAndUnknown(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() != "/api/v1/k8s/clusters/01ARZ3NDEKTSV4RRFFQ69G5FAV/pods/ns/pod/logs?tail=4&timestamps=true" {
			t.Error(r.URL)
		}
		io.WriteString(w, "one\r\ntwo\n")
	}))
	defer peer.Close()
	v, rows, err := toolsRunNative(context.Background(), privateToolsHTTP(t, peer), "k8s_logs", toolsValue(t, `{"cluster_id":"01ARZ3NDEKTSV4RRFFQ69G5FAV","namespace":"ns","pod":"pod","tail":4,"timestamps":true,"follow":true}`))
	if err != nil || rows == nil || *rows != 2 || serverString(v, "text") != "one\r\ntwo\n" {
		t.Fatalf("text result rows%v err%v", rows, err)
	}
	_, _, err = toolsRunNative(context.Background(), privateToolsHTTP(t, peer), "unknown", toolsValue(t, `{}`))
	if err == nil || err.Error() != "unknown tool `unknown`" {
		t.Fatal(err)
	}
}
func TestToolsNativeSourceTaskDropAfterRealRepoLookup(t *testing.T) {
	calls := 0
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path != "/api/v1/git/repos/resolve" {
			t.Error(r.URL)
		}
		io.WriteString(w, `{"repo":{"id":"canonical"}}`)
	}))
	defer peer.Close()
	_, _, err := toolsRunNative(context.Background(), privateToolsHTTP(t, peer), "otto_comment_pr", []any{})
	if !isSourceTaskDrop(err) || calls != 1 {
		t.Fatalf("task-drop after lookup calls%d err%v", calls, err)
	}
}
