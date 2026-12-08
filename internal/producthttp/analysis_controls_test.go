package producthttp

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

func TestAnalysisControlsSourceCatalogRoleAndSavedPlanExtractor(t *testing.T) {
	t.Parallel()
	f := privateFixture(t)
	for _, tc := range []struct {
		who, method, path, body string
		want                    int
	}{
		{"view", "GET", "/api/v1/workspaces/ws/product/lenses", "", 200},
		{"alice", "GET", "/api/v1/workspaces/other/product/lenses", "", 403},
		{"", "GET", "/api/v1/workspaces/ws/product/lenses", "", 401},
		{"alice", "POST", "/api/v1/workspaces/ws/product/stories/ours/plan", "{}", 422},
		{"bob", "POST", "/api/v1/workspaces/ws/product/stories/ours/plan", "{", 400},
		{"view", "POST", "/api/v1/workspaces/ws/product/stories/ours/plan", `{"body_md":"x"}`, 403},
		{"alice", "POST", "/api/v1/workspaces/ws/product/stories/theirs/plan", `{"body_md":"x"}`, 404},
		{"alice", "POST", "/api/v1/workspaces/ws/product/stories/ours/plan", `{"body_md":"x"}`, 404},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		if tc.who != "" {
			req.Header.Set("Authorization", "Bearer "+f.tokens[tc.who])
		}
		w := httptest.NewRecorder()
		f.h.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%+v: %d %s", tc, w.Code, w.Body.String())
		}
		if tc.want == 200 {
			var rows []struct {
				Skill, Label, Description string
				DefaultOn                 bool `json:"default_on"`
			}
			if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 4 || rows[3].Skill != "grill" || rows[3].DefaultOn || !rows[0].DefaultOn {
				t.Fatal(w.Body.String(), e)
			}
		}
	}
	v, e := f.repo.AddVersion(context.Background(), productrepo.NewVersion{StoryID: "ours", Kind: "plan", Title: "Keep title", BodyMD: "old", CreatedBy: "alice"})
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("POST", "/api/v1/workspaces/ws/product/stories/ours/plan", strings.NewReader(`{"body_md":"- [x] done","ignored":true}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+f.tokens["alice"])
	w := httptest.NewRecorder()
	f.h.ServeHTTP(w, req)
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	saved, e := f.repo.GetVersion(context.Background(), v.ID)
	if e != nil || saved.BodyMD != "- [x] done" || saved.Title != "Keep title" {
		t.Fatal(saved, e)
	}
}
