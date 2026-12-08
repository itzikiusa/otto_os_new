package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/productrepo"
	"testing"
)

// No provider-positive claim: the actual root's shared Turns is closed before
// sending, so source user-message persistence and genuine closed-owner failure
// are exercised without launching an installed/private agent.
func TestIntegratedProductRefinementUsesActualSharedOwnersAndCapturedProfile(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	draft := productMountedDraft(t, f, token, ws)
	ctx := context.Background()
	path := "/api/v1/product/stories/" + draft.Story.ID + "/refinement-threads"
	status(t, call(t, f.app.handler, "POST", path, `{}`, "", nil), 401)
	w := call(t, f.app.handler, "POST", path, `{"title":"Actual mounted refinement"}`, token, nil)
	status(t, w, 200)
	var thread productrepo.RefinementThread
	if e := json.Unmarshal(w.Body.Bytes(), &thread); e != nil {
		t.Fatal(e)
	}
	if thread.StoryID != draft.Story.ID || thread.WorkspaceID != ws {
		t.Fatal(thread)
	}
	stored, e := f.app.product.repo.GetRefinementThread(ctx, thread.ID)
	if e != nil || stored == nil || stored.CWD != thread.CWD {
		t.Fatal(stored, e)
	}
	detailPath := "/api/v1/product/refinement-threads/" + thread.ID
	status(t, call(t, f.app.handler, "GET", path, "", token, nil), 200)
	w = call(t, f.app.handler, "GET", detailPath, "", token, nil)
	status(t, w, 200)
	var detail struct {
		Thread   productrepo.RefinementThread    `json:"thread"`
		Messages []productrepo.RefinementMessage `json:"messages"`
	}
	if e = json.Unmarshal(w.Body.Bytes(), &detail); e != nil || detail.Messages == nil || len(detail.Messages) != 0 {
		t.Fatal(w.Body.String(), e)
	}
	status(t, call(t, f.app.handler, "POST", detailPath+"/stop", `{"turn_id":"not-running"}`, token, nil), 200)
	status(t, call(t, f.app.handler, "POST", detailPath+"/archive", "", token, nil), 200)
	if e = f.app.database.assistant.turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", detailPath+"/messages", `{"body":"Source mounted recorded request","turn_id":"mounted-no-process"}`, token, nil), 409)
	rows, e := f.app.product.repo.ListRefinementMessages(ctx, thread.ID)
	if e != nil || len(rows) != 1 || rows[0].Role != "user" || rows[0].Body != "Source mounted recorded request" {
		t.Fatal(rows, e)
	}
}
