package daemon

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/settings"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type channelsHostFixture struct {
	boot                         *bootFixture
	runtime                      *channelsRuntime
	handler                      http.Handler
	root                         identity.User
	token, workspace             string
	polls                        atomic.Int64
	pollEntered, pollLeft, sends chan struct{}
	secret                       *secrets.FileStore
	factory                      *channels.Transports
}

func newChannelsHostFixture(t *testing.T, root bool) *channelsHostFixture {
	t.Helper()
	f := &channelsHostFixture{pollEntered: make(chan struct{}, 8), pollLeft: make(chan struct{}, 8), sends: make(chan struct{}, 8)}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/actual/botfixture/getUpdates":
			f.polls.Add(1)
			f.pollEntered <- struct{}{}
			<-r.Context().Done()
			f.pollLeft <- struct{}{}
		case "/actual/botfixture/sendMessage":
			var body struct {
				Chat string `json:"chat_id"`
				Text string `json:"text"`
			}
			if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
				t.Error(e)
			}
			if body.Chat != "7" {
				t.Error("unexpected chat")
			}
			f.sends <- struct{}{}
			w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":7}}}`))
		default:
			t.Error("unexpected owned fixture path", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	t.Cleanup(peer.Close)
	home := t.TempDir()
	f.secret = secrets.NewFileStore(filepath.Join(home, "secrets"))
	f.factory = channels.NewTransports(channels.TransportOptions{HTTP: peer.Client(), TelegramAPIBase: peer.URL + "/actual", SlackAPIBase: peer.URL + "/slack"})
	f.boot = integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = f.secret
		o.ChannelTransports = f.factory
		o.Home = func() (string, bool) { return home, true }
		o.Environment = []string{"HOME=" + home, "PATH=", "OTTO_LOOM_ENV=" + filepath.Join(home, "absent-loom")}
	})
	f.root, f.token = seedAccount(t, f.boot, "channels-source-owner", root)
	ws, e := workspaces.New(f.boot.store).Create(context.Background(), "private channels", t.TempDir(), f.root.ID)
	if e != nil {
		t.Fatal(e)
	}
	f.workspace = ws.ID
	if !root {
		if e = f.boot.app.grants.SetGrants(context.Background(), f.root.ID, []access.Grant{{Feature: access.Channels, Capability: access.Edit}}); e != nil {
			t.Fatal(e)
		}
	}
	if e = f.secret.Put("chan-bot-"+ws.ID+"-telegram", "fixture"); e != nil {
		t.Fatal(e)
	}
	if e = channelsrepo.NewIntegrationsRepo(f.boot.store).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: ws.ID, Channel: channelmodel.Telegram, Enabled: true, AllowedUsers: "7", ChannelID: "7"}); e != nil {
		t.Fatal(e)
	}
	f.runtime, e = composeChannels(context.Background(), f.boot.store, auth.New(f.boot.store), authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}, f.boot.app.sessions, f.boot.app.eventBus, f.boot.app.automation, f.boot.options, channelsHostOptions{Slack: channels.SlackReceiveOptions{TempDir: t.TempDir()}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(f.runtime.Close)
	f.handler = dispatchChannels(f.boot.app.handler, f.runtime)
	return f
}
func TestDaemonChannelsConstructionInertAndActualSourcePolicy(t *testing.T) {
	f := newChannelsHostFixture(t, true)
	r := f.runtime
	if r.started || r.supervisor != nil || r.notifier != nil || r.transports != f.factory || r.secrets != f.secret || r.bridge == nil || r.publicBridge == nil || r.bridge == r.publicBridge || r.mirror == r.publicMirror || r.bridge.Admission() != r.publicBridge.Admission() {
		t.Fatal("inert actual shared ownership mismatch")
	}
	select {
	case <-f.pollEntered:
		t.Fatal("constructor started receive")
	case <-time.After(20 * time.Millisecond):
	}
	path := "/api/v1/workspaces/" + f.workspace + "/integrations"
	status(t, call(t, f.handler, "GET", path, "", "", nil), 401)
	status(t, call(t, f.handler, "GET", path, "", f.token, nil), 200)
	w := call(t, f.handler, "HEAD", path, "", f.token, nil)
	status(t, w, 200)
	if w.Body.Len() != 0 {
		t.Fatal("HEAD body")
	}
	status(t, call(t, f.handler, "PATCH", path, "", f.token, nil), 405)
	row, e := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "claude", CreatedBy: f.root.ID, CWD: t.TempDir(), Meta: json.RawMessage(`{"read_only":false}`)})
	if e != nil {
		t.Fatal(e)
	}
	agent, _, e := auth.New(f.boot.store).IssueSessionAPIToken(context.Background(), f.root.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	w = call(t, f.handler, "DELETE", path+"/telegram", "", agent, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "cannot administer Otto") {
		t.Fatal(w.Body.String())
	}
	// Source Outward is only a tag: a writable agent may perform this explicit
	// test against the owned fixture, while a read-only one cannot.
	status(t, call(t, f.handler, "POST", path+"/telegram/test", "", agent, nil), 200)
	select {
	case <-f.sends:
	case <-time.After(time.Second):
		t.Fatal("real owned test send missing")
	}
	if _, e = f.boot.store.Writer.Exec(`UPDATE sessions SET meta_json='{"read_only":true}' WHERE id=?`, row.ID); e != nil {
		t.Fatal(e)
	}
	w = call(t, f.handler, "POST", path+"/telegram/test", "", agent, nil)
	status(t, w, 403)
	if !strings.Contains(w.Body.String(), "read-only") {
		t.Fatal(w.Body.String())
	}
}
func TestDaemonChannelsExplicitStartActualFactoryNotifierAndJoinedClose(t *testing.T) {
	f := newChannelsHostFixture(t, true)
	if e := settings.New(f.boot.store).Put(context.Background(), channels.NotifySelfImprovement, json.RawMessage(`true`)); e != nil {
		t.Fatal(e)
	}
	if e := f.runtime.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := f.runtime.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-f.pollEntered:
	case <-time.After(time.Second):
		t.Fatal("actual factory poll not started")
	}
	if f.runtime.supervisor == nil || f.runtime.notifier == nil || f.boot.app.automation.started {
		t.Fatal("wrong producer owner")
	}
	if _, e := f.boot.app.eventBus.Publish(events.ImprovementEditApplied{WorkspaceID: f.workspace, TargetRef: "MEMORY.md"}); e != nil {
		t.Fatal(e)
	}
	select {
	case <-f.sends:
	case <-time.After(time.Second):
		t.Fatal("same-factory notifier did not send")
	}
	f.runtime.Close()
	select {
	case <-f.pollLeft:
	case <-time.After(time.Second):
		t.Fatal("receive request not joined")
	}
	if e := f.runtime.Start(context.Background()); e == nil {
		t.Fatal("post-close startup accepted")
	}
	if e := f.boot.store.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	if _, ok, e := f.secret.Get("chan-bot-" + f.workspace + "-telegram"); e != nil || !ok {
		t.Fatal("borrowed secrets closed", ok, e)
	}
	if _, e := auth.New(f.boot.store).Authenticate(context.Background(), f.token); e != nil {
		t.Fatal("borrowed authentication closed", e)
	}
	status(t, call(t, f.handler, "GET", "/api/v1/workspaces/"+f.workspace+"/integrations", "", f.token, nil), 503)
}
func TestDaemonChannelsNoRootCapturesSourceOnboardingState(t *testing.T) {
	f := newChannelsHostFixture(t, false)
	if f.runtime.bridge != nil || f.runtime.publicBridge != nil {
		t.Fatal("invented root bridge")
	}
	if e := f.runtime.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	if f.runtime.supervisor != nil || f.runtime.notifier != nil {
		t.Fatal("no-root started producers")
	}
	if e := channelsrepo.NewIntegrationsRepo(f.boot.store).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: f.workspace, Channel: channelmodel.Webhook, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	if e := f.secret.Put("chan-bot-"+f.workspace+"-webhook", "fixture-key"); e != nil {
		t.Fatal(e)
	}
	w := call(t, f.handler, "POST", "/api/v1/webhooks/"+f.workspace, `{"text":"private fixture"}`, "", func(r *http.Request) { r.Header.Set("X-Otto-Webhook-Key", "fixture-key") })
	status(t, w, 503)
	if !strings.Contains(w.Body.String(), "no root user yet") {
		t.Fatal(w.Body.String())
	}
	if f.polls.Load() != 0 {
		t.Fatal("no-root listener connected")
	}
}

func TestDaemonChannelsRejectsIncompleteOwnedDependencies(t *testing.T) {
	f := newChannelsHostFixture(t, true)
	policy := authRoutePolicy{store: f.boot.store, grants: f.boot.app.grants}
	for _, test := range []struct {
		name    string
		owner   *automationRuntime
		manager bool
	}{
		{"absent factory owner", nil, true},
		{"partial factory owner", &automationRuntime{ctx: context.Background(), transports: f.factory, secrets: f.secret}, true},
		{"absent actual manager", f.boot.app.automation, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			manager := f.boot.app.sessions
			if !test.manager {
				manager = nil
			}
			r, e := composeChannels(context.Background(), f.boot.store, auth.New(f.boot.store), policy, manager, f.boot.app.eventBus, test.owner, f.boot.options, channelsHostOptions{})
			if r != nil {
				r.Close()
			}
			if e == nil {
				t.Fatal("accepted incomplete actual dependency")
			}
		})
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if r, e := composeChannels(ctx, f.boot.store, auth.New(f.boot.store), policy, f.boot.app.sessions, f.boot.app.eventBus, f.boot.app.automation, f.boot.options, channelsHostOptions{}); e == nil || r != nil {
		t.Fatal("canceled construction accepted")
	}
	if f.polls.Load() != 0 {
		t.Fatal("constructor failure started a receiver")
	}
}
