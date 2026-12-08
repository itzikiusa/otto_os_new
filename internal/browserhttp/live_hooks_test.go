package browserhttp

import (
	"context"
	"encoding/json"
	"otto/internal/audit"
	"otto/internal/browserlive"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"strings"
	"testing"
	"time"
)

func TestLiveHooksActualAuditEventsApprovals(t *testing.T) {
	f := newLiveFixture(t)
	now := time.Date(2026, 10, 25, 12, 0, 0, 123000000, time.UTC)
	hooks, e := NewServerLiveHooks(LiveHooksOptions{Store: f.store, Events: f.bus, Approvals: mcprepo.NewApprovals(f.store), Now: func() time.Time { return now }})
	liveAssert(t, e == nil, e)
	sub := f.bus.Subscribe()
	defer sub.Close()
	uid := "root"
	hooks.Audit(context.Background(), browserlive.LiveAudit{Action: "browser.live.navigate", UserID: &uid, Target: "tab", Detail: map[string]any{"to": "https://8.8.8.8"}})
	rows, e := audit.New(f.store).List(context.Background(), audit.AuditLogQuery{})
	liveAssert(t, e == nil && len(rows) == 1, e, rows)
	hooks.SessionChanged(browserlive.LiveSessionInfo{WorkspaceID: "w", TabID: "tab", OwnerID: "root", State: browserlive.SessionReady})
	ev, e := sub.TryRecv()
	liveAssert(t, e == nil, e)
	_, ok := ev.(events.BrowserLiveSessionUpdated)
	liveAssert(t, ok, ev)
	hooks.InstallProgress(browserlive.InstallJob{Build: browserlive.Chrome, Version: "1", State: browserlive.InstallDownloading, ReceivedBytes: 10})
	ev, e = sub.TryRecv()
	liveAssert(t, e == nil, e)
	_, ok = ev.(events.BrowserEngineInstallUpdated)
	liveAssert(t, ok, ev)
	shot := "/private/shot.jpg"
	id, e := hooks.RequestApproval(context.Background(), browserlive.OutwardAction{WorkspaceID: "w", TabID: "tab", OwnerID: "root", PageOrigin: "https://shop.example", PageTitle: strings.Repeat("界", 130), Method: "POST", TargetHost: "pay.example", ScreenshotPath: &shot})
	liveAssert(t, e == nil, e)
	a, e := mcprepo.NewApprovals(f.store).Get(context.Background(), id)
	liveAssert(t, e == nil, e)
	liveAssert(t, a.Kind == "browser_action" && a.Tool != nil && *a.Tool == "otto.browser_live" && a.RiskLabel != nil && *a.RiskLabel == "outward", a)
	liveAssert(t, a.Detail != nil && strings.Contains(*a.Detail, strings.Repeat("界", 120)) && !strings.Contains(*a.Detail, strings.Repeat("界", 121)), a.Detail)
	var args map[string]any
	liveAssert(t, json.Unmarshal([]byte(a.ArgsRedactedJSON), &args) == nil)
	liveAssert(t, len(args) == 5 && args["target_host"] == "pay.example" && args["screenshot_path"] == shot, args)
	expires, e := time.Parse(time.RFC3339Nano, *a.ExpiresAt)
	liveAssert(t, e == nil && expires.Equal(now.Add(browserlive.OutwardApprovalTimeout)), a.ExpiresAt, e)
	_, e = f.store.Writer.Exec(`UPDATE mcp_approvals SET status='approved',expires_at=NULL WHERE id=?`, id)
	liveAssert(t, e == nil, e)
	decision := hooks.AwaitApproval(context.Background(), id, time.Second)
	liveAssert(t, decision != nil && *decision)
	a, e = mcprepo.NewApprovals(f.store).Get(context.Background(), id)
	liveAssert(t, e == nil && a.Status == "consumed", a, e)
}

type liveApprovalFixture struct {
	status  string
	consume int
	row     mcp.NewApproval
}

func (a *liveApprovalFixture) Create(ctx context.Context, n mcp.NewApproval) (mcp.ApprovalRow, error) {
	a.row = n
	return mcp.ApprovalRow{ID: "approval"}, nil
}
func (a *liveApprovalFixture) Get(context.Context, string) (mcp.ApprovalRow, error) {
	return mcp.ApprovalRow{Status: a.status}, nil
}
func (a *liveApprovalFixture) Consume(context.Context, string) (bool, error) {
	a.consume++
	return true, nil
}
func TestLiveHooksAwaitTerminalAndTimeout(t *testing.T) {
	f := newLiveFixture(t)
	for _, state := range []string{"denied", "expired", "cancelled", "consumed"} {
		repo := &liveApprovalFixture{status: state}
		h, e := NewServerLiveHooks(LiveHooksOptions{Store: f.store, Events: f.bus, Approvals: repo})
		liveAssert(t, e == nil, e)
		decision := h.AwaitApproval(context.Background(), "x", time.Second)
		liveAssert(t, decision != nil && !*decision && repo.consume == 0, state)
	}
	repo := &liveApprovalFixture{status: "pending"}
	h, e := NewServerLiveHooks(LiveHooksOptions{Store: f.store, Events: f.bus, Approvals: repo})
	liveAssert(t, e == nil, e)
	liveAssert(t, h.AwaitApproval(context.Background(), "x", 0) == nil)
	repo.status = "approved"
	d := h.AwaitApproval(context.Background(), "x", time.Second)
	liveAssert(t, d != nil && *d && repo.consume == 1)
}
