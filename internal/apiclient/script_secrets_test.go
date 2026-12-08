package apiclient

import (
	"encoding/json"
	"otto/internal/apiclient/scripts"
	"strings"
	"testing"
)

func TestScriptSecretsMasksPlaceholdersRefusesComputedPreAndRestoresAuthorizedValues(t *testing.T) {
	const realSecret = "kc-real-secret-value-99"
	envBlob := map[string]string{"API_KEY": realSecret, "OTHER_SECRET": "overridden-in-blob"}
	secretKeys := []string{"API_KEY", "OTHER_SECRET"}
	vars := map[string]any{
		"API_KEY":      realSecret,
		"OTHER_SECRET": "runtime-override",
		"BASE_URL":     "http://127.0.0.1:8080",
	}

	mask := newScriptSecrets(vars, envBlob, secretKeys)
	masked := mask.scriptVars(vars)
	if masked["API_KEY"] != "{{API_KEY}}" {
		t.Fatalf("expected placeholder for Keychain secret, got %q", masked["API_KEY"])
	}
	if masked["OTHER_SECRET"] != "runtime-override" || masked["BASE_URL"] != "http://127.0.0.1:8080" {
		t.Fatalf("unexpected non-secret masking: %+v", masked)
	}

	before := scripts.Request{Method: "GET", URL: "http://127.0.0.1:8080/items", Headers: json.RawMessage(`[]`), Body: ""}

	// 1. Pre-script that computes with secret placeholder without keeping {{API_KEY}} intact is refused.
	computedOut := scripts.Outcome{
		Vars:    map[string]string{"API_KEY": "{{API_KEY}}", "BASE_URL": "http://127.0.0.1:8080"},
		Request: &scripts.Request{Method: "GET", URL: before.URL, Headers: json.RawMessage(`[{"key":"X-Sig","value":"deadbeef","enabled":true}]`), Body: ""},
	}
	exec := ExecuteRequest{Method: before.Method, URL: before.URL, Headers: []any{}}
	err := applyPreScriptOutcome(`pm.request.headers.add({key:'X-Sig',value:hmac(pm.environment.get('API_KEY'))});`, before, &exec, vars, computedOut, mask)
	if err == nil || !strings.Contains(err.Error(), "computes with secret 'API_KEY'") {
		t.Fatalf("expected refusal when pre-script computes with secret, got %v", err)
	}

	// 2. Pre-script that places {{API_KEY}} intact into header succeeds and restores authorized Keychain value.
	validOut := scripts.Outcome{
		Vars: map[string]string{
			"API_KEY":      "{{API_KEY}}",
			"OTHER_SECRET": "runtime-override",
			"BASE_URL":     "http://127.0.0.1:8080",
			"TRACE_ID":     "req-42",
		},
		Request: &scripts.Request{Method: "GET", URL: before.URL, Headers: json.RawMessage(`[{"key":"X-Key","value":"{{API_KEY}}","enabled":true}]`), Body: ""},
	}
	if err := applyPreScriptOutcome(`pm.request.headers.add({key:'X-Key',value:pm.environment.get('API_KEY')});`, before, &exec, vars, validOut, mask); err != nil {
		t.Fatalf("unexpected refusal for intact placeholder: %v", err)
	}
	if vars["API_KEY"] != realSecret || vars["TRACE_ID"] != "req-42" {
		t.Fatalf("authorized Keychain secret was not restored after pre-script: %+v", vars)
	}
	if validOut.Vars["API_KEY"] != "{{API_KEY}}" {
		t.Fatalf("applyPreScriptOutcome leaked raw Keychain secret into outcome.Vars: %+v", validOut.Vars)
	}

	// 3. Post-script restores untouched Keychain secret, respects explicit overwrite, and skips merge on error.
	postOK := scripts.Outcome{
		Vars: map[string]string{
			"API_KEY":      "{{API_KEY}}",
			"OTHER_SECRET": "script-replaced",
			"BASE_URL":     "http://127.0.0.1:8080",
		},
	}
	applyPostScriptOutcome(vars, postOK, mask)
	if vars["API_KEY"] != realSecret || vars["OTHER_SECRET"] != "script-replaced" {
		t.Fatalf("post-script restore mismatch: %+v", vars)
	}
	if postOK.Vars["API_KEY"] != "{{API_KEY}}" {
		t.Fatalf("applyPostScriptOutcome leaked raw Keychain secret into outcome.Vars: %+v", postOK.Vars)
	}

	boom := "post failed"
	postErr := scripts.Outcome{
		Error: &boom,
		Vars:  map[string]string{"API_KEY": "corrupted"},
	}
	applyPostScriptOutcome(vars, postErr, mask)
	if vars["API_KEY"] != realSecret {
		t.Fatalf("failed post-script mutated vars: %+v", vars)
	}
}

func TestScriptSecretsGuardIgnoresHeaderWhitespaceAndPreservesExecOnDecodeError(t *testing.T) {
	const realSecret = "kc-guard-secret-77"
	envBlob := map[string]string{"API_KEY": realSecret}
	vars := map[string]any{"API_KEY": realSecret}
	mask := newScriptSecrets(vars, envBlob, []string{"API_KEY"})

	before := scripts.Request{
		Method:  "GET",
		URL:     "http://127.0.0.1:8080/items",
		Headers: json.RawMessage(`[ { "key": "Accept", "value": "application/json", "enabled": true } ]`),
		Body:    "",
	}
	guardOut := scripts.Outcome{
		Vars: map[string]string{"API_KEY": "{{API_KEY}}"},
		Request: &scripts.Request{
			Method:  "GET",
			URL:     before.URL,
			Headers: json.RawMessage(`[{"key":"Accept","value":"application/json","enabled":true}]`),
			Body:    "",
		},
	}
	exec := ExecuteRequest{Method: before.Method, URL: before.URL, Body: "orig"}
	if err := applyPreScriptOutcome(`if (!pm.environment.get('API_KEY')) throw new Error('missing');`, before, &exec, vars, guardOut, mask); err != nil {
		t.Fatalf("guard-only pre-script rejected due to header JSON whitespace: %v", err)
	}
	if guardOut.Vars["API_KEY"] != "{{API_KEY}}" || vars["API_KEY"] != realSecret {
		t.Fatalf("unexpected vars state after guard pre-script: out=%+v vars=%+v", guardOut.Vars, vars)
	}

	// Malformed mutated headers must not partially overwrite exec.Method/URL/Body or vars.
	badExec := ExecuteRequest{Method: "GET", URL: before.URL, Body: "orig"}
	badVars := map[string]any{"API_KEY": realSecret}
	badOut := scripts.Outcome{
		Vars: map[string]string{"API_KEY": "{{API_KEY}}", "EXTRA": "should-not-commit"},
		Request: &scripts.Request{
			Method:  "POST",
			URL:     "http://127.0.0.1:8080/mutated",
			Headers: json.RawMessage(`{invalid`),
			Body:    "mutated",
		},
	}
	if err := applyPreScriptOutcome(`pm.request.method='POST';`, before, &badExec, badVars, badOut, mask); err == nil {
		t.Fatal("expected header decode error")
	}
	if badExec.Method != "GET" || badExec.URL != before.URL || badExec.Body != "orig" {
		t.Fatalf("exec partially mutated on header decode failure: %+v", badExec)
	}
	if _, leaked := badVars["EXTRA"]; leaked || badVars["API_KEY"] != realSecret {
		t.Fatalf("vars mutated on header decode failure: %+v", badVars)
	}
}
