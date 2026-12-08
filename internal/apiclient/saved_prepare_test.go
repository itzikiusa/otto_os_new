package apiclient

import (
	"encoding/json"
	"reflect"
	"testing"
)

// Original engine/tests.rs::apply_extras_settings_maps_onto_exec, including
// the untouched timeout case; additional malformed scalar cases retain as_u64.
func TestSavedSourceExtrasSettings(t *testing.T) {
	exec := requestToExecute(Request{Method: "GET", URL: "https://x.test", BodyMode: "none"})
	applyExtrasSettings(map[string]any{"settings": map[string]any{"timeout_ms": json.Number("1500"), "follow_redirects": false, "tls_verify": false}}, &exec)
	if exec.TimeoutMS == nil || *exec.TimeoutMS != 1500 {
		t.Fatal(exec.TimeoutMS)
	}
	if exec.FollowRedirects == nil || *exec.FollowRedirects {
		t.Fatal(exec.FollowRedirects)
	}
	if exec.VerifySSL == nil || *exec.VerifySSL {
		t.Fatal(exec.VerifySSL)
	}
	exec.TimeoutMS = nil
	applyExtrasSettings(map[string]any{}, &exec)
	if exec.TimeoutMS != nil {
		t.Fatal(exec.TimeoutMS)
	}
	for _, invalid := range []any{json.Number("-1"), json.Number("1.0"), json.Number("18446744073709551616"), "1500", true, nil} {
		applyExtrasSettings(map[string]any{"settings": map[string]any{"timeout_ms": invalid, "follow_redirects": "false", "tls_verify": 0}}, &exec)
		if exec.TimeoutMS != nil || *exec.FollowRedirects || *exec.VerifySSL {
			t.Fatal(invalid, exec)
		}
	}
}

func TestSavedSourceGraphQLValidationBeforeScripts(t *testing.T) {
	for _, extras := range []any{nil, map[string]any{}, map[string]any{"graphql_variables": " \n "}, map[string]any{"graphql_variables": 17}} {
		got, err := parseGraphQLVariables(extras)
		if err != nil || !reflect.DeepEqual(got, map[string]any{}) {
			t.Fatal(got, err)
		}
	}
	got, err := parseGraphQLVariables(map[string]any{"graphql_variables": `{"n":1,"present":null}`})
	if err != nil || got["n"] != json.Number("1") {
		t.Fatal(got, err)
	}
	if _, present := got["present"]; !present {
		t.Fatal("JSON null disappeared")
	}
	for text, want := range map[string]string{
		`[]`:        "GraphQL variables must be a JSON object",
		`null`:      "GraphQL variables must be a JSON object",
		`{"x":`:     "GraphQL variables must be a valid JSON object: EOF while parsing a value at line 1 column 5",
		`{"x":1} x`: "GraphQL variables must be a valid JSON object: trailing characters at line 1 column 9",
	} {
		_, err := parseGraphQLVariables(map[string]any{"graphql_variables": text})
		if err == nil || err.Error() != want {
			t.Fatal(text, err, want)
		}
	}
}

func TestSavedRequestConversionIsIndependentSnapshot(t *testing.T) {
	ssh := "ssh"
	saved := Request{Method: "PATCH", URL: "https://x.test", Headers: []any{map[string]any{"key": "a", "value": "b"}}, Query: []any{}, BodyMode: "json", Body: `{}`, Auth: map[string]any{"type": "none"}, SSHConnectionID: &ssh}
	exec := requestToExecute(saved)
	if exec.Method != saved.Method || exec.URL != saved.URL || exec.Body != saved.Body || exec.BodyMode != saved.BodyMode || !reflect.DeepEqual(exec.Query, saved.Query) || !reflect.DeepEqual(exec.Auth, saved.Auth) || exec.SSHConnectionID == nil || *exec.SSHConnectionID != ssh {
		t.Fatal(exec)
	}
	if exec.EnvironmentID != nil || exec.TimeoutMS != nil || exec.FollowRedirects != nil || exec.VerifySSL != nil || exec.Vars != nil || exec.ConfirmNewHost {
		t.Fatal(exec)
	}
	exec.Headers.([]any)[0].(map[string]any)["value"] = "changed"
	*exec.SSHConnectionID = "changed"
	if saved.Headers.([]any)[0].(map[string]any)["value"] != "b" || ssh != "ssh" {
		t.Fatal("mutated persisted snapshot")
	}
}
