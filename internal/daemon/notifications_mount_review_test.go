package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/auth"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
)

func TestIndependentMountedNotificationsExemptVisibilityAndExtraction(t *testing.T) {
	f := integrated(t, nil)
	ctx := context.Background()
	owner, root := seedAccount(t, f, "notice-review-root", true)
	alice, token := seedAccount(t, f, "notice-review-alice", false)
	bob, _ := seedAccount(t, f, "notice-review-bob", false)
	repo, e := notifications.New(f.store)
	if e != nil {
		t.Fatal(e)
	}
	create := func(title string, user *string) notifications.Notice {
		n, e := repo.Create(ctx, notifications.NewNotice{Kind: events.NoticeKindSystem, Severity: events.NoticeSeverityInfo, Title: title, Body: "private", UserID: user})
		if e != nil {
			t.Fatal(e)
		}
		return n
	}
	global := create("global", nil)
	own := create("own", &alice.ID)
	foreign := create("foreign", &bob.ID)
	// Source policy::Exempt: an ordinary user with no feature grant sees exactly
	// their own plus global rows, and cannot mutate globals or another owner.
	out := call(t, f.app.handler, "GET", "/api/v1/notifications", "", token, nil)
	status(t, out, 200)
	var rows []notifications.Notice
	if e = json.Unmarshal(out.Body.Bytes(), &rows); e != nil {
		t.Fatal(e)
	}
	seen := map[string]bool{}
	for _, n := range rows {
		seen[n.ID] = true
	}
	if len(rows) != 2 || !seen[global.ID] || !seen[own.ID] || seen[foreign.ID] {
		t.Fatal("visibility", rows)
	}
	for _, n := range []notifications.Notice{global, foreign} {
		status(t, call(t, f.app.handler, "POST", "/api/v1/notifications/"+n.ID+"/read", "", token, nil), 204)
		stored, e := repo.Get(ctx, n.ID)
		if e != nil || stored.Read {
			t.Fatal("cross-owner/global mutation", stored, e)
		}
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/notifications/"+own.ID+"/read", "", token, nil), 204)
	stored, e := repo.Get(ctx, own.ID)
	if e != nil || !stored.Read {
		t.Fatal(stored, e)
	}
	head := call(t, f.app.handler, "HEAD", "/api/v1/notifications", "", token, nil)
	status(t, head, 200)
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") == "0" {
		t.Fatal("HEAD representation lost", head.Header(), head.Body.String())
	}
	head = call(t, f.app.handler, "HEAD", "/api/v1/notifications", "", "", nil)
	status(t, head, 401)
	if head.Body.Len() != 0 {
		t.Fatal("HEAD auth error leaked body")
	}
	status(t, call(t, f.app.handler, "PUT", "/api/v1/notifications/settings", "{", token, nil), 400)
	body := `{"expiry_threshold_days":3,"native_enabled":true,"session_events":true}`
	status(t, call(t, f.app.handler, "PUT", "/api/v1/notifications/settings", body, token, nil), 403)
	status(t, call(t, f.app.handler, "PUT", "/api/v1/notifications/settings", body, root, nil), 200)
	ws, e := workspaces.New(f.store).Create(ctx, "private notification credentials", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, CreatedBy: owner.ID, Provider: "claude", Kind: sessionmodel.Agent, CWD: ws.RootPath, Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	tokens := auth.New(f.store)
	agent, _, e := tokens.IssueSessionAPIToken(ctx, owner.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := tokens.IssueMCPToken(ctx, owner.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := tokens.IssueShareToken(ctx, owner.ID, row.ID, auth.Editor, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct{ token, want string }{{mcp, "mcp-restricted"}, {agent, "cannot administer Otto"}, {share, "cannot administer Otto"}} {
		out = call(t, f.app.handler, "PUT", "/api/v1/notifications/settings", "{", tc.token, nil)
		if out.Code != 403 || !strings.Contains(out.Body.String(), tc.want) {
			t.Fatal(out.Code, out.Body.String(), tc.want)
		}
	}
	// Direct is_root row visibility remains source behavior for agent credentials;
	// RootAuthority withholding belongs only at explicit require_root helpers.
	out = call(t, f.app.handler, "GET", "/api/v1/notifications", "", agent, nil)
	status(t, out, 200)
	if e = json.Unmarshal(out.Body.Bytes(), &rows); e != nil || len(rows) != 3 {
		t.Fatal("agent-root direct visibility changed", rows, e)
	}
	if _, e = f.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	out = call(t, f.app.handler, "POST", "/api/v1/notifications/"+foreign.ID+"/read", "", agent, nil)
	if out.Code != 403 || !strings.Contains(out.Body.String(), "read-only") {
		t.Fatal(out.Code, out.Body.String())
	}
}

func TestIndependentMountedNotificationEventAndChronoPrecision(t *testing.T) {
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "notice-review-event-root", true)
	sub := f.app.eventBus.Subscribe()
	defer sub.Close()
	notice, e := f.app.notifications.service.Create(context.Background(), notifications.NewNotice{Kind: events.NoticeKindSystem, Severity: events.NoticeSeverityInfo, Title: "event precision", UserID: &owner.ID})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		event, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if n, ok := event.(events.Notification); ok && n.Notice.ID == notice.ID {
			if n.Notice.CreatedAt != notice.CreatedAt || n.UserID == nil || *n.UserID != owner.ID {
				t.Fatal("notification payload lost persisted precision/owner", n)
			}
			break
		}
	}
	// A fixed source-valid leap timestamp falsifies accidental time.Time or
	// millisecond conversion in persisted notice -> mounted HTTP serialization.
	stamp := "2016-12-31T23:59:60.123456789Z"
	if _, e = f.store.Writer.Exec(`UPDATE notifications SET created_at=? WHERE id=?`, stamp, notice.ID); e != nil {
		t.Fatal(e)
	}
	out := call(t, f.app.handler, "GET", "/api/v1/notifications", "", token, nil)
	status(t, out, 200)
	if !strings.Contains(out.Body.String(), `"created_at":"`+stamp+`"`) {
		t.Fatal("source Chrono identity/precision lost", out.Body.String())
	}
}

func TestIndependentMountedNotificationLifetimeJoinsOriginalBody(t *testing.T) {
	f := integrated(t, nil)
	probe := f.app.eventBus.Subscribe()
	defer probe.Close()
	_, token := seedAccount(t, f, "notice-review-lifetime-root", true)
	flag := &atomic.Bool{}
	body := &usageJoinCloseBody{usageStalledBody: newUsageStalledBody(), started: make(chan struct{}), mayReturn: make(chan struct{}), deadline: flag}
	var once sync.Once
	release := func() { once.Do(func() { close(body.mayReturn) }) }
	defer release()
	defer body.usageStalledBody.Close()
	req := usageBodyRequest(body, token)
	req.URL.Path = "/api/v1/notifications/settings"
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:1234"
	writer := &usageDeadlineWriter{ResponseRecorder: httptest.NewRecorder(), deadline: flag, wrote: make(chan struct{})}
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(writer, req) }()
	select {
	case <-body.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("mounted body not read")
	}
	closed := make(chan struct{})
	go func() { defer close(closed); f.app.Close() }()
	select {
	case <-body.started:
	case <-time.After(3 * time.Second):
		t.Fatal("original body callback not started")
	}
	if !flag.Load() || body.closedBeforeDeadline.Load() {
		t.Error("read deadline lost through root writer wrappers")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Error("borrowed Store closed before notification callback joined", e)
	}
	if _, e := f.app.eventBus.Publish(events.NotificationsChanged{UserID: "private-review"}); e != nil {
		t.Error("borrowed bus closed before notification callback joined", e)
	}
	receiveCtx, receiveCancel := context.WithTimeout(context.Background(), time.Second)
	defer receiveCancel()
	for {
		event, e := probe.Recv(receiveCtx)
		if e != nil {
			t.Fatal("owned bus probe could not receive before callback join", e)
		}
		if changed, ok := event.(events.NotificationsChanged); ok && changed.UserID == "private-review" {
			break
		}
	}

	select {
	case <-closed:
		t.Fatal("app.Close returned before original body callback joined")
	case <-time.After(20 * time.Millisecond):
	}
	release()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("application Close did not join")
	}
	select {
	case <-handled:
	case <-time.After(time.Second):
		t.Fatal("accepted mounted handler not joined")
	}
	if e := f.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
	if _, e := f.app.eventBus.Publish(events.NotificationsChanged{UserID: "private-after-close"}); !errors.Is(e, events.ErrClosed) {
		t.Fatal("joined application did not close actual event bus", e)
	}

}
