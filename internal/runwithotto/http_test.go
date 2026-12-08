package runwithotto

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"strings"
	"testing"
)

func runHTTPFixture(t *testing.T) (*Runtime, *HTTPHandler, Run, *auth.Context, *error, *int) {
	t.Helper()
	r, run, _ := controlFixture(t)
	user := auth.Context{EffectiveUser: identity.User{ID: "root", IsRoot: true}}
	var policy error
	called := 0
	h, e := NewHTTP(HTTPOptions{Runtime: r, Resolve: func(*http.Request) (auth.Context, error) { return user, nil }, Guard: func(*http.Request, auth.Context, string) error { called++; return policy }})
	if e != nil {
		t.Fatal(e)
	}
	return r, h, run, &user, &policy, &called
}
func requestRun(h http.Handler, method, path, body string) *httptest.ResponseRecorder {
	q := httptest.NewRequest(method, path, strings.NewReader(body))
	if body != "" {
		q.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, q)
	return w
}
func TestSourceRunHTTPReadsDetectionAndWorkspaceIDOR(t *testing.T) {
	r, h, run, user, _, _ := runHTTPFixture(t)
	for _, path := range []string{"/api/v1/workspaces/ws/runs", "/api/v1/runs/" + run.ID, "/api/v1/runs/" + run.ID + "/events", "/api/v1/workspaces/ws/runs/detect?q=PROJ-42"} {
		w := requestRun(h, "GET", path, "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		head := requestRun(h, "HEAD", path, "")
		if head.Code != 200 || head.Body.Len() != 0 || head.Header().Get("Content-Length") == "" {
			t.Fatal(head)
		}
	}
	w := requestRun(h, "GET", "/api/v1/workspaces/ws/runs/detect?q=PROJ-42", "")
	if !strings.Contains(w.Body.String(), `"source_kind":"jira"`) || !strings.Contains(w.Body.String(), `"source_ref":"PROJ-42"`) {
		t.Fatal(w.Body.String())
	}
	*user = auth.Context{EffectiveUser: identity.User{ID: "outsider"}}
	w = requestRun(h, "GET", "/api/v1/runs/"+run.ID, "")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = requestRun(h, "GET", "/api/v1/runs/missing", "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e := r.o.Service.repo.SetStatus(context.Background(), run.ID, StatusCompleted); e != nil {
		t.Fatal(e)
	}
}
func TestSourceRunHTTPExtractorAndFeatureOrdering(t *testing.T) {
	_, h, run, user, policy, called := runHTTPFixture(t)
	*policy = core.Error{Kind: core.Forbidden, Detail: "feature denied"}
	w := requestRun(h, "POST", "/api/v1/runs/%FF/approve", "{")
	if w.Code != 403 || *called != 1 {
		t.Fatal(w.Code, w.Body.String(), *called)
	}
	*policy = nil
	for _, method := range []string{"GET", "HEAD"} {
		w = requestRun(h, method, "/api/v1/runs/%FF", "")
		if w.Code != 400 || (method == "HEAD" && w.Body.Len() != 0) {
			t.Fatal(method, w.Code, w.Body.String())
		}
	}
	*user = auth.Context{EffectiveUser: identity.User{ID: "outsider"}}
	for _, q := range []struct {
		path, body string
		status     int
	}{{"/api/v1/runs/" + run.ID + "/approve", "{", 400}, {"/api/v1/workspaces/ws/runs", `{"source_ref":3}`, 422}, {"/api/v1/runs/" + run.ID + "/approve", `{"decision":"no","decision":"yes"}`, 422}, {"/api/v1/runs/" + run.ID + "/approve", `{"decision":"no"}`, 403}} {
		w = requestRun(h, "POST", q.path, q.body)
		if w.Code != q.status {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}
	for _, q := range []string{"", "?q=one&q=two"} {
		w = requestRun(h, "GET", "/api/v1/workspaces/ws/runs/detect"+q, "")
		if w.Code != 400 {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}
}
func TestSourceRunHTTPRealRejectCancelAndOpenPRControls(t *testing.T) {
	r, h, run, _, _, _ := runHTTPFixture(t)
	ctx := context.Background()
	if e := r.o.Service.repo.SetStatus(ctx, run.ID, StatusAwaitingApproval); e != nil {
		t.Fatal(e)
	}
	w := requestRun(h, "POST", "/api/v1/runs/"+run.ID+"/approve", `{"decision":"no","note":"No"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"rejected"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = requestRun(h, "POST", "/api/v1/runs/"+run.ID+"/cancel", "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"rejected"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = requestRun(h, "POST", "/api/v1/runs/"+run.ID+"/open-pr", "")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = requestRun(h, "DELETE", "/api/v1/runs/"+run.ID, "")
	if w.Code != 405 || w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Code, w.Header())
	}
	w = requestRun(h, "GET", "/api/v1/runs/"+run.ID+"/unknown", "")
	if w.Code != 404 {
		t.Fatal(w.Code, w.Body.String())
	}
}

func TestSourceRunHTTPBodyLimitMediaAndQueryWireEdges(t *testing.T) {
	_, h, run, _, _, _ := runHTTPFixture(t)
	path := "/api/v1/runs/" + run.ID + "/approve"
	q := httptest.NewRequest("POST", path, strings.NewReader(`{"decision":"no"}`))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, q)
	if w.Code != 415 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = requestRun(h, "POST", path, `{"decision":"no","unknown":"`+strings.Repeat("x", 2*1024*1024)+`"}`)
	if w.Code != 413 {
		t.Fatal(w.Code, w.Body.Len())
	}
	for _, q := range []struct{ query, want string }{{"?q=PROJ%2D42&ignored=x", "PROJ-42"}, {"?q=%FF", "�"}, {"?q=%zz", "%zz"}, {"?q=", ""}} {
		req := httptest.NewRequest("GET", "/api/v1/workspaces/ws/runs/detect"+q.query, nil)
		w := httptest.NewRecorder()
		got, ok := runDetectQuery(w, req)
		if !ok || got != q.want {
			t.Fatal(q, got, w.Body.String())
		}
	}
	for _, q := range []string{"?q=x&q=y", ""} {
		w = requestRun(h, "HEAD", "/api/v1/workspaces/ws/runs/detect"+q, "")
		if w.Code != 400 || w.Body.Len() != 0 {
			t.Fatal(q, w.Code, w.Body.String())
		}
	}
}
