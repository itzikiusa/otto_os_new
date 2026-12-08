package apiclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestStepActualHTTPAssertionsExtractionAndChainedSend(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		sends.Add(1)
		if q.URL.Path == "/second" && q.Header.Get("X-Token") != "t-1" {
			t.Error(q.Header)
		}
		w.Header().Set("X-Request-Id", "r-9")
		_, _ = io.WriteString(w, `{"data":{"token":"t-1"}}`)
	}))
	defer server.Close()
	first, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "First", Method: "GET", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	second, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Second", Method: "GET", URL: server.URL + "/second", Headers: []any{map[string]any{"key": "X-Token", "value": "{{token}}"}}})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	vars := map[string]any{}
	step := map[string]any{"request_id": first.ID, "assertions": []any{map[string]any{"kind": "status", "op": "eq", "value": 200}}, "extract": []any{map[string]any{"var": "token", "path": "$.data.token"}, map[string]any{"var": "missing", "path": "$.absent"}}}
	result, err := e.runStep(ctx, "w1", step, vars, nil, "alice", nil)
	if err != nil || result.OK || result.Error != nil || result.Status == nil || *result.Status != 200 || vars["token"] != "t-1" {
		t.Fatal(result, vars, err)
	}
	assertions := result.Assertions.([]any)
	if len(assertions) != 2 || assertions[0].(map[string]any)["passed"] != true || assertions[1].(map[string]any)["desc"] != "Save {{missing}} from $.absent: not found" {
		t.Fatal(assertions)
	}
	result, err = e.runStep(ctx, "w1", map[string]any{"request_id": second.ID}, vars, &second, "alice", nil)
	if err != nil || !result.OK || sends.Load() != 2 {
		t.Fatal(result, err, sends.Load())
	}
}

func TestStepAgentBindingUsesOriginalEnvironmentHumanRunMayRetarget(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { sends.Add(1); _, _ = io.WriteString(w, "ok") }))
	defer server.Close()
	vault := &memorySecrets{values: map[string]string{}}
	keys := []string{"TOKEN"}
	env, err := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{Name: "Env", Variables: map[string]any{"base": server.URL}, SecretKeys: &keys, SecretValues: map[string]string{"TOKEN": "synthetic-token"}}, vault)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Known", Method: "GET", URL: "{{base}}", Headers: []any{map[string]any{"key": "Authorization", "value": "Bearer {{TOKEN}}"}}})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, vault)
	vars, _, blob, err := r.environmentState(ctx, "w1", &env.ID, true, e)
	if err != nil {
		t.Fatal(err)
	}
	binding, err := e.stepBinding(ctx, "w1", true, vars, &env, blob)
	if err != nil {
		t.Fatal(err)
	}
	vars["base"] = strings.Replace(server.URL, "127.0.0.1", "localhost", 1)
	step := map[string]any{"request_id": saved.ID}
	result, err := e.runStep(ctx, "w1", step, vars, &saved, "alice", binding)
	if err != nil || result.Error == nil || !strings.Contains(*result.Error, "a person must send it") || sends.Load() != 0 {
		t.Fatal(result, err, sends.Load())
	}
	human, err := e.stepBinding(ctx, "w1", false, vars, &env, blob)
	if err != nil || human == nil || human.enforce || human.envBlob["TOKEN"] != "synthetic-token" {
		t.Fatal(human, err)
	}
	if got := newScriptSecrets(vars, human.envBlob, human.secretKeys).scriptVars(vars)["TOKEN"]; got != "{{TOKEN}}" {
		t.Fatalf("human automation binding failed to mask Keychain secret for scripts: got %q", got)
	}
	result, err = e.runStep(ctx, "w1", step, vars, &saved, "alice", human)
	if err != nil || !result.OK || sends.Load() != 1 {
		t.Fatal(result, err, sends.Load())
	}
}

func TestStepHumanBindingBlocksCrossHostEnvSecretRedirect(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var foreignHits atomic.Int32
	foreign := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		foreignHits.Add(1)
		_, _ = io.WriteString(w, "foreign")
	}))
	defer foreign.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		http.Redirect(w, q, foreign.URL+"/leak", http.StatusFound)
	}))
	defer origin.Close()

	vault := &memorySecrets{values: map[string]string{}}
	keys := []string{"API_TOKEN"}
	env, err := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{
		Name:         "Env",
		Variables:    map[string]any{"base": origin.URL},
		SecretKeys:   &keys,
		SecretValues: map[string]string{"API_TOKEN": "kc-human-step-secret-99"},
	}, vault)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{
		Name:    "RedirectSecret",
		Method:  "GET",
		URL:     "{{base}}/start",
		Headers: []any{map[string]any{"key": "X-API-Key", "value": "{{API_TOKEN}}"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, vault)
	vars, _, blob, err := r.environmentState(ctx, "w1", &env.ID, true, e)
	if err != nil {
		t.Fatal(err)
	}
	human, err := e.stepBinding(ctx, "w1", false, vars, &env, blob)
	if err != nil || human == nil || human.enforce {
		t.Fatal(human, err)
	}
	result, err := e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, vars, &saved, "alice", human)
	if err != nil || !result.OK || result.Status == nil || *result.Status != http.StatusFound || foreignHits.Load() != 0 {
		t.Fatalf("human automation step followed cross-host redirect carrying env secret: result=%+v err=%v foreignHits=%d", result, err, foreignHits.Load())
	}
}

func TestStepForeignSameWorkspaceAuthAndRegexInfrastructureDoNotSucceed(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { sends.Add(1); _, _ = io.WriteString(w, "value") }))
	defer server.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "A", Method: "GET", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	saved.Auth = map[string]any{"type": "bearer", "token": map[string]any{"$secret": RequestSecretRef("other-request")}}
	result, err := e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, map[string]any{}, &saved, "alice", nil)
	if err != nil || result.Error == nil || *result.Error != "auth member 'token' references a secret outside this workspace" || sends.Load() != 0 {
		t.Fatal(result, err, sends.Load())
	}
	saved.Auth = nil
	_, err = e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID, "assertions": []any{map[string]any{"kind": "body_text", "op": "matches", "value": ".*"}}}, map[string]any{}, &saved, "alice", nil)
	if !errors.Is(err, ErrRegexUnavailable) || sends.Load() != 1 {
		t.Fatal("matcher failure must propagate", err, sends.Load())
	}
}

func TestStepMissingVariablesAndEarlySourceErrorOrder(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { sends.Add(1) }))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Missing", Method: "GET", URL: server.URL + "/{{missing}}"})
	if err != nil {
		t.Fatal(err)
	}
	result, err := e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, map[string]any{}, nil, "alice", nil)
	if err != nil || result.Error == nil || !strings.HasPrefix(*result.Error, "Not sent: no value for {{missing}}") || sends.Load() != 0 {
		t.Fatal(result, err, sends.Load())
	}
	ssh := "unconfigured"
	saved.SSHConnectionID = &ssh
	saved.Extras = map[string]any{"transport": "grpc", "scripts": map[string]any{"pre": "throw 1"}}
	result, err = e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, map[string]any{}, &saved, "alice", nil)
	if err != nil || result.Error == nil || *result.Error != "SSH tunnel provider is not configured" || sends.Load() != 0 {
		t.Fatal(result, err, sends.Load())
	}
	saved.SSHConnectionID = nil
	result, err = e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, map[string]any{}, &saved, "alice", nil)
	if err != nil || result.Error == nil || *result.Error != "'grpc' requests are not runnable in automations (HTTP only)" {
		t.Fatal(result, err)
	}
	result, err = e.runStep(ctx, "w1", map[string]any{}, map[string]any{}, nil, "alice", nil)
	if err != nil || result.Error == nil || *result.Error != "step is missing request_id" || result.Name != "" {
		t.Fatal(result, err)
	}
}
