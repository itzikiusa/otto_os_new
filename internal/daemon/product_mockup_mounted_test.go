package daemon

import (
	"context"
	"otto/internal/productrepo"
	"strings"
	"testing"
)

// The actual app's shared Turns is closed before a valid request: this verifies
// genuine composition/admission/cleanup without launching any provider.
func TestIntegratedProductMockupBindsActualRuntimeMediaAndClosedOwnedTurn(t *testing.T) {
	f, token, ws := productMountedFixture(t)
	draft := productMountedDraft(t, f, token, ws)
	ctx := context.Background()
	path := "/api/v1/product/stories/" + draft.Story.ID + "/mockups/assist"
	status(t, call(t, f.app.handler, "POST", path, `{"prompt":"private"}`, "", nil), 401)
	status(t, call(t, f.app.handler, "POST", path, `{}`, token, nil), 422)
	status(t, call(t, f.app.handler, "POST", path, `{"prompt":"private","format":"weird"}`, token, nil), 400)
	if e := f.app.database.assistant.turns.Close(ctx); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.app.handler, "POST", path, `{"prompt":"private actual shared closed turn"}`, token, nil)
	status(t, w, 409)
	if !strings.Contains(w.Body.String(), "agent turn service is closed") {
		t.Fatal("did not reach actual borrowed Turns", w.Body.String())
	}
	rows, e := productrepo.New(f.store).ListAttachmentsForStory(ctx, draft.Story.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal("failed source creation retained Generating artifact", rows, e)
	}
	f.app.Close()
	status(t, call(t, f.app.handler, "POST", path, `{"prompt":"closed host"}`, token, nil), 503)
	if _, e = productrepo.New(f.store).GetStory(ctx, draft.Story.ID); e != nil {
		t.Fatal("closed borrowed Store", e)
	}
}
