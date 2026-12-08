package mcpstdio

import (
	"os"
	"reflect"
	"strings"
	"testing"

	"otto/internal/orderedjson"
)

func TestToolsTwinRouteOriginalDispatchRequestSnapshot(t *testing.T) {
	raw, err := os.ReadFile("testdata/twin-dispatch-source-snapshot.json")
	if err != nil {
		t.Fatal(err)
	}
	snapshot := toolsValue(t, string(raw)).(*orderedjson.Object)
	rows, err := routingRows("routed_twins")
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, row := range rows {
		tuple := row.([]any)
		names[tuple[0].(string)] = true
	}
	checked := 0
	covered := map[string]bool{}
	snapshot.Range(func(key string, record any) bool {
		name, _, _ := strings.Cut(key, " ")
		if !names[name] {
			return true
		}
		t.Run(key, func(t *testing.T) {
			args := orderedjson.Clone(serverValue(record, "args"))
			if name == "otto_list_prs" || name == "otto_get_pr" || name == "otto_comment_pr" {
				args.(*orderedjson.Object).Set("repo_id", "01ARZ3NDEKTSV4RRFFQ69G5REP")
			}
			ws := "ws-test"
			if name == "otto_list_sessions" || name == "otto_list_improvement_runs" || name == "otto_list_improvement_edits" || strings.HasPrefix(name, "otto_vault_") {
				if value := serverString(args, "workspace_id"); value != "" {
					ws = value
				}
			}
			call, err := toolsTwinRoute(name, args, &ws, ptrString("sess-test"))
			if err != nil {
				t.Fatal(err)
			}
			if call == nil {
				t.Fatal("routed twin missing")
			}
			requests := serverValue(record, "requests").([]any)
			if len(requests) != 1 {
				t.Fatalf("source requests=%d", len(requests))
			}
			request := requests[0].([]any)
			if call.method != request[0] || call.path != request[1] {
				t.Errorf("route %s %s want %s %s", call.method, call.path, request[0], request[1])
			}
			if !reflect.DeepEqual(normalizedCatalogShape(t, call.body), normalizedCatalogShape(t, request[2])) {
				t.Errorf("synthetic source body differs for %s", name)
			}
		})
		checked++
		covered[name] = true
		return true
	})
	if checked < 30 || len(covered) != 30 {
		t.Fatalf("routed cases=%d coverage=%d want30bindings", checked, len(covered))
	}
}
func TestToolsTwinRouteSourceStringGuardsAndSessionBinding(t *testing.T) {
	for _, tc := range []struct{ name, args, want string }{
		{"otto_vault_write", `{"vault_id":3,"path":"a","content":"x","if_hash":7}`, "argument `if_hash` must be a string"},
		{"otto_get_session", `{"session_id":7}`, "argument `session_id` must be a string"},
		{"otto_get_pr", `{"repo_id":"r","number":null,"pr_number":7}`, "argument `number` must be a number"},
		{"otto_send_message", `{"session_id":"s"}`, "missing required string argument `text`"},
	} {
		_, err := toolsTwinRoute(tc.name, toolsValue(t, tc.args), ptrString("ws"), nil)
		if err == nil || err.Error() != tc.want {
			t.Fatalf("%s error%v", tc.name, err)
		}
	}
	call, err := toolsTwinRoute("otto_room_post", toolsValue(t, `{"room_id":"r","text":"hello","session_id":"spoof"}`), ptrString("ws"), ptrString("actual"))
	if err != nil {
		t.Fatal(err)
	}
	if serverString(call.body, "session_id") != "actual" {
		t.Fatal("native room must stamp actual session")
	}
	call, err = toolsTwinRoute("otto_room_post", toolsValue(t, `{"room_id":"r","text":"hello","session_id":"spoof"}`), ptrString("ws"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, present := serverField(call.body, "session_id"); present {
		t.Fatal("no context must remove spoofed session")
	}
	if _, err := toolsTwinRoute("otto_open_session", toolsValue(t, `{"provider":"claude","workspace_id":"spoof"}`), nil, nil); err == nil || err.Error() != "no workspace context (OTTO_WORKSPACE_ID unset)" {
		t.Fatalf("workspace write authority %v", err)
	}
}
