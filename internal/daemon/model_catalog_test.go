package daemon

import (
	"context"
	"net/http"
	"net/http/httptest"
	"otto/internal/modelcatalog"
	"strings"
	"testing"
)

func TestModelCatalogHostSourceAuthAndDurablePayload(t *testing.T) {
	f := newUsageHostFixture(t)
	calls := 0
	r, e := composeModelCatalog(f.ctx, f.store, f.tokens, f.policy, modelcatalog.Options{FetchText: func(context.Context, string) (string, error) {
		calls++
		return `<code>gpt-5.4</code> claude-opus-5 gemini-3.1-pro`, nil
	}, Probe: func(context.Context) ([]modelcatalog.Pair, error) {
		calls++
		return []modelcatalog.Pair{{ID: "gemini-cli", Label: "CLI"}}, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close()
	if !r.service.UsesStore(f.store) {
		t.Fatal("foreign catalog store")
	}
	request := func(method, path, token, body string) *httptest.ResponseRecorder {
		q := httptest.NewRequest(method, path, strings.NewReader(body))
		q.Header.Set("Content-Type", "application/json")
		if token != "" {
			q.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, q)
		return w
	}
	if w := request("GET", "/api/v1/providers/models", "", ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	token, _, e := f.tokens.IssueAPIToken(context.Background(), f.owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	w := request("GET", "/api/v1/providers/models", token, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"models":[]`) || calls != 0 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	w = request("POST", "/api/v1/providers/models/refresh", token, `{"provider":"agy"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "gemini-cli") || calls != 1 {
		t.Fatal(w.Code, w.Body.String(), calls)
	}
	w = request("HEAD", "/api/v1/providers/models", token, "")
	if w.Code != 200 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = request("DELETE", "/api/v1/providers/models", token, "")
	if w.Code != http.StatusMethodNotAllowed || w.Header().Get("Allow") != "GET,HEAD" {
		t.Fatal(w.Code, w.Header())
	}
}
