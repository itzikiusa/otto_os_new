package producthttp

import (
	"encoding/json"
	"net/http/httptest"
	"otto/internal/product"
	"strings"
	"testing"
)

func (f fixture) body(t *testing.T, who, method, path, body, media string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+f.tokens[who])
	if media != "" {
		r.Header.Set("Content-Type", media)
	}
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, r)
	return w
}
func TestSourceProductDraftMutationThroughActualService(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	w := f.body(t, "alice", "POST", "/api/v1/workspaces/ws/product/drafts", `{"title":"  Source draft  ","ignored":1e400}`, "application/json")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var d product.ProductStoryDetail
	if e := json.Unmarshal(w.Body.Bytes(), &d); e != nil {
		t.Fatal(e)
	}
	if d.Story.SourceKind != "draft" || d.Story.Title != "  Source draft  " || d.Source == nil {
		t.Fatal(d)
	}
	w = f.body(t, "alice", "PATCH", "/api/v1/product/stories/"+d.Story.ID+"/draft", `{"title":"Edited","body_md":"Human text"}`, "application/json")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"body_md":"Human text"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "bob", "PATCH", "/api/v1/product/stories/"+d.Story.ID+"/draft", `{"title":"Foreign","body_md":"denied"}`, "application/json")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.body(t, "alice", "POST", "/api/v1/workspaces/ws/product/drafts", `[]`, "application/json")
	if w.Code != 200 {
		t.Fatal("defaulted positional draft", w.Code, w.Body.String())
	}
}
func TestSourceProductDraftExtractsBeforeWorkspaceCheck(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	for _, c := range []struct {
		method, path, body, media string
		status                    int
	}{{"POST", "/api/v1/workspaces/other/product/drafts", `{}`, "", 415}, {"POST", "/api/v1/workspaces/other/product/drafts", `{"title":1}`, "application/json", 422}, {"POST", "/api/v1/workspaces/other/product/drafts", `{}`, "application/json", 403}, {"PATCH", "/api/v1/product/stories/theirs/draft", `{"title":"missing body"}`, "application/json", 422}, {"PATCH", "/api/v1/product/stories/theirs/draft", `{"title":"a","body_md":"b"}`, "application/json", 403}, {"POST", "/api/v1/workspaces/ws/product/drafts", `{"title":"a","title":"b"}`, "application/json", 422}} {
		w := f.body(t, "alice", c.method, c.path, c.body, c.media)
		if w.Code != c.status {
			t.Errorf("%+v: %d %s", c, w.Code, w.Body.String())
		}
	}
}
