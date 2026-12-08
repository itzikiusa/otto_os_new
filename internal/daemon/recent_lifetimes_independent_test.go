package daemon

import (
	"context"
	"net/http/httptest"
	"otto/internal/channels"
	"otto/internal/secrets"
	"otto/internal/state"
	"testing"
	"time"
)

func TestIndependentRecentMountsShareSameOwnersAndRemainInert(t *testing.T) {
	factory := channels.NewTransports(channels.TransportOptions{})
	selected := secrets.NewFileStore(t.TempDir())
	view := &shareHostView{port: 17443, live: true}
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = selected
		o.ChannelTransports = factory
		o.shareTransport = view
	})
	_, token := seedAccount(t, f, "independent-recent-mounts", true)
	if f.app.otpMailer == nil || !f.app.otpMailer.UsesStore(f.store) {
		t.Fatal("default actual OTP owner missing or foreign store")
	}
	if f.app.automation.transports != factory || f.app.channels.transports != factory || !f.app.delivery.UsesTransports(factory) || !f.app.delivery.UsesSecrets(selected) {
		t.Fatal("shared sender factory/credentials split")
	}
	if !f.app.share.service.UsesStore(f.store) || f.app.share.control != nil {
		t.Fatal("custom credentials invented managed control")
	}
	if f.app.activitySummary.manager != f.app.sessions {
		t.Fatal("new modules duplicated session/state owners")
	}
	insightsStatus := 200
	if builtinInsightsEditionDisabled {
		insightsStatus = 501
		if f.app.insights.service != nil {
			t.Fatal("plugin-only Insights constructed the bundled service")
		}
	} else if f.app.insights.service == nil || !f.app.insights.service.UsesStore(f.store) || !f.app.insights.service.UsesManager(f.app.sessions) {
		t.Fatal("Insights duplicated session/state owners")
	}
	if f.app.bundledSkills.service.Library() != f.app.mcpBoot.options.contextLibrary {
		t.Fatal("bundled skills duplicated captured library")
	}
	if f.app.started {
		t.Fatal("direct handler composition activated producers")
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/admin/secrets/status", "", token, nil), 404)
	w := call(t, f.app.handler, "GET", "/api/v1/security-posture", "", token, nil)
	status(t, w, 200)
	if n := jsonBody(t, w)["network_listener_port"]; n != float64(17443) {
		t.Fatal("actual captured view ignored", n)
	}
	view.live = false
	w = call(t, f.app.handler, "GET", "/api/v1/security-posture", "", token, nil)
	status(t, w, 200)
	if jsonBody(t, w)["network_listener_port"] != nil {
		t.Fatal("posture cached old serving fact")
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/insights/config", "", token, nil), insightsStatus)
	status(t, call(t, f.app.handler, "GET", "/api/v1/library/bundled", "", token, nil), 200)
}

func TestIndependentWholeApplicationCloseJoinsNewModuleIO(t *testing.T) {
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = secrets.NewFileStore(t.TempDir()) })
	_, token := seedAccount(t, f, "independent-close-owner", true)
	body := &automationBlockedBody{entered: make(chan struct{}), closed: make(chan struct{}), release: make(chan struct{}), readDone: make(chan struct{})}
	req := httptest.NewRequest("PUT", "/api/v1/insights/config", body)
	req.Host = "localhost"
	req.RemoteAddr = "127.0.0.1:32123"
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	handled := make(chan struct{})
	go func() { defer close(handled); f.app.handler.ServeHTTP(httptest.NewRecorder(), req) }()
	select {
	case <-body.entered:
	case <-time.After(2 * time.Second):
		close(body.release)
		t.Fatal("newly mounted Insights did not admit actual body")
	}
	done := make(chan struct{})
	go func() { f.app.Close(); close(done) }()
	select {
	case <-body.closed:
	case <-time.After(2 * time.Second):
		close(body.release)
		t.Fatal("app cancellation did not interrupt original body")
	}
	select {
	case <-done:
		close(body.release)
		t.Fatal("app returned before original body callback joined")
	default:
	}
	if e := f.store.Reader.Ping(); e != nil {
		close(body.release)
		t.Fatal("borrowed store released while request still owned", e)
	}
	close(body.release)
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("app close did not join")
	}
	<-handled
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("application closed borrowed store", e)
	}
	if e := f.app.otpMailer.SendOTP(context.Background(), "none", "private@example.invalid", "123456"); e == nil {
		t.Fatal("closed OTP owner accepted new delivery")
	}
	for _, p := range []string{"/api/v1/insights/config", "/api/v1/library/bundled", "/api/v1/workspaces/private/activity/summary", "/api/v1/admin/secrets/status"} {
		status(t, call(t, f.app.handler, "HEAD", p, "", token, nil), 503)
	}
}
