package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/identity"
	"otto/internal/productrepo"
	"otto/internal/swarmrepo"
	"testing"
)

func TestProductRefinementHTTPSourceSixRoutesAndStopEditorBoundary(t *testing.T) {
	f, o := privateProductHost(t)
	o.DataDir = t.TempDir()
	o.Swarm = swarmrepo.New(f.store)
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	h := dispatchProduct(http.NotFoundHandler(), owner)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "HTTP refine", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/product/stories/" + story.ID + "/refinement-threads"
	if w := usageHostRequest(h, "POST", path, `{}`, ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := usageHostRequest(h, "POST", path, `{"title":"Source thread"}`, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var thread productrepo.RefinementThread
	if e = json.Unmarshal(w.Body.Bytes(), &thread); e != nil {
		t.Fatal(e)
	}
	if w = usageHostRequest(h, "GET", path, "", f.token); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	detail := "/api/v1/product/refinement-threads/" + thread.ID
	if w = usageHostRequest(h, "GET", detail, "", f.token); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		name, role string
		want       int
	}{{"viewer", "viewer", 403}, {"editor", "editor", 200}, {"outsider", "", 403}} {
		user, e := identity.New(f.store).Create(ctx, "refine-http-"+tc.name, "fixture", tc.name, false)
		if e != nil {
			t.Fatal(e)
		}
		if tc.role != "" {
			if _, e = f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,?)`, story.WorkspaceID, user.ID, tc.role); e != nil {
				t.Fatal(e)
			}
		}
		if e = access.NewGrantsRepo(f.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Product, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
		token, e := auth.New(f.store).Issue(ctx, user.ID)
		if e != nil {
			t.Fatal(e)
		}
		if w = usageHostRequest(h, "POST", detail+"/stop", `{"turn_id":"not-running"}`, token); w.Code != tc.want {
			t.Fatal(tc, w.Code, w.Body.String())
		}
		if tc.want == 200 && w.Body.String() != `{"stopped":false}` {
			t.Fatal(w.Body.String())
		}
		if tc.role == "viewer" {
			if w = usageHostRequest(h, "POST", detail+"/stop", `{`, token); w.Code != 400 {
				t.Fatal("extractor before workspace role", w.Code, w.Body.String())
			}
		}
	}
	if w = usageHostRequest(h, "POST", detail+"/archive", "", f.token); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = o.Turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if w = usageHostRequest(h, "POST", detail+"/messages", `{"body":"recorded before closed turn","turn_id":"typed"}`, f.token); w.Code != 409 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, e := o.Repository.ListRefinementMessages(ctx, thread.ID)
	if e != nil || len(rows) != 1 || rows[0].Body != "recorded before closed turn" {
		t.Fatal(rows, e)
	}
}
