//go:build (darwin || linux) && cgo

package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/auth"
	"testing"
)

func TestNativeDaemonControlMountedMethodsAndActualScopedActors(t *testing.T) {
	f, token, _, row, audit := serverBridgeFixture(t, false)
	ctx := context.Background()
	prefix := "/api/v1/sessions/" + row.ID
	control := call(t, f.app.handler, "GET", prefix+"/control", "", token, nil)
	status(t, control, 200)
	var c struct {
		Epoch string `json:"epoch"`
	}
	if e := json.Unmarshal(control.Body.Bytes(), &c); e != nil || c.Epoch == "" {
		t.Fatal("actual mounted control snapshot absent", control.Body.String(), e)
	}
	head := call(t, f.app.handler, "HEAD", prefix+"/control", "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD control wrote a body")
	}
	for _, action := range []string{"attach", "turn", "interrupt", "resume"} {
		path := prefix + "/control/" + action
		status(t, call(t, f.app.handler, "POST", path, `{}`, "", nil), 401)
		// Existing strict decoder proves authenticated route dispatch; body is not
		// accepted and must never start, attach, interrupt or resume a provider.
		status(t, call(t, f.app.handler, "POST", path, `{}`, token, nil), 400)
	}
	if len(serverBridgeRequests(t, audit)) != 0 {
		t.Fatal("missing/invalid control body caused native work")
	}
	actor, e := auth.New(f.store).Authenticate(ctx, token)
	if e != nil {
		t.Fatal(e)
	}
	outsider, outsiderToken := seedAccount(t, f, "native-mount-outsider", false)
	if e = f.app.grants.SetGrants(ctx, outsider.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", prefix+"/control", "", outsiderToken, nil), 403)
	for _, action := range []string{"attach", "turn", "interrupt", "resume"} {
		status(t, call(t, f.app.handler, "POST", prefix+"/control/"+action, `{}`, outsiderToken, nil), 403)
	}
	tokens := auth.New(f.store)
	viewer, _, e := tokens.IssueShareToken(ctx, actor.EffectiveUser.ID, row.ID, auth.Viewer, 120, nil)
	if e != nil {
		t.Fatal(e)
	}
	editor, _, e := tokens.IssueShareToken(ctx, actor.EffectiveUser.ID, row.ID, auth.Editor, 120, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, share := range []string{viewer, editor} {
		status(t, call(t, f.app.handler, "GET", prefix+"/control", "", share, nil), 200)
	}
	for _, action := range []string{"attach", "turn", "interrupt", "resume"} {
		status(t, call(t, f.app.handler, "POST", prefix+"/control/"+action, `{}`, viewer, nil), 403)
	}
	for _, action := range []string{"attach", "resume"} {
		status(t, call(t, f.app.handler, "POST", prefix+"/control/"+action, `{}`, editor, nil), 403)
	}
	mcp, e := tokens.IssueMCPToken(ctx, actor.EffectiveUser.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", prefix+"/control", "", mcp, nil), 403)
	own, _, e := tokens.IssueSessionAPIToken(ctx, actor.EffectiveUser.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", prefix+"/control/attach", `{"epoch":"`+c.Epoch+`"}`, token, nil), 200)
	// Share Editor keeps the existing typed-turn right; it still cannot attach.
	status(t, call(t, f.app.handler, "POST", prefix+"/control/turn", `{"epoch":"`+c.Epoch+`","text":"shared native prompt"}`, editor, nil), 200)
	// The actual bound agent credential retains its own current-turn interrupt.
	status(t, call(t, f.app.handler, "POST", prefix+"/control/interrupt", `{"epoch":"`+c.Epoch+`","expected_turn_id":"`+serverBridgeTurn+`"}`, own, nil), 200)
	rows := serverBridgeRequests(t, audit)
	if len(rows) != 3 || rows[0].Method != "thread/start" || rows[1].Method != "turn/start" || rows[2].Method != "turn/interrupt" {
		t.Fatalf("mounted control changed protocol/authorization effects: %+v", rows)
	}
	// Already-live resume has a real semantic conflict, not an absent route.
	status(t, call(t, f.app.handler, "POST", prefix+"/control/resume", `{"epoch":"`+c.Epoch+`"}`, token, nil), 409)
	if len(serverBridgeRequests(t, audit)) != 3 {
		t.Fatal("live resume replayed native RPC")
	}
	status(t, call(t, f.app.handler, "GET", prefix, "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", prefix+"/input", `{"text":"draft","submit":false}`, token, nil), 409)
	status(t, call(t, f.app.handler, "POST", prefix+"/message", `{"text":"share must not gain message authority"}`, editor, nil), 403)
	if len(serverBridgeRequests(t, audit)) != 3 {
		t.Fatal("legacy raw/share route changed native state")
	}
}
