package proofhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/memory"
	"otto/internal/proof"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

type httpFixture struct {
	handler *Handler
	store   *state.Store
	tokens  map[string]string
}

func actualHTTPFixture(t *testing.T) httpFixture {
	t.Helper()
	ctx := context.Background()
	store, err := state.Open(ctx, filepath.Join(t.TempDir(), "http.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	for _, query := range []string{`INSERT INTO users(id,username,password_hash,created_at) VALUES('editor','editor','','2026-10-01T00:00:00Z'),('viewer','viewer','','2026-10-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private','/private','2026-10-01T00:00:00Z'),('other','private','/other','2026-10-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role) VALUES('ws','editor','editor'),('ws','viewer','viewer')`, `INSERT INTO user_feature_grants(user_id,feature,capability) VALUES('editor','proof_pack','edit'),('viewer','proof_pack','edit'),('editor','git','edit'),('viewer','git','edit')`} {
		if _, err = store.Writer.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	bus, err := events.NewBus(64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { bus.Close() })
	service, err := proof.New(proof.Options{Store: store, Events: bus})
	if err != nil {
		t.Fatal(err)
	}
	mem, err := memory.New(store)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := proof.NewLegacy(proof.LegacyOptions{Store: store, Events: bus, Memory: mem})
	if err != nil {
		t.Fatal(err)
	}
	credentials := auth.New(store)
	tokens := map[string]string{}
	for _, id := range []string{"editor", "viewer"} {
		tokens[id], err = credentials.Issue(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
	}
	grants := access.NewGrantsRepo(store)
	h, err := New(Options{Secrets: secrets.NewFileStore(t.TempDir()), Store: store, Service: service, Legacy: legacy, Resolve: func(r *http.Request) (auth.Context, error) {
		return credentials.Authenticate(r.Context(), strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
	}, Guard: func(r *http.Request, a auth.Context, pattern string) error {
		need := access.Edit
		if r.Method == "GET" || r.Method == "HEAD" {
			need = access.View
		}
		feature := access.ProofPack
		if strings.HasPrefix(pattern, "/api/v1/reviews/") {
			feature = access.Git
		}
		return grants.CheckGlobal(r.Context(), a.EffectiveUser, feature, need, feature.String()+" denied")
	}})
	if err != nil {
		t.Fatal(err)
	}
	return httpFixture{h, store, tokens}
}
func (f httpFixture) request(t *testing.T, user, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	if user != "" {
		req.Header.Set("Authorization", "Bearer "+f.tokens[user])
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}
func TestActualProofHTTPRoleFeatureAndEvidenceFlow(t *testing.T) {
	f := actualHTTPFixture(t)
	w := f.request(t, "editor", "POST", "/api/v1/workspaces/ws/proof-packs", `{"work_item_kind":"review","work_item_id":"review-id","title":"Code review"}`)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var pack struct {
		ID     string `json:"id"`
		Status string `json:"status"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &pack); err != nil || pack.ID == "" || pack.Status != "missing" {
		t.Fatal(w.Body.String(), err)
	}
	base := "/api/v1/proof-packs/" + pack.ID
	w = f.request(t, "viewer", "POST", base+"/artifacts", `{"kind":"review","title":"Review findings","content":"all resolved","status":"passed"}`)
	if w.Code != 403 {
		t.Fatal("viewer mutated", w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "POST", base+"/artifacts", `{"kind":"review","title":"Review findings","content":"all resolved","status":"passed"}`)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"passed"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "viewer", "GET", base, "")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"done_contract"`) || !strings.Contains(w.Body.String(), `"preview":"all resolved"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.request(t, "", "GET", base, "")
	if w.Code != 401 {
		t.Fatal("unauthenticated", w.Code, w.Body.String())
	}
	w = f.request(t, "editor", "GET", "/api/v1/workspaces/other/proof-packs", "")
	if w.Code != 403 {
		t.Fatal("crossworkspace", w.Code, w.Body.String())
	}
	if _, err := f.store.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='editor'`); err != nil {
		t.Fatal(err)
	}
	w = f.request(t, "editor", "GET", base, "")
	if w.Code != 403 {
		t.Fatal("feature bypass", w.Code, w.Body.String())
	}
}
func TestProofHTTPRejectsStrictBodyAndDoesNotClaimUnknownRoutes(t *testing.T) {
	f := actualHTTPFixture(t)
	for _, body := range []string{`{"work_item_kind":"review","work_item_kind":"task","work_item_id":"x"}`, `{"work_item_kind":null,"work_item_id":"x"}`, `{"work_item_kind":"review"}`} {
		w := f.request(t, "editor", "POST", "/api/v1/workspaces/ws/proof-packs", body)
		if w.Code != 422 {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	if w := f.request(t, "editor", "PUT", "/api/v1/workspaces/ws/proof-packs", ""); w.Code != 405 {
		t.Fatal(w.Code)
	}
	if w := f.request(t, "editor", "GET", "/api/v1/proof-packs/unknown/extra", ""); w.Code != 404 {
		t.Fatal(w.Code)
	}
}

func TestProofHTTPRejectsMixedStoreComposition(t *testing.T) {
	fixture := actualHTTPFixture(t)
	other, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	options := fixture.handler.o
	options.Store = other
	if _, err = New(options); err == nil {
		t.Fatal("mixed proof and role stores accepted")
	}
}
