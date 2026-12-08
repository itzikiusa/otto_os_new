package browserhttp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"otto/internal/audit"
	"otto/internal/browserlive"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/orderedjson"
	"otto/internal/state"
	"time"
)

type LiveApprovals interface {
	Create(context.Context, mcp.NewApproval) (mcp.ApprovalRow, error)
	Get(context.Context, string) (mcp.ApprovalRow, error)
	Consume(context.Context, string) (bool, error)
}
type LiveHooksOptions struct {
	Store     *state.Store
	Events    *events.Bus
	Approvals LiveApprovals
	Now       func() time.Time
	After     func(time.Duration) <-chan time.Time
}
type ServerLiveHooks struct{ options LiveHooksOptions }

func NewServerLiveHooks(o LiveHooksOptions) (*ServerLiveHooks, error) {
	if o.Store == nil || o.Store.Reader == nil || o.Store.Writer == nil || o.Events == nil {
		return nil, errors.New("live hooks require actual state and event bus")
	}
	if nilDependency(o.Approvals) {
		o.Approvals = mcprepo.NewApprovals(o.Store)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.After == nil {
		o.After = time.After
	}
	return &ServerLiveHooks{o}, nil
}
func (h *ServerLiveHooks) Audit(ctx context.Context, e browserlive.LiveAudit) {
	raw, err := orderedjson.Marshal(e.Detail)
	if err != nil {
		slog.Warn("browser live audit serialization failed", "action", e.Action, "error", err)
		return
	}
	detail := json.RawMessage(raw)
	target := e.Target
	_, err = audit.New(h.options.Store).Insert(ctx, audit.NewAuditEntry{UserID: e.UserID, Action: e.Action, Target: &target, Detail: &detail})
	if err != nil {
		slog.Warn("browser live audit insert failed", "action", e.Action, "error", err)
	}
}
func (h *ServerLiveHooks) SessionChanged(i browserlive.LiveSessionInfo) {
	_, _ = h.options.Events.Publish(events.BrowserLiveSessionUpdated{WorkspaceID: i.WorkspaceID, TabID: i.TabID, OwnerID: i.OwnerID, State: string(i.State)})
}
func (h *ServerLiveHooks) InstallProgress(j browserlive.InstallJob) {
	_, _ = h.options.Events.Publish(events.BrowserEngineInstallUpdated{Build: string(j.Build), Version: j.Version, State: string(j.State), ReceivedBytes: j.ReceivedBytes, TotalBytes: j.TotalBytes, Error: j.Error})
}
func (h *ServerLiveHooks) RequestApproval(ctx context.Context, a browserlive.OutwardAction) (string, error) {
	page := ""
	if a.PageTitle != "" {
		r := []rune(a.PageTitle)
		if len(r) > 120 {
			r = r[:120]
		}
		page = ", page \"" + string(r) + "\""
	}
	detail := fmt.Sprintf("An agent driving the remote browser wants to %s → %s (from %s%s). Approving lets this one request go through.", a.Method, a.TargetHost, a.PageOrigin, page)
	if a.ScreenshotPath != nil {
		detail += "\nScreenshot before the action: " + *a.ScreenshotPath
	}
	args := orderedjson.New()
	args.Set("tab_id", a.TabID)
	args.Set("method", a.Method)
	args.Set("target_host", a.TargetHost)
	args.Set("page_origin", a.PageOrigin)
	args.Set("screenshot_path", a.ScreenshotPath)
	raw, e := orderedjson.Marshal(args)
	if e != nil {
		return "", e
	}
	expires, _ := chronotime.FromTime(h.options.Now().Add(browserlive.OutwardApprovalTimeout))
	server, tool, risk, agent := "otto", "otto.browser_live", "outward", "agent"
	expiry := expires.String()
	row, e := h.options.Approvals.Create(ctx, mcp.NewApproval{WorkspaceID: &a.WorkspaceID, Kind: "browser_action", ServerName: &server, Tool: &tool, Title: a.Title(), Detail: &detail, ArgsRedactedJSON: string(raw), RiskLabel: &risk, RequestedBy: &a.OwnerID, RequestedByKind: &agent, ExpiresAt: &expiry})
	return row.ID, e
}
func (h *ServerLiveHooks) AwaitApproval(ctx context.Context, id string, timeout time.Duration) *bool {
	deadline := h.options.Now().Add(timeout)
	for {
		if a, e := h.options.Approvals.Get(ctx, id); e == nil {
			switch a.Status {
			case "approved":
				_, _ = h.options.Approvals.Consume(ctx, id)
				v := true
				return &v
			case "denied", "expired", "cancelled", "consumed":
				v := false
				return &v
			}
		}
		if !h.options.Now().Before(deadline) {
			return nil
		}
		select {
		case <-h.options.After(time.Second):
		case <-ctx.Done():
			return nil
		}
	}
}

var _ browserlive.LiveHooks = (*ServerLiveHooks)(nil)
