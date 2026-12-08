package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/canvas"
	"otto/internal/identity"
	"otto/internal/productrepo"
)

func TestProductDiscoveryChatSevenSourceMethodsActualOwnersAndWorkspaceAuthority(t *testing.T) {
	f, o := privateProductHost(t)
	o.Canvas = canvas.NewRepo(f.store)
	o.DataDir = t.TempDir()
	owner, e := composeProduct(context.Background(), f.store, f.tokens, f.policy, f.bus, o)
	if e != nil {
		t.Fatal(e)
	}
	defer owner.Close(context.Background())
	h := dispatchProduct(http.NotFoundHandler(), owner)
	ctx := context.Background()
	story, e := o.Repository.CreateStory(ctx, productrepo.NewStory{WorkspaceID: f.session.WorkspaceID, SourceKind: "draft", Title: "HTTP discovery", Stage: "draft", TreeKind: "story", CreatedBy: f.owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/product/stories/" + story.ID + "/discovery-chats"
	if w := usageHostRequest(h, "POST", path, `{}`, ""); w.Code != 401 {
		t.Fatal(w.Code, w.Body.String())
	}
	w := usageHostRequest(h, "POST", path, `{"title":"Source chat"}`, f.token)
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var chat productrepo.DiscoveryChat
	if e = json.Unmarshal(w.Body.Bytes(), &chat); e != nil {
		t.Fatal(e)
	}
	if chat.Title != "Source chat" || chat.Model != nil || chat.SessionID != nil {
		t.Fatal(chat)
	}
	if w = usageHostRequest(h, "GET", path, "", f.token); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "[") {
		t.Fatal(w.Code, w.Body.String())
	}
	detail := "/api/v1/product/discovery-chats/" + chat.ID
	if w = usageHostRequest(h, "GET", detail, "", f.token); w.Code != 200 || !strings.Contains(w.Body.String(), `"messages":[]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	for _, tc := range []struct {
		name, role string
		want       int
	}{{"viewer", "viewer", 403}, {"editor", "editor", 200}, {"outsider", "", 403}} {
		u, e := identity.New(f.store).Create(ctx, "discovery-http-"+tc.name, "fixture", tc.name, false)
		if e != nil {
			t.Fatal(e)
		}
		if tc.role != "" {
			if _, e = f.store.Writer.Exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES(?,?,?)`, story.WorkspaceID, u.ID, tc.role); e != nil {
				t.Fatal(e)
			}
		}
		if e = access.NewGrantsRepo(f.store).SetGrants(ctx, u.ID, []access.Grant{{Feature: access.Product, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
		token, e := auth.New(f.store).Issue(ctx, u.ID)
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
				t.Fatal("extractor must precede workspace role", w.Code, w.Body.String())
			}
		}
	}
	if w = usageHostRequest(h, "POST", detail+"/archive", "", f.token); w.Code != 200 || !strings.Contains(w.Body.String(), `"status":"archived"`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if w = usageHostRequest(h, "POST", detail+"/apply", `{"action":{"type":"add_notes","notes":[{"body":"explicit human apply"}]}}`, f.token); w.Code != 200 || !strings.Contains(w.Body.String(), `"created_question_ids":[]`) {
		t.Fatal(w.Code, w.Body.String())
	}
	if e = o.Turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if w = usageHostRequest(h, "POST", detail+"/messages", `{"body":"Persist before real closed turn","turn_id":"closed-http-discovery"}`, f.token); w.Code == 200 {
		t.Fatal("closed actual turn succeeded", w.Body.String())
	}
	messages, e := o.Repository.GetDiscoveryChatMessages(ctx, chat.ID)
	if e != nil || len(messages) != 1 || messages[0].Role != "user" || messages[0].Body != "Persist before real closed turn" {
		t.Fatal(messages, e)
	}
	if o.Manager.LiveCount() != 0 {
		t.Fatal("closed Turns spawned process")
	}
}
