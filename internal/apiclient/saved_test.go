package apiclient

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"strings"
	"sync/atomic"
	"testing"
)

func TestSavedActualHTTPConfirmationGraphQLAndCorrelatedHistory(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	ctx := context.Background()
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		sends.Add(1)
		raw, _ := io.ReadAll(q.Body)
		var value map[string]any
		if err := json.Unmarshal(raw, &value); err != nil || value["query"] != "query {version}" || value["variables"].(map[string]any)["n"] != float64(7) {
			t.Error(string(raw), err)
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Version", Method: "POST", URL: server.URL, BodyMode: "graphql", Body: "query {version}", Extras: map[string]any{"graphql_variables": `{"n":7}`}})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	_, err = e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{})
	if problem, ok := err.(core.Error); !ok || problem.Kind != core.Conflict || !strings.Contains(problem.Detail, "needs_confirm=method: POST 'Version'") || sends.Load() != 0 {
		t.Fatal(err, sends.Load())
	}
	out, err := e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{Confirm: true})
	if err != nil || sends.Load() != 1 || out.Response.Status != 200 || out.HistoryID == "" || out.RequestID != saved.ID || out.Resolved.Method != "POST" || out.Resolved.URL != server.URL || len(out.Warnings) != 0 {
		t.Fatal(out, err, sends.Load())
	}
	history, err := r.GetHistory(ctx, "w1", out.HistoryID)
	if err != nil {
		t.Fatal(err)
	}
	snapshot := history.Request.(map[string]any)
	if snapshot["request_id"] != saved.ID || snapshot["name"] != "Version" || snapshot["source"].(map[string]any)["kind"] != "human" {
		t.Fatal(snapshot)
	}
	if history.URL != server.URL || history.Method != "POST" {
		t.Fatal(history)
	}
}

func TestSavedActualImagePreviewNeverParksDownloadBody(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	image := []byte{0x89, 'P', 'N', 'G'}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		w.Header().Set("Content-Type", "Image/PNG")
		_, _ = w.Write(image)
	}))
	defer server.Close()
	saved, err := r.SaveRequest(context.Background(), "w1", "", UpsertRequest{Name: "Image", Method: "GET", URL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	out, err := e.RunSaved(context.Background(), "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{})
	if err != nil || out.Response.BodyBase64 != base64.StdEncoding.EncodeToString(image) || out.Response.BodyID != nil || len(e.bodies) != 0 {
		t.Fatal(out, err, len(e.bodies))
	}
	history, err := r.GetHistory(context.Background(), "w1", out.HistoryID)
	if err != nil || history.Response.(map[string]any)["body_base64"] != "" {
		t.Fatal(history, err)
	}
}

func TestSavedValidationOrderAndUnavailableScriptsNeverSend(t *testing.T) {
	r := testRepo(t)
	allowLocal(t, r, "w1")
	ctx := context.Background()
	var sends atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { sends.Add(1) }))
	defer server.Close()
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	cases := []struct {
		extras any
		want   string
	}{
		{map[string]any{"transport": "grpc", "graphql_variables": "{", "scripts": map[string]any{"pre": "throw 1"}}, "'grpc' requests are not runnable through saved execute (HTTP only)"},
		{map[string]any{"graphql_variables": "[]", "scripts": map[string]any{"pre": "throw 1"}}, "GraphQL variables must be a JSON object"},
		{map[string]any{"scripts": map[string]any{"pre": "throw 1"}}, "confined API request scripts are not configured"},
	}
	for _, tc := range cases {
		saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Fail", Method: "POST", URL: server.URL, BodyMode: "graphql", Body: "{version}", Extras: tc.extras})
		if err != nil {
			t.Fatal(err)
		}
		_, err = e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{})
		if err == nil || !strings.Contains(err.Error(), tc.want) || sends.Load() != 0 {
			t.Fatal(err, tc.want, sends.Load())
		}
	}
	if _, err := e.RunSaved(ctx, "w2", "missing", Actor{UserID: "alice"}, RunSavedRequestReq{}); err == nil {
		t.Fatal("missing request accepted")
	}
}
