package outward

import (
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSourceSelfCallBudgetsAndAmbiguousWriteTimeout(t *testing.T) {
	for _, tc := range []struct {
		tool, args string
		seconds    int64
	}{{"list_workflows", `{}`, 30}, {"api_execute", `{"timeout_ms":60000}`, 75}, {"api_execute", `{"timeout_ms":"999999"}`, 75}, {"api_execute", `{"timeout_ms":-1}`, 45}, {"api_run_automation", `{}`, 180}, {"k8s_logs", `{}`, 75}, {"create_issue", `{}`, 120}, {"merge_pr", `{}`, 90}, {"create_pr", `{}`, 60}} {
		if got := CallTimeout(tc.tool, sourceJSON(t, tc.args)); got != time.Duration(tc.seconds)*time.Second {
			t.Fatal(tc, got)
		}
	}
	msg := TimeoutError("create_issue", sourceJSON(t, `{"project_key":"OT","summary":"Fix login"}`), 120*time.Second)
	if !strings.HasPrefix(msg, "self-call: timed out after 120s") || !strings.Contains(msg, `"Fix login" in project OT`) || !strings.Contains(msg, "before retrying") {
		t.Fatal(msg)
	}
	if msg = TimeoutError("merge_pr", sourceJSON(t, `{"repo_id":"r1","number":7}`), 90*time.Second); !strings.Contains(msg, "PR #7 in repo r1") {
		t.Fatal(msg)
	}
	if msg = TimeoutError("list_prs", map[string]any{}, 30*time.Second); msg != "self-call: timed out after 30s" {
		t.Fatal(msg)
	}
}
func TestSourceStoredRequestMergePreservesOmittedAndExplicitNull(t *testing.T) {
	stored := sourceJSON(t, `{"headers":[{"key":"X-Tenant","value":"7"}],"query":[],"body_mode":"json","body":"data","collection_id":"c1","ssh_connection_id":null}`)
	args := sourceJSON(t, `{"url":"u2","headers":null}`)
	merged := MergeStoredRequest(args, stored).(map[string]any)
	if merged["url"] != "u2" || merged["headers"] != nil || merged["body"] != "data" {
		t.Fatal(merged)
	}
	if _, present := merged["ssh_connection_id"]; present {
		t.Fatal("stored null copied")
	}
	if _, present := args.(map[string]any)["body"]; present {
		t.Fatal("caller arguments mutated")
	}
	if !reflect.DeepEqual(MergeStoredRequest(nil, stored), nil) {
		t.Fatal("nonobject changed")
	}
}
func TestSourceSelfCallArgumentAndErrorShape(t *testing.T) {
	for _, tc := range [][2]string{{".", "%252E"}, {"..", "%252E%252E"}, {"...", "%252E%252E%252E"}, {"x/y?z", "x%2Fy%3Fz"}, {"é", "%C3%A9"}, {"a.b~", "a.b~"}} {
		if got := Segment(tc[0]); got != tc[1] {
			t.Fatal(tc, got)
		}
	}
	if _, err := ArgString(map[string]any{"content": ""}, "content"); err == nil {
		t.Fatal("empty accepted")
	}
	if value, err := ArgStringAllowEmpty(map[string]any{"content": ""}, "content"); err != nil || value != "" {
		t.Fatal(value, err)
	}
	if _, err := ArgStringAllowEmpty(map[string]any{}, "content"); err == nil {
		t.Fatal("missing content defaulted")
	}
	message := strings.Repeat("候", 4200)
	if got := SelfCallError(409, `{"message":"`+message+`"}`); got != "409 Conflict: "+strings.Repeat("候", 4000) {
		t.Fatal("message cap/status differs")
	}
	if got := SelfCallError(500, `{"message":null,"error":"secondary"}`); !strings.Contains(got, `{"message":null`) {
		t.Fatal("invented fallback past present null", got)
	}
	if got := ParseSelfOK(" \n "); !reflect.DeepEqual(got, map[string]any{"ok": true}) {
		t.Fatal(got)
	}
	if ParseSelfOK("malformed") != nil {
		t.Fatal("invalidJSON not null")
	}
	for _, code := range []string{"pending_grant", "no_ui_client", "invalid_args", "forbidden", "not_found"} {
		if UIErrorEnvelope(code, "fixture")["executed"] != false {
			t.Fatal(code)
		}
	}
	if UIErrorEnvelope("timeout", "fixture")["executed"] != true {
		t.Fatal("timeout evidence changed")
	}
}

func TestSourceOwnedValueCloneDoesNotAddJSONDepthLimit(t *testing.T) {
	var deep any = "leaf"
	for range 200 {
		deep = []any{deep}
	}
	args := map[string]any{"number": "7", "nested": deep}
	normalized := NormalizeArgs("get_pr", args)
	if normalized == nil || normalized["nested"] == nil {
		t.Fatal("in-memory Value clone imposed JSON depth limit")
	}
	merged := MergeStoredRequest(map[string]any{}, map[string]any{"headers": deep}).(map[string]any)
	if merged["headers"] == nil {
		t.Fatal("stored Value clone imposed JSON depth limit")
	}
}
