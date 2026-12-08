package apiclienthttp

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/apiclient"
	"strings"
	"testing"
)

func setupExecutionHTTP(t *testing.T) http.Handler {
	h := setupHTTP(t).(*handler)
	t.Cleanup(func() { _ = h.executor.Close() })
	engine, err := apiclient.NewAutomationEngine(context.Background(), h.executor)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = engine.Close() })
	options := h.o
	options.Executor = h.executor
	options.Automations = engine
	next, err := New(options)
	if err != nil {
		t.Fatal(err)
	}
	return next
}

func TestExecutionHTTPActualSavedAndDurableRun(t *testing.T) {
	h := setupExecutionHTTP(t)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, `{"ok":true}`) }))
	defer peer.Close()
	base := "/api/v1/workspaces/w1/api-client/"
	w := call(h, "POST", base+"requests", "root", `{"name":"Saved","method":"GET","url":"`+peer.URL+`"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	id := bodyObject(t, w)["id"].(string)
	w = call(h, "POST", base+"requests/"+id+"/execute", "root", `{}`)
	if w.Code != 200 || bodyObject(t, w)["history_id"] == "" {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "POST", base+"automations", "root", `{"name":"Run","steps":[{"request_id":"`+id+`"}]}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	auto := bodyObject(t, w)["id"].(string)
	// Source optional Json: missing Content-Type means default run options.
	req := httptest.NewRequest("POST", base+"automations/"+auto+"/run", strings.NewReader("ignored non-json"))
	req.Header.Set("Authorization", "Bearer root")
	result := httptest.NewRecorder()
	h.ServeHTTP(result, req)
	if result.Code != 200 || bodyObject(t, result)["passed"] != true {
		t.Fatal(result.Code, result.Body.String())
	}
	w = call(h, "POST", base+"automations/"+auto+"/runs", "root", `{}`)
	if w.Code != 200 || bodyObject(t, w)["status"] != "running" {
		t.Fatal(w.Code, w.Body.String())
	}
	runID := bodyObject(t, w)["id"].(string)
	w = call(h, "POST", base+"automation-runs/"+runID+"/cancel", "root", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = call(h, "GET", base+"automation-runs/"+runID+"?after=0", "root", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestExecutionHTTPSourceExtractionAndAuthorityPrecedence(t *testing.T) {
	h := setupExecutionHTTP(t)
	base := "/api/v1/workspaces/w1/api-client/"
	for _, tail := range []string{"requests/x/execute", "automations/x/run", "automations/x/runs", "automation-runs/x/cancel"} {
		if !HandlesHTTP(base + tail) {
			t.Fatal("unmounted source execution route", tail)
		}
		for _, method := range []string{"GET", "HEAD", "DELETE"} {
			w := call(h, method, base+tail, "root", `{}`)
			if w.Code != 405 || w.Header().Get("Allow") != "POST" {
				t.Fatal(tail, method, w.Code, w.Body.String())
			}
		}
	}
	for _, tc := range []struct {
		token string
		want  int
	}{{"", 401}, {"scoped", 403}, {"readonly", 403}, {"viewer", 400}, {"root", 400}} {
		w := call(h, "POST", base+"requests/x/execute", tc.token, "{")
		if w.Code != tc.want {
			t.Fatal(tc, w.Code, w.Body.String())
		}
	}
	for _, body := range []string{`{"confirm":null}`, `{"timeout_ms":-1}`, `{"timeout_ms":1.0}`, `{"confirm":false,"confirm":true}`} {
		w := call(h, "POST", base+"requests/x/execute", "root", body)
		if w.Code != 422 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	for _, body := range []string{`{"dataset":null}`, `{"dataset":[null]}`, `{"dataset":[[]]}`, `{"stop_on_failure":null}`} {
		w := call(h, "POST", base+"automations/x/runs", "root", body)
		if w.Code != 422 {
			t.Fatal(body, w.Code, w.Body.String())
		}
	}
	w := call(h, "POST", base+"requests/x/execute", "root", `{"unknown":"`+strings.Repeat("x", 2*1024*1024)+`"}`)
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestExecutionHTTPRefusesForeignExecutorAndAbsentEngine(t *testing.T) {
	h := setupHTTP(t).(*handler)
	t.Cleanup(func() { _ = h.executor.Close() })
	foreign, err := apiclient.NewExecutor(apiclient.NewRepository(h.o.Store), h.o.Secrets, h.o.Events)
	if err != nil {
		t.Fatal(err)
	}
	defer foreign.Close()
	engine, err := apiclient.NewAutomationEngine(context.Background(), foreign)
	if err != nil {
		t.Fatal(err)
	}
	defer engine.Close()
	options := h.o
	options.Executor = h.executor
	options.Automations = engine
	if next, err := New(options); err == nil || next != nil {
		t.Fatal("accepted foreign borrowed executor", next, err)
	}
	w := call(h, "POST", "/api/v1/workspaces/w1/api-client/automations/x/runs", "root", `{}`)
	var problem map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &problem)
	if w.Code != 503 || !strings.Contains(w.Body.String(), "API automation execution is not configured") {
		t.Fatal(w.Code, problem)
	}
}
