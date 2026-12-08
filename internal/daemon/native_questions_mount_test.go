//go:build (darwin || linux) && cgo

package daemon

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"otto/internal/auth"
)

// Uses the already-qualified actual MainApp/owned stdio fixture, not a route
// mock. An empty current request view must not attach a thread or write RPC.
func TestNativeQuestionsMountedActualCredentialAndRouteBoundary(t *testing.T) {
	f, token, _, row, audit := serverBridgeFixture(t, false)
	ctx := context.Background()
	base := "/api/v1/sessions/" + row.ID + "/control/requests"
	answer := base + "/nr_" + strings.Repeat("a", 64) + "/answer"
	status(t, call(t, f.app.handler, "GET", base, "", "", nil), 401)
	status(t, call(t, f.app.handler, "POST", answer, `{}`, "", nil), 401)
	w := call(t, f.app.handler, "GET", base, "", token, nil)
	status(t, w, 200)
	var snapshot struct {
		SessionID string            `json:"session_id"`
		Epoch     string            `json:"epoch"`
		Revision  string            `json:"revision"`
		Requests  []json.RawMessage `json:"requests"`
	}
	if e := json.Unmarshal(w.Body.Bytes(), &snapshot); e != nil || snapshot.SessionID != row.ID || snapshot.Epoch == "" || snapshot.Revision == "" || snapshot.Requests == nil || len(snapshot.Requests) != 0 {
		t.Fatal("actual mounted native request DTO", w.Body.String(), e)
	}
	status(t, call(t, f.app.handler, "POST", answer, `{}`, token, nil), 400)
	tokens := auth.New(f.store)
	actor, e := tokens.Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	viewer, _, e := tokens.IssueShareToken(ctx, actor.EffectiveUser.ID, row.ID, auth.Viewer, 120, nil)
	if e != nil {
		t.Fatal(e)
	}
	editor, _, e := tokens.IssueShareToken(ctx, actor.EffectiveUser.ID, row.ID, auth.Editor, 120, nil)
	if e != nil {
		t.Fatal(e)
	}
	own, _, e := tokens.IssueSessionAPIToken(ctx, actor.EffectiveUser.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := tokens.IssueMCPToken(ctx, actor.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, credential := range []string{viewer, editor, own, mcp} {
		status(t, call(t, f.app.handler, "GET", base, "", credential, nil), 403)
		status(t, call(t, f.app.handler, "POST", answer, `{"epoch":"1","answers":{"q":["A"]}}`, credential, nil), 403)
	}
	if len(serverBridgeRequests(t, audit)) != 0 {
		t.Fatal("request content/denial caused attach, resume or response RPC")
	}
}
