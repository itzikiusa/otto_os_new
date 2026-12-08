package daemon

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/handover"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"strings"
	"testing"
	"time"
)

func handoverActualFixture(t *testing.T) (*bootFixture, string, string, sessionmodel.Session, sessionmodel.Session) {
	t.Helper()
	f, token, ws := workbenchActualFixture(t)
	a, e := auth.New(f.store).Authenticate(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	makeRow := func(title string) sessionmodel.Session {
		r, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws, Kind: sessionmodel.Agent, Provider: "codex", Title: title, CWD: t.TempDir(), CreatedBy: a.EffectiveUser.ID, Meta: json.RawMessage(`{}`)})
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	return f, token, ws, makeRow("source"), makeRow("target")
}
func TestIntegratedHandoverActualSessionAuthorityAndEmptyBrief(t *testing.T) {
	t.Parallel()
	f, token, ws, source, target := handoverActualFixture(t)
	base := "/api/v1/sessions/" + source.ID + "/handover"
	w := call(t, f.app.handler, "POST", base+"/brief", `{"include_git":false}`, token, nil)
	status(t, w, 200)
	var brief handover.BriefResponse
	if e := json.Unmarshal(w.Body.Bytes(), &brief); e != nil || brief.Brief != "" || brief.Fallback || brief.HadContext {
		t.Fatal(w.Body.String(), e)
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/sessions/%ff/handover/brief", `{}`, token, nil), 400)
	head := call(t, f.app.handler, "HEAD", base, "", token, nil)
	status(t, head, 405)
	if head.Body.Len() != 0 || head.Header().Get("Allow") != "POST" {
		t.Fatal(head.Body.String(), head.Header())
	}
	status(t, call(t, f.app.handler, "POST", base, `{"target":{"kind":"existing_session","session_id":"`+source.ID+`"}}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", base, `{"target":{"kind":"new_agent","provider":" shell "}}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", "/api/v1/sessions/"+target.ID+"/handover/retry", `{"delivery_id":"none"}`, token, nil), 400)
	status(t, call(t, f.app.handler, "POST", "/api/v1/sessions/"+target.ID+"/handover/acknowledge", `{"delivery_id":"none"}`, token, nil), 400)
	user, ut := seedAccount(t, f, "handover-member", false)
	ctx := context.Background()
	if e := f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base, "", ut, nil), 403)
	if e := f.app.grants.SetGrants(ctx, user.ID, []access.Grant{{Feature: access.Agents, Capability: access.Edit}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", base, "", ut, nil), 405)
	if e := workspaces.New(f.store).SetMember(ctx, ws, user.ID, workspaces.Editor); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", base+"/brief", `{"include_git":false}`, ut, nil), 403)
	if e := workspaces.New(f.store).SetMember(ctx, ws, user.ID, workspaces.Admin); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "POST", base+"/brief", `{"include_git":false}`, ut, nil), 200)
}
func TestIntegratedHandoverAcknowledgementArchivesOnlyPreservedSentDelivery(t *testing.T) {
	t.Parallel()
	f, token, _, source, target := handoverActualFixture(t)
	ctx := context.Background()
	d := handover.Delivery{ID: "saved", SourceID: source.ID, State: "sent", Brief: "reviewed", ArchiveSource: true}
	d.UpdatedAt = source.CreatedAt
	raw, e := json.Marshal(map[string]any{"handover": d, "handover_pending": false, "handover_from": source.ID})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.app.sessions.UpdateMeta(ctx, target.ID, raw); e != nil {
		t.Fatal(e)
	}
	p := "/api/v1/sessions/" + target.ID + "/handover/acknowledge"
	status(t, call(t, f.app.handler, "POST", p, `{"delivery_id":"stale"}`, token, nil), 409)
	row, e := f.app.sessions.Get(ctx, source.ID)
	if e != nil || row.Archived {
		t.Fatal(row, e)
	}
	for i := 0; i < 2; i++ {
		status(t, call(t, f.app.handler, "POST", p, `{"delivery_id":"saved"}`, token, nil), 200)
	}
	row, e = f.app.sessions.Get(ctx, source.ID)
	if e != nil || !row.Archived {
		t.Fatal(row, e)
	}
	row, e = f.app.sessions.Get(ctx, target.ID)
	if e != nil || !strings.Contains(string(row.Meta), `"state":"acknowledged"`) {
		t.Fatal(string(row.Meta), e)
	}
}
func TestIntegratedHandoverReviewedDeliveryPreservesPendingAndJoinsCloseWithoutSpawning(t *testing.T) {
	t.Parallel()
	f, token, _, source, target := handoverActualFixture(t)
	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	if f.app.sessions.LiveCount() != 0 {
		t.Fatal("fixture unexpectedly native")
	}
	p := "/api/v1/sessions/" + source.ID + "/handover"
	out := call(t, f.app.handler, "POST", p, `{"target":{"kind":"existing_session","session_id":"`+target.ID+`"},"brief":"reviewed <brief>","archive_source":true}`, token, nil)
	status(t, out, 200)
	var row sessionmodel.Session
	if e := json.Unmarshal(out.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	var meta struct {
		Pending  bool              `json:"handover_pending"`
		Delivery handover.Delivery `json:"handover"`
	}
	if e := json.Unmarshal(row.Meta, &meta); e != nil || !meta.Pending || meta.Delivery.State != "preparing" {
		t.Fatal(out.Body.String(), e)
	}
	observed := false
	observeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for !observed {
		event, e := sub.Recv(observeCtx)
		if e != nil {
			t.Fatal("real handover metadata event missing", e)
		}
		if event.TypeName() != "session_meta_updated" {
			continue
		}
		raw, _ := json.Marshal(event)
		var update struct {
			SessionID string          `json:"session_id"`
			Meta      json.RawMessage `json:"meta"`
		}
		if e = json.Unmarshal(raw, &update); e != nil {
			t.Fatal(e)
		}
		if update.SessionID == target.ID {
			var changed struct {
				Pending bool `json:"handover_pending"`
			}
			json.Unmarshal(update.Meta, &changed)
			observed = changed.Pending
		}
	}
	done := make(chan struct{})
	go func() { f.app.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("accepted handover worker did not join")
	}
	current, e := sessionsrepo.New(f.store).Get(context.Background(), source.ID)
	if e != nil || current.Archived {
		t.Fatal("source archived without acknowledgement", current, e)
	}
	current, e = sessionsrepo.New(f.store).Get(context.Background(), target.ID)
	if e != nil {
		t.Fatal("borrowed store closed", e)
	}
	json.Unmarshal(current.Meta, &meta)
	if !meta.Pending || (meta.Delivery.State != "preparing" && meta.Delivery.State != "awaiting_target") {
		t.Fatal(string(current.Meta))
	}
	status(t, call(t, f.app.handler, "POST", p+"/brief", `{}`, token, nil), 503)
}
func TestIntegratedHandoverCredentialsBeforeBodyAndAcceptedBodyShutdown(t *testing.T) {
	t.Parallel()
	f, token, _, source, _ := handoverActualFixture(t)
	p := "/api/v1/sessions/" + source.ID + "/handover/brief"
	a, e := auth.New(f.store).Authenticate(context.Background(), token)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		actor auth.Context
		want  string
	}{{func() auth.Context { x := a; x.MCPOnly = true; return x }(), "mcp-restricted"}, {func() auth.Context { x := a; sid := "missing"; x.ManagedSessionID = &sid; return x }(), "read-only"}, {func() auth.Context {
		x := a
		x.Scope = &auth.SessionScope{SessionID: source.ID, OTPPending: true}
		return x
	}(), "email-OTP"}, {func() auth.Context { x := a; x.Scope = &auth.SessionScope{SessionID: source.ID}; return x }(), "single session"}} {
		body := newUsageStalledBody()
		r := httptest.NewRequest("POST", p, nil)
		r.Host = "localhost"
		r.RemoteAddr = "127.0.0.1:1234"
		r.Header.Set("Content-Type", "application/json")
		r.Body = body
		r = r.WithContext(context.WithValue(r.Context(), resolvedFeatureKey{}, tc.actor))
		w := httptest.NewRecorder()
		f.app.handler.ServeHTTP(w, r)
		if w.Code != 403 || !strings.Contains(w.Body.String(), tc.want) {
			t.Fatal(w.Code, w.Body.String())
		}
		usageBodyUntouched(t, body)
		body.Close()
	}
	body := newUsageStalledBody()
	defer body.Close()
	r := httptest.NewRequest("POST", p, nil)
	r.Host = "localhost"
	r.RemoteAddr = "127.0.0.1:1234"
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Authorization", "Bearer "+token)
	r.Body = body
	finished := make(chan struct{})
	go func() { defer close(finished); f.app.handler.ServeHTTP(httptest.NewRecorder(), r) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("body never entered")
	}
	closed := make(chan struct{})
	go func() { f.app.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		body.Close()
		<-closed
		t.Fatal("Close did not interrupt accepted handover body")
	}
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("accepted request escaped Close")
	}
}
