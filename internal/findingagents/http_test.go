package findingagents

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"strings"
	"testing"
)

func TestSourceHTTPThreeActionsAndProtectedMethodFallback(t *testing.T) {
	host := &fakeHost{provisionErr: errors.New("private missing git")}
	s, r, f, u := agentFixture(t, host, nil)
	h, e := NewHTTP(HTTPOptions{Service: s, Resolve: func(r *http.Request) (auth.Context, error) {
		if r.Header.Get("Authorization") != "Bearer private" {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		return auth.Context{EffectiveUser: u}, nil
	}, Guard: func(r *http.Request, a auth.Context, pattern string) error {
		if r.Header.Get("X-Deny") == "yes" {
			return core.Error{Kind: core.Forbidden, Detail: "requires git:edit"}
		}
		return nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	call := func(method, path, token string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, strings.NewReader("ignored source no JSON extractor"))
		if token != "" {
			r.Header.Set("Authorization", token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	path := "/api/v1/findings/" + f.ID
	if w := call("POST", path+"/fix", ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("PURGE", path+"/fix", ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("PURGE", path+"/fix", "Bearer private"); w.Code != 405 || w.Header().Get("Allow") != "POST" {
		t.Fatal(w.Code, w.Header())
	}
	if w := call("HEAD", path+"/fix", ""); w.Code != 401 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", "/api/v1/findings/%ff/fix", "Bearer private"); w.Code != 400 || !strings.Contains(w.Body.String(), "Invalid UTF-8") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := call("POST", path+"/fix", "Bearer private"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	} else {
		var body findingmodel.FindingActionResp
		if e := json.Unmarshal(w.Body.Bytes(), &body); e != nil || body.Finding.Status != findingmodel.StatusAccepted {
			t.Fatal(body, e)
		}
	}
	if w := call("POST", path+"/regression-test", "Bearer private"); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, e = r.SetFields(context.Background(), f.ID, findingsrepo.FindingPatch{LinkedTest: ptr("tests/a.rs")}); e != nil {
		t.Fatal(e)
	}
	if w := call("POST", path+"/verify", "Bearer private"); w.Code != 200 || !strings.Contains(w.Body.String(), "fix worktree unavailable") {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = s.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	if w := call("POST", path+"/fix", "Bearer private"); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}
