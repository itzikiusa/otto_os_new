package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

func TestProductSessionContextSourceFeatureAxesExtractorAndActualAttach(t *testing.T) {
	f, o := privateProductHost(t)
	ctx := context.Background()
	p, err := composeProduct(ctx, f.store, f.tokens, f.policy, f.bus, o)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close(ctx)
	h := dispatchProduct(http.NotFoundHandler(), p)
	user, err := identity.New(f.store).Create(ctx, "context-editor", "fixture", "Editor", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role) VALUES(?,?,'editor')`, f.session.WorkspaceID, user.ID); err != nil {
		t.Fatal(err)
	}
	token, err := f.tokens.Issue(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	story, err := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "Attach actual", CreatedBy: user.ID})
	if err != nil {
		t.Fatal(err)
	}
	row, err := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: f.session.WorkspaceID, CreatedBy: user.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Persisted", CWD: o.Home, Meta: json.RawMessage(`{"keep":1}`)})
	if err != nil {
		t.Fatal(err)
	}
	grants := access.NewGrantsRepo(f.store)
	if err = grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Product, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	attach := "/api/v1/sessions/" + row.ID + "/attach-product"
	body := `{"story_id":"` + story.ID + `"}`
	if w := usageHostRequest(h, "POST", attach, body, token); w.Code != 403 || !strings.Contains(w.Body.String(), "agents") {
		t.Fatal("attach is Agents:Edit", w.Code, w.Body.String())
	}
	if err = grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	if w := usageHostRequest(h, "POST", attach, "{}", token); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		body string
		want int
	}{{`{"story_id":4}`, 422}, {`{"story_id":"a","story_id":"b"}`, 422}, {`{`, 400}, {`null`, 422}} {
		if response := usageHostRequest(h, "POST", attach, tc.body, token); response.Code != tc.want {
			t.Fatal(tc, response.Code, response.Body.String())
		}
	}
	w := usageHostRequest(h, "POST", attach, body, token)
	if w.Code != 200 || !strings.Contains(w.Body.String(), story.ID) {
		t.Fatal(w.Code, w.Body.String())
	}
	inject := "/api/v1/workspaces/" + f.session.WorkspaceID + "/product/stories/" + story.ID + "/inject-session"
	if w = usageHostRequest(h, "POST", inject, `{"provider":"never-installed-private-fixture"}`, token); w.Code != 403 {
		t.Fatal("inject is Product:Edit", w.Code, w.Body.String())
	}
	if err = grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Product, Capability: access.Edit}}); err != nil {
		t.Fatal(err)
	}
	if w = usageHostRequest(h, "POST", inject, "{", token); w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = usageHostRequest(h, "POST", inject, `{"provider":4}`, token); w.Code != 422 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = usageHostRequest(h, "POST", inject, `{"provider":"never-installed-private-fixture","cwd":"`+o.Home+`"}`, token); w.Code != 400 || !strings.Contains(w.Body.String(), "unknown provider") {
		t.Fatal("unavailable provider success", w.Code, w.Body.String())
	}
	section := "inject"
	if rows, queryErr := o.Repository.ListEvents(ctx, story.ID, &section); queryErr != nil || len(rows) != 0 {
		t.Fatal("failed injection emitted success event", rows, queryErr)
	}
	if err = p.Close(ctx); err != nil {
		t.Fatal(err)
	}
	if w = usageHostRequest(h, "POST", attach, body, token); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
	if f.manager.LiveCount() != 0 {
		t.Fatal("private source controls started provider")
	}
}
