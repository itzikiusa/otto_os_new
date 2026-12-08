//go:build apiclientscripts

package apiclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"otto/internal/apiclient/scripts"
	"otto/internal/events"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

// Root-only actual execution gate. There is no default daemon/helper/profile,
// build, download or unconfined fallback. The mandatory hash binds this gate
// to root's already measured/distributed helper, not an installed source app.
func savedActualExecutor(t *testing.T, r *Repository, vault *memorySecrets) *Executor {
	t.Helper()
	path, want := os.Getenv("OTTO_API_SCRIPT_BINARY"), os.Getenv("OTTO_API_SCRIPT_SHA256")
	if !filepath.IsAbs(path) || len(want) != 64 {
		t.Fatal("explicit owned OTTO_API_SCRIPT_BINARY and SHA256 required")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.New()
	_, err = io.Copy(hash, file)
	_ = file.Close()
	if err != nil || hex.EncodeToString(hash.Sum(nil)) != want {
		t.Fatal("owned helper hash mismatch", err)
	}
	runner, err := scripts.NewConfined(scripts.ConfinedOptions{Executable: path, TemporaryDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = runner.Close() })
	bus, err := events.NewBus(events.DefaultCapacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	executor, err := NewExecutorWithOptions(r, vault, bus, ExecutorOptions{Scripts: runner})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = executor.Close() })
	return executor
}

func TestActualConfinedSavedPreMutationRequiresConfirmation(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var sends atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		sends.Add(1)
		if q.Method != "POST" {
			t.Error(q.Method)
		}
		_, _ = io.WriteString(w, "ok")
	}))
	defer peer.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Mutated", Method: "GET", URL: peer.URL, Extras: map[string]any{"scripts": map[string]any{"pre": "pm.request.method='POST';"}}})
	if err != nil {
		t.Fatal(err)
	}
	e := savedActualExecutor(t, r, &memorySecrets{values: map[string]string{}})
	_, err = e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{})
	if err == nil || !strings.Contains(err.Error(), "needs_confirm=method: POST") || sends.Load() != 0 {
		t.Fatal(err, sends.Load())
	}
	result, err := e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{Confirm: true})
	if err != nil || result.Resolved.Method != "POST" || sends.Load() != 1 {
		t.Fatal(result, err, sends.Load())
	}
}

func TestActualConfinedSavedRetargetKeepsSecretHumanConfirmation(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var sends atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		sends.Add(1)
		if q.Header.Get("Authorization") != "Bearer synthetic-token" {
			t.Error(q.Header)
		}
		_, _ = io.WriteString(w, "synthetic-token")
	}))
	defer peer.Close()
	target := strings.Replace(peer.URL, "127.0.0.1", "localhost", 1)
	vault := &memorySecrets{values: map[string]string{}}
	saved, err := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{Name: "Secret", Method: "GET", URL: peer.URL, Auth: map[string]any{"type": "bearer", "token": "synthetic-token"}, Extras: map[string]any{"scripts": map[string]any{"pre": fmt.Sprintf("pm.request.url=%q;", target)}}}, vault)
	if err != nil {
		t.Fatal(err)
	}
	e := savedActualExecutor(t, r, vault)
	for _, tc := range []struct{ agent, confirm bool }{{false, false}, {true, true}} {
		_, err := e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice", Agent: tc.agent}, RunSavedRequestReq{ConfirmNewHost: tc.confirm})
		if err == nil || !strings.Contains(err.Error(), "needs_confirm=new_host") || sends.Load() != 0 {
			t.Fatal(tc, err, sends.Load())
		}
	}
	result, err := e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{ConfirmNewHost: true})
	if err != nil || sends.Load() != 1 || result.Response.Body != SecretMask || strings.Contains(jsonText(result), "synthetic-token") {
		t.Fatal(result, err, sends.Load())
	}
}

func TestActualConfinedStepsUnsetAndPostThrowRollback(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	var sends atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		sends.Add(1)
		if q.URL.Path == "/second" && q.Header.Get("X-Token") != "from-response" {
			t.Error(q.Header)
		}
		_, _ = io.WriteString(w, `{"token":"from-response"}`)
	}))
	defer peer.Close()
	e := savedActualExecutor(t, r, &memorySecrets{values: map[string]string{}})
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Unset", Method: "GET", URL: peer.URL, Headers: []any{map[string]any{"key": "X-Token", "value": "{{token}}"}}, Extras: map[string]any{"scripts": map[string]any{"pre": "pm.environment.unset('token');"}}})
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]any{"token": "old"}
	result, err := e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, vars, &saved, "alice", nil)
	if err != nil || result.Error == nil || !strings.Contains(*result.Error, "Not sent: no value for {{token}}") || sends.Load() != 0 {
		t.Fatal(result, err, sends.Load())
	}
	if _, present := vars["token"]; present {
		t.Fatal("complete script snapshot deletion lost", vars)
	}
	saved.Headers = []any{}
	saved.Extras = map[string]any{"scripts": map[string]any{"post": "pm.environment.set('token','bad');pm.test('before throw',()=>pm.expect(1).toBe(1));throw new Error('post boom');"}}
	step := map[string]any{"request_id": saved.ID, "extract": []any{map[string]any{"var": "token", "path": "$.token"}}}
	result, err = e.runStep(ctx, "w1", step, vars, &saved, "alice", nil)
	if err != nil || result.OK || result.Error != nil || result.Status == nil || *result.Status != 200 || vars["token"] != "from-response" {
		t.Fatal(result, vars, err)
	}
	assertions := jsonText(result.Assertions)
	if !strings.Contains(assertions, "script: before throw") || !strings.Contains(assertions, "post-response script error:") {
		t.Fatal(assertions)
	}
	saved.URL = peer.URL + "/second"
	saved.Extras = nil
	saved.Headers = []any{map[string]any{"key": "X-Token", "value": "{{token}}"}}
	result, err = e.runStep(ctx, "w1", map[string]any{"request_id": saved.ID}, vars, &saved, "alice", nil)
	if err != nil || !result.OK || sends.Load() != 2 {
		t.Fatal(result, err, sends.Load())
	}
}

func TestActualConfinedSavedPostWarningsAndTestsAreFullyScrubbed(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { _, _ = io.WriteString(w, "synthetic-token") }))
	defer peer.Close()
	vault := &memorySecrets{values: map[string]string{}}
	saved, err := r.SaveSecureRequest(ctx, "w1", "", UpsertRequest{Name: "Post", Method: "GET", URL: peer.URL, Auth: map[string]any{"type": "bearer", "token": "synthetic-token"}, Extras: map[string]any{"scripts": map[string]any{"post": "pm.test('synthetic-token',()=>pm.expect(1).toBe(2));throw new Error('synthetic-token');"}}}, vault)
	if err != nil {
		t.Fatal(err)
	}
	e := savedActualExecutor(t, r, vault)
	result, err := e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{})
	if err != nil || result.Response.Status != 200 || len(result.Warnings) != 1 || !strings.Contains(result.Warnings[0], "post-response script failed:") || strings.Contains(jsonText(result), "synthetic-token") {
		t.Fatal(result, err)
	}
	tests, ok := result.ScriptTests.([]any)
	if !ok || len(tests) != 1 || tests[0].(map[string]any)["passed"] != false || tests[0].(map[string]any)["desc"] != SecretMask {
		t.Fatal(tests)
	}
}
