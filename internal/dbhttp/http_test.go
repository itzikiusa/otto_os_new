package dbhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/auth"
	"otto/internal/dbviewer"
	"strings"
	"testing"
)

func handlerFixture(t *testing.T) (http.Handler, *dbviewer.Service, func(string, string, string, string) *httptest.ResponseRecorder) {
	t.Helper()
	_, store, service, _ := fixture(t)
	_, e := store.Writer.Exec(`UPDATE user_feature_grants SET capability='edit' WHERE user_id='alice' AND feature='database'`)
	ok(t, e)
	h := must(New(Options{Store: store, DB: service, Resolve: func(r *http.Request) (auth.Context, error) {
		u := user(store, r.Header.Get("X-Fixture-User"))
		return auth.Context{RealUser: u, EffectiveUser: u}, nil
	}}))
	call := func(who, method, path, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, "/api/v1"+path, strings.NewReader(body))
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("X-Fixture-User", who)
		response := httptest.NewRecorder()
		h.ServeHTTP(response, request)
		return response
	}
	return h, service, call
}
func TestSavedHTTPPrivateListsOwnershipAndDeletedConnectionCleanup(t *testing.T) {
	_, service, call := handlerFixture(t)
	response := call("alice", "POST", "/workspaces/w/db/saved-queries", `{"name":"private","statement":"SELECT 1"}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var saved dbviewer.SavedQuery
	ok(t, json.Unmarshal(response.Body.Bytes(), &saved))
	response = call("bob", "GET", "/workspaces/w/db/saved-queries", "")
	if response.Code != 200 || response.Body.String() != "[]" {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "PATCH", "/db/saved-queries/"+saved.ID, `{"name":"changed"}`)
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "PATCH", "/db/saved-queries/"+saved.ID, `{"name":"changed"}`)
	if response.Code != 200 || must(service.GetSaved(context.Background(), saved.ID)).Name != "changed" {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "DELETE", "/db/saved-queries/"+saved.ID, "")
	if response.Code != 204 || response.Body.Len() != 0 {
		t.Fatal(response.Code, response.Body.String())
	}
}
func TestDashboardHTTPNullPatchIsSourceNoopAndOwnerPrivate(t *testing.T) {
	_, service, call := handlerFixture(t)
	response := call("alice", "POST", "/workspaces/w/db/dashboards", `{"name":"private"}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var dashboard dbviewer.Dashboard
	ok(t, json.Unmarshal(response.Body.Bytes(), &dashboard))
	refresh := int64(5)
	refreshPointer := &refresh
	_ = must(service.UpdateDashboard(context.Background(), dashboard.ID, dbviewer.DashboardPatch{RefreshSecs: &refreshPointer}))
	response = call("alice", "PATCH", "/db/dashboards/"+dashboard.ID, `{"refresh_secs":null}`)
	if response.Code != 200 || *must(service.GetDashboard(context.Background(), dashboard.ID)).RefreshSecs != 5 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "GET", "/db/dashboards/"+dashboard.ID, "")
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "HEAD", "/db/dashboards/"+dashboard.ID, "")
	if response.Code != 200 || response.Body.Len() != 0 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "POST", "/db/dashboards/"+dashboard.ID, `{}`)
	if response.Code != 405 || response.Header().Get("Allow") == "" {
		t.Fatal(response.Code, response.Header())
	}
}
func TestHTTPKnownDuplicateAndUnknownRoute(t *testing.T) {
	_, _, call := handlerFixture(t)
	response := call("alice", "POST", "/workspaces/w/db/dashboards", `{"name":"first","name":"second"}`)
	if response.Code != 422 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("alice", "GET", "/db/unknown", "")
	if response.Code != 404 {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestSavedHTTPDeletedConnectionCanStillBeCleanedUp(t *testing.T) {
	h, _, call := handlerFixture(t)
	store := h.(*handler).o.Store
	var connection string
	ok(t, store.Reader.QueryRow(`SELECT id FROM connections LIMIT 1`).Scan(&connection))
	body := `{"connection_id":"` + connection + `","name":"orphan","statement":"GET key"}`
	response := call("alice", "POST", "/workspaces/w/db/saved-queries", body)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var saved dbviewer.SavedQuery
	ok(t, json.Unmarshal(response.Body.Bytes(), &saved))
	_, e := store.Writer.Exec(`DELETE FROM connections WHERE id=?`, connection)
	ok(t, e)
	response = call("alice", "DELETE", "/db/saved-queries/"+saved.ID, "")
	if response.Code != 204 {
		t.Fatal(response.Code, response.Body.String())
	}
}
func TestDashboardAdminLookupDoesNotWidenPrivateList(t *testing.T) {
	h, _, call := handlerFixture(t)
	store := h.(*handler).o.Store
	response := call("alice", "POST", "/workspaces/w/db/dashboards", `{"name":"private"}`)
	var dashboard dbviewer.Dashboard
	ok(t, json.Unmarshal(response.Body.Bytes(), &dashboard))
	_, e := store.Writer.Exec(`UPDATE workspace_members SET role='admin' WHERE user_id='bob'`)
	ok(t, e)
	response = call("bob", "GET", "/db/dashboards/"+dashboard.ID, "")
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	response = call("bob", "GET", "/workspaces/w/db/dashboards", "")
	if response.Code != 200 || response.Body.String() != "[]" {
		t.Fatal("admin list lost owner privacy", response.Code, response.Body.String())
	}
}
func TestWidgetHTTPNullDashboardLeavesExistingPlacement(t *testing.T) {
	h, service, call := handlerFixture(t)
	store := h.(*handler).o.Store
	var connection string
	ok(t, store.Reader.QueryRow(`SELECT id FROM connections LIMIT 1`).Scan(&connection))
	dash := must(service.CreateDashboard(context.Background(), "w", "placement", "alice"))
	body := `{"connection_id":"` + connection + `","dashboard_id":"` + dash.ID + `","title":"tile","statement":"GET key"}`
	response := call("alice", "POST", "/workspaces/w/db/widgets", body)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	var widget dbviewer.Widget
	ok(t, json.Unmarshal(response.Body.Bytes(), &widget))
	if widget.Viz != "table" || string(widget.Mapping) != "{}" {
		t.Fatal(widget)
	}
	response = call("alice", "PATCH", "/db/widgets/"+widget.ID, `{"dashboard_id":null}`)
	if response.Code != 200 {
		t.Fatal(response.Code, response.Body.String())
	}
	got := must(service.GetWidget(context.Background(), widget.ID))
	if got.DashboardID == nil || *got.DashboardID != dash.ID {
		t.Fatal("HTTP null unexpectedly cleared placement", got)
	}
}
func TestHTTPScopedAndMCPOnlyCredentialsCannotReachDB(t *testing.T) {
	h, _, call := handlerFixture(t)
	handler := h.(*handler)
	original := handler.o.Resolve
	handler.o.Resolve = func(r *http.Request) (auth.Context, error) { a, e := original(r); a.MCPOnly = true; return a, e }
	response := call("root", "GET", "/workspaces/w/db/dashboards", "")
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
	handler.o.Resolve = func(r *http.Request) (auth.Context, error) {
		a, e := original(r)
		a.Scope = &auth.SessionScope{}
		return a, e
	}
	response = call("root", "GET", "/workspaces/w/db/dashboards", "")
	if response.Code != 403 {
		t.Fatal(response.Code, response.Body.String())
	}
}

func TestPathExtractorRejectsDecodedInvalidUTF8AfterAuth(t *testing.T) {
	_, _, call := handlerFixture(t)
	for _, path := range []string{"/connections/%FF/db/capabilities", "/db/dashboards/%FF"} {
		response := call("root", "GET", path, "")
		if response.Code != 400 || response.Body.String() != "Invalid URL: Invalid UTF-8 in `id`" {
			t.Fatal(path, response.Code, response.Body.String())
		}
		response = call("root", "HEAD", path, "")
		if response.Code != 400 || response.Body.Len() != 0 {
			t.Fatal("HEAD", response.Code, response.Body.String())
		}
	}
}
