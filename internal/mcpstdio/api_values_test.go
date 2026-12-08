package mcpstdio

import (
	"otto/internal/orderedjson"
	"testing"
)

// Source named tests merge_upsert_overlays_args_on_curl_and_omits_auth_when_absent,
// merge_upsert_on_update_keeps_every_omitted_stored_field and pick_by_name… .
func TestToolsAPIMergeSourceOverlayAndStoredFields(t *testing.T) {
	parsed := toolsValue(t, `{"method":"POST","url":"https://parsed.example/items","headers":[{"key":"accept","value":"application/json"}],"query":[{"key":"page","value":"1"}],"body_mode":"json","body":"curl","auth":{"type":"bearer","token":"synthetic"}}`)
	merged := toolsMergeUpsert(toolsValue(t, `{"name":"Items","method":"PUT","url":"https://explicit.example/items","body":"args","collection_id":"c1","docs_md":"Item docs"}`), parsed, nil)
	raw, _ := orderedjson.Marshal(merged)
	want := `{"method":"PUT","url":"https://explicit.example/items","headers":[{"key":"accept","value":"application/json"}],"query":[{"key":"page","value":"1"}],"body_mode":"json","body":"args","auth":{"type":"bearer","token":"synthetic"},"name":"Items","collection_id":"c1","extras":{"v":1,"docs_md":"Item docs"}}`
	if string(raw) != want {
		t.Fatalf("source explicit/curl overlay %s", raw)
	}
	minimal := toolsMergeUpsert(toolsValue(t, `{"name":"Health","url":"/health"}`), nil, nil)
	if serverString(minimal, "method") != "GET" || serverString(minimal, "body_mode") != "none" {
		t.Fatal("create defaults differ")
	}
	for _, key := range []string{"auth", "extras"} {
		if _, ok := serverField(minimal, key); ok {
			t.Fatal("absent field was synthesized")
		}
	}
	stored := toolsValue(t, `{"id":"q1","name":"Create order","method":"POST","url":"{{base}}/orders","headers":[{"key":"X-Tenant","value":"7","enabled":true}],"query":[],"body_mode":"json","body":"payload","collection_id":"c9","ssh_connection_id":null,"auth":{"type":"bearer","token":"__keychain__"},"extras":{"v":1,"scripts":{"pre":"x()"}}}`)
	merged = toolsMergeUpsert(toolsValue(t, `{"url":"{{base}}/v2/orders","docs_md":"Docs"}`), nil, stored)
	raw, _ = orderedjson.Marshal(merged)
	want = `{"name":"Create order","method":"POST","url":"{{base}}/v2/orders","headers":[{"key":"X-Tenant","value":"7","enabled":true}],"query":[],"body_mode":"json","body":"payload","collection_id":"c9","extras":{"v":1,"scripts":{"pre":"x()"},"docs_md":"Docs"}}`
	if string(raw) != want {
		t.Fatalf("source stored overlay %s", raw)
	}
	if serverString(serverValue(stored, "extras"), "docs_md") != "" {
		t.Fatal("borrowed stored row mutated")
	}
}
func TestToolsAPIPickByNameASCIIOnlyAndAmbiguity(t *testing.T) {
	for _, tc := range []struct{ rows, name, wantID, wantError string }{
		{`[{"id":"r1","name":"Login"},{"id":"r2","name":"Health"}]`, "login", "r1", ""},
		{`[]`, "missing", "", "no request named 'missing'"},
		{`[{"id":"r1","name":"Login"},{"id":"r3","name":"LOGIN"}]`, "login", "", "ambiguous request 'login': r1, r3"},
		{`[{"name":"Login"},{"id":"r3","name":"LOGIN"}]`, "login", "", "ambiguous request 'login': <missing id>, r3"},
		{`[{"id":"a","name":"ÉCHO"}]`, "écho", "", "no request named 'écho'"},
	} {
		rows := toolsValue(t, tc.rows).([]any)
		value, err := toolsPickByName(rows, tc.name, "request")
		if tc.wantError != "" {
			if err == nil || err.Error() != tc.wantError {
				t.Fatal(err)
			}
		} else if err != nil || serverString(value, "id") != tc.wantID {
			t.Fatal("source name match differs")
		}
	}
}
func TestToolsAPIOverrideVarsPreservesSourceFieldOrder(t *testing.T) {
	for _, tc := range []struct{ raw, want string }{{`null`, "argument `vars` must be an object"}, {`{"z":"{{first}}","a":"{{second}}"}`, "vars override 'z' must not contain '{{'"}, {`{"nested":{"x":"{{ignored}}"},"number":1}`, ""}} {
		err := toolsCheckOverrideVars(toolsValue(t, tc.raw))
		if tc.want == "" {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || err.Error() != tc.want {
			t.Fatal(err)
		}
	}
	v := toolsMergeUpsert(toolsValue(t, `{"method":null,"extras":{"z":2},"docs_md":null}`), nil, nil)
	raw, _ := orderedjson.Marshal(v)
	if string(raw) != `{"method":null,"body_mode":"none","extras":{"z":2,"v":1,"docs_md":null}}` {
		t.Fatal(string(raw))
	}
}
