package apiclient

import (
	"reflect"
	"testing"
)

// Source engine/tests.rs::extraction_misses_are_reported_and_headers_status_extract.
func TestStepsSourceExtractionMissesHeadersStatus(t *testing.T) {
	status := uint16(201)
	outcome := StepOutcome{Status: &status, DurationMS: 1, Body: map[string]any{"data": map[string]any{"token": "t-1"}}, Headers: []any{map[string]any{"key": "X-Request-Id", "value": "r-9"}}}
	step := map[string]any{"extract": []any{
		map[string]any{"var": "token", "path": "$.data.token"},
		map[string]any{"var": "rid", "path": "header:x-request-id"},
		map[string]any{"var": "code", "path": "status"},
		map[string]any{"var": "gone", "path": "$.data.nope"},
	}}
	vars := map[string]any{}
	misses := applyExtractions(step, outcome, vars)
	if vars["token"] != "t-1" {
		t.Fatal(vars)
	}
	if vars["rid"] != "r-9" {
		t.Fatal(vars)
	}
	if vars["code"] != uint16(201) {
		t.Fatal(vars)
	}
	if _, present := vars["gone"]; present {
		t.Fatal(vars)
	}
	if !reflect.DeepEqual(misses, []string{"Save {{gone}} from $.data.nope: not found"}) {
		t.Fatal(misses)
	}
}

// Source unresolved_placeholders_are_found_where_the_step_would_send_them.
func TestStepsSourceUnresolvedSendSurfaces(t *testing.T) {
	vars := map[string]any{"host": "api.test"}
	exec := ExecuteRequest{URL: "https://{{host}}/x?id={{id}}", BodyMode: "json", Body: `{"note":"{{ }}","id":"{{id}}"}`,
		Headers: []any{map[string]any{"key": "Authorization", "value": "Bearer {{token}}"}, map[string]any{"key": "X-Off", "value": "{{off}}", "enabled": false}, map[string]any{"key": "X-Id", "value": "{{$guid}}"}},
		Auth:    map[string]any{"type": "basic", "username": "{{user}}", "password": "x"},
	}
	if got := unresolvedPlaceholders(exec, vars); !reflect.DeepEqual(got, []string{"id", "token", "user"}) {
		t.Fatal(got)
	}
	vars["id"], vars["token"], vars["user"] = 7, "t", "u"
	if got := unresolvedPlaceholders(exec, vars); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestStepsSourceEncodedFormMissingAndUnicodeIdentifiers(t *testing.T) {
	exec := ExecuteRequest{URL: "https://new.test", BodyMode: "form", Body: "token=%7B%7Btoken%7D%7D"}
	if !usesEnvironmentSecret(exec, map[string]any{"token": "secret"}, map[string]string{"token": "secret"}, []string{"token"}) {
		t.Fatal("encoded form lost source stored-secret usage binding")
	}
	if got := unresolvedPlaceholders(exec, map[string]any{}); !reflect.DeepEqual(got, []string{"token"}) {
		t.Fatal(got)
	}
	exec.Body = "x=%7B%7B%C3%A9%7D%7D&y=%7B%7Ba%CC%81%7D%7D&z=%7B%7Bmissing%20word%7D%7D"
	if got := unresolvedPlaceholders(exec, map[string]any{}); !reflect.DeepEqual(got, []string{"é"}) {
		t.Fatal(got)
	}
}

func TestStepsSourceExtractionPresentNullAndMissingRetainsOldValue(t *testing.T) {
	vars := map[string]any{"old": "keep", "null": "replace"}
	step := map[string]any{"extract": []any{map[string]any{"var": "", "path": "missing"}, map[string]any{"var": "null", "path": "$.null"}, map[string]any{"var": "old", "path": " status "}}}
	misses := applyExtractions(step, StepOutcome{Body: map[string]any{"null": nil}}, vars)
	if vars["old"] != "keep" || vars["null"] != nil || !reflect.DeepEqual(misses, []string{"Save {{old}} from  status : not found"}) {
		t.Fatal(vars, misses)
	}
}
