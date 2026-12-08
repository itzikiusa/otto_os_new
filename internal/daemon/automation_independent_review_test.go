package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/automation"
	"otto/internal/identity"
	"otto/internal/workspaces"
	"testing"
	"time"
)

func TestIndependentAutomationCloseInterruptsActualResponseWrite(t *testing.T) {
	f := newAutomationHostFixture(t)
	w := &reviewProofBlockedWriter{header: make(http.Header), entered: make(chan struct{}), release: make(chan struct{})}
	handled := make(chan struct{})
	req := httptest.NewRequest("GET", "/api/v1/workspaces/"+f.base.session.WorkspaceID+"/scheduled-tasks", nil)
	req.Header.Set("Authorization", "Bearer "+f.base.token)
	go func() { defer close(handled); f.runtime.ServeHTTP(w, req) }()
	defer func() { _ = w.SetWriteDeadline(time.Now()); <-handled }()
	select {
	case <-w.entered:
	case <-time.After(time.Second):
		t.Fatal("actual selected-state list never reached response write")
	}
	closed := make(chan struct{})
	go func() { f.runtime.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(250 * time.Millisecond):
		_ = w.SetWriteDeadline(time.Now())
		<-closed
		t.Fatal("automation.Close did not interrupt and join admitted actual response write")
	}
	select {
	case <-handled:
	default:
		t.Fatal("Close returned before actual handler joined")
	}
}
func TestIndependentScheduledHEADUsesExactSourceFeatureRungs(t *testing.T) {
	f := newAutomationHostFixture(t)
	ctx := context.Background()
	ws := f.base.session.WorkspaceID
	w := usageHostRequest(f.handler, "POST", "/api/v1/workspaces/"+ws+"/scheduled-tasks", `{"name":"private head task","provider":"shell","prompt":"never run","enabled":false,"schedule":{"cadence":"interval","every_min":60},"destination":{"type":"none"}}`, f.base.token)
	if w.Code != 200 {
		t.Fatal(w.Code)
	}
	var task automation.ScheduledTask
	if e := json.Unmarshal(w.Body.Bytes(), &task); e != nil {
		t.Fatal(e)
	}
	user, e := identity.New(f.base.store).Create(ctx, "private-scheduled-viewer", "private-hash", "Viewer", false)
	if e != nil {
		t.Fatal(e)
	}
	if e = workspaces.New(f.base.store).SetMember(ctx, ws, user.ID, workspaces.Viewer); e != nil {
		t.Fatal(e)
	}
	if e = access.NewGrantsRepo(f.base.store).SetGrants(ctx, user.ID, []access.Grant{{Feature: access.ScheduledTasks, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	token, e := auth.New(f.base.store).Issue(ctx, user.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, path := range []string{"/api/v1/workspaces/" + ws + "/scheduled-tasks", "/api/v1/scheduled-tasks/" + task.ID} {
		if got := usageHostRequest(f.handler, "GET", path, "", token); got.Code != 200 {
			t.Errorf("source GET View control %s got%d", path, got.Code)
		}
		got := usageHostRequest(f.handler, "HEAD", path, "", token)
		// pinned source policy.rs75 uses GET alone;1157/1168 choose Edit for HEAD.
		if got.Code != 403 {
			t.Errorf("source HEAD requires scheduled_tasks:edit for %s: got%d want403", path, got.Code)
		}
		if got.Body.Len() != 0 {
			t.Error("source HEAD emitted body")
		}
	}
	// The source deliberately fixes these two shapes at View, even for HEAD.
	for _, path := range []string{"/api/v1/scheduled-tasks/presets", "/api/v1/scheduled-tasks/" + task.ID + "/runs"} {
		got := usageHostRequest(f.handler, "HEAD", path, "", token)
		if got.Code != 200 || got.Body.Len() != 0 {
			t.Errorf("source fixed-View HEAD %s got%d body%d", path, got.Code, got.Body.Len())
		}
	}
}
