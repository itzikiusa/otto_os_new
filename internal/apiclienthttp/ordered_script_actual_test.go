//go:build apiclientscripts

package apiclienthttp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"otto/internal/apiclient"
	"otto/internal/apiclient/scripts"
)

// Root-only real HTTP→SQLite→saved pre/post-script gate. No build, source daemon,
// ambient helper or unconfined fallback. The public pre-header wrapper itself
// has fixed method order; source user code can also observe raw __ctx rows.
func TestActualConfinedHTTPPersistedHeaderRowObjectOrder(t *testing.T) {
	path, want := os.Getenv("OTTO_API_SCRIPT_BINARY"), os.Getenv("OTTO_API_SCRIPT_SHA256")
	if !filepath.IsAbs(path) || len(want) != 64 {
		t.Fatal("explicit owned script artifact and SHA256 required")
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.New()
	_, err = io.Copy(digest, file)
	_ = file.Close()
	if err != nil || hex.EncodeToString(digest.Sum(nil)) != want {
		t.Fatal("owned helper hash mismatch", err)
	}
	h := setupHTTP(t).(*handler)
	runner, err := scripts.NewConfined(scripts.ConfinedOptions{Executable: path, TemporaryDirectory: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	defer runner.Close()
	executor, err := apiclient.NewExecutorWithOptions(apiclient.NewRepository(h.o.Store), h.o.Secrets, h.o.Events, apiclient.ExecutorOptions{Scripts: runner})
	if err != nil {
		t.Fatal(err)
	}
	defer executor.Close()
	engine, err := apiclient.NewAutomationEngine(context.Background(), executor)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	options := h.o
	options.Executor = executor
	options.Automations = engine
	actual, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	sent := make(chan string, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent <- r.Header.Get("X-Ordered")
		_, _ = io.WriteString(w, "ok")
	}))
	defer peer.Close()
	pre := `pm.variables.set('row_order', Object.keys(__ctx.req.headers[0]).join('|'));
pm.request.headers.upsert({key:'X-Ordered',value:'after'});
pm.variables.set('upsert_order', Object.keys(__ctx.req.headers[0]).join('|'));
pm.variables.set('nested_text', JSON.stringify(__ctx.req.headers[0].nested));`
	post := `pm.test('raw-row-order',()=>pm.expect(pm.variables.get('row_order')).toBe('enabled|value|key|nested'));
pm.test('upsert-keeps-row-order',()=>pm.expect(pm.variables.get('upsert_order')).toBe('enabled|value|key|nested'));
pm.test('pre-to-post-nested-order',()=>pm.expect(Object.keys(JSON.parse(pm.variables.get('nested_text'))).join('|')).toBe('z|a'));`
	extras, err := json.Marshal(map[string]any{"scripts": map[string]any{"pre": pre, "post": post}})
	if err != nil {
		t.Fatal(err)
	}
	target, _ := json.Marshal(peer.URL)
	headers := `[{"enabled":true,"value":"before","key":"X-Ordered","nested":{"z":1,"a":2}}]`
	base := "/api/v1/workspaces/w1/api-client/"
	saved := call(actual, "POST", base+"requests", "root", `{"name":"Ordered VM","method":"GET","url":`+string(target)+`,"headers":`+headers+`,"extras":`+string(extras)+`}`)
	if saved.Code != 200 {
		t.Fatal(saved.Code, saved.Body.String())
	}
	id := bodyObject(t, saved)["id"].(string)
	var stored string
	if err := h.o.Store.Reader.QueryRowContext(context.Background(), `SELECT headers_json FROM api_requests WHERE id=?`, id).Scan(&stored); err != nil || stored != headers {
		t.Fatal("actual HTTP persistence lost raw row order", stored, err)
	}
	result := call(actual, "POST", base+"requests/"+id+"/execute", "root", `{}`)
	if result.Code != 200 {
		t.Fatal(result.Code, result.Body.String())
	}
	var outcome apiclient.RunSavedRequestResp
	if err := json.Unmarshal(result.Body.Bytes(), &outcome); err != nil {
		t.Fatal(err)
	}
	tests, ok := outcome.ScriptTests.([]any)
	if !ok || len(tests) != 3 || len(outcome.Warnings) != 0 || outcome.Response.Status != 200 {
		t.Fatal(outcome)
	}
	for i, name := range []string{"raw-row-order", "upsert-keeps-row-order", "pre-to-post-nested-order"} {
		row, ok := tests[i].(map[string]any)
		if !ok || row["desc"] != name || row["passed"] != true {
			t.Fatal("source script order assertion failed", outcome.ScriptTests)
		}
	}
	if value := <-sent; value != "after" {
		t.Fatal("script mutation was not sent", value)
	}
}
