package channelshttp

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
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/secrets"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func channelHTTPFixture(t *testing.T) (*Handler, *state.Store, *secrets.FileStore) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, q := range []string{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('root','root','x','Root',1,'2026-01-01T00:00:00Z'),('editor','editor','x','Editor',0,'2026-01-01T00:00:00Z')`, `INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','Private','/fixture','2026-01-01T00:00:00Z'),('other','Other','/fixture','2026-01-01T00:00:00Z')`, `INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','editor','editor')`, `INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('editor','channels','edit')`} {
		if _, e = s.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	ss := secrets.NewFileStore(t.TempDir())
	h, e := New(Options{Lifecycle: context.Background(), Store: s, Secrets: ss, Roles: access.NewRoleChecker(s), Transports: channels.NewTransports(channels.TransportOptions{}), Health: channels.NewListenerHealth(), Directory: channels.NewSlackDirectoryClient(channels.SlackDirectoryOptions{}), Resolve: func(r *http.Request) (auth.Context, error) {
		name := r.Header.Get("X-Fixture-User")
		if name == "" {
			return auth.Context{}, core.Error{Kind: core.Unauthorized}
		}
		u := identity.User{ID: name, IsRoot: name == "root"}
		return auth.Context{RealUser: u, EffectiveUser: u}, nil
	}, Guard: func(*http.Request, auth.Context, string) error { return nil }})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(h.Close)
	return h, s, ss
}
func channelHTTPCall(h *Handler, method, path, user, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("X-Fixture-User", user)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

const channelPut = `{"enabled":true,"bot_token":"fixture-bot","app_token":"fixture-app","allowed_users":"u","agent_reply":true,"reply_instructions":"","channel_id":"","preferred_cli":""}`

func TestChannelHTTPActualOwnerAndSourceAsymmetricDelete(t *testing.T) {
	h, s, _ := channelHTTPFixture(t)
	path := "/api/v1/workspaces/w/integrations/telegram"
	if w := channelHTTPCall(h, "PUT", path, "editor", channelPut); w.Code != 403 || !strings.Contains(w.Body.String(), "only the owner") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := channelHTTPCall(h, "PUT", path, "root", channelPut); w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := channelHTTPCall(h, "GET", "/api/v1/workspaces/w/integrations", "editor", ""); w.Code != 200 || strings.Contains(w.Body.String(), "fixture-bot") {
		t.Fatal(w.Code, w.Body.String())
	}
	if w := channelHTTPCall(h, "DELETE", path, "editor", ""); w.Code != 204 {
		t.Fatal("source delete editor", w.Code, w.Body.String())
	}
	r, e := channelsrepo.NewIntegrationsRepo(s).Get(context.Background(), "w", channelmodel.Telegram)
	if e != nil || r != nil {
		t.Fatal(r, e)
	}
}
func TestChannelHTTPDuplicateTokenRefusesBeforeSecretWritesAndRetainsRawToken(t *testing.T) {
	h, s, ss := channelHTTPFixture(t)
	if e := ss.Put("chan-bot-other-telegram", "fixture-bot"); e != nil {
		t.Fatal(e)
	}
	if e := channelsrepo.NewIntegrationsRepo(s).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "other", Channel: channelmodel.Telegram, Enabled: true}); e != nil {
		t.Fatal(e)
	}
	w := channelHTTPCall(h, "PUT", "/api/v1/workspaces/w/integrations/telegram", "root", channelPut)
	if w.Code != 409 || !strings.Contains(w.Body.String(), "Other") {
		t.Fatal(w.Code, w.Body.String())
	}
	if _, ok, e := ss.Get("chan-bot-w-telegram"); e != nil || ok {
		t.Fatal("secret written before uniqueness", ok, e)
	}
	w = channelHTTPCall(h, "PUT", "/api/v1/workspaces/w/integrations/slack", "root", strings.ReplaceAll(channelPut, "fixture-bot", " raw token "))
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	if v, ok, e := ss.Get("chan-bot-w-slack"); e != nil || !ok || v != " raw token " {
		t.Fatal("token trim changed", ok, e)
	}
	var v map[string]json.RawMessage
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil || string(v["open_to_all"]) != "false" {
		t.Fatal(w.Body.String(), e)
	}
}
func TestChannelHTTPRoutingStrictDTOAndMissingDirectoryToken(t *testing.T) {
	h, _, _ := channelHTTPFixture(t)
	p := "/api/v1/workspaces/w/integrations"
	for _, v := range []struct {
		method, path, user, body string
		status                   int
	}{{"GET", p, "", "", 401}, {"HEAD", p, "root", "", 200}, {"PATCH", p, "root", "", 405}, {"GET", p + "/slack/directory", "root", "", 200}, {"PUT", p + "/bad", "root", channelPut, 400}, {"PUT", p + "/slack", "root", `{"enabled":true,"enabled":false}`, 422}} {
		w := channelHTTPCall(h, v.method, v.path, v.user, v.body)
		if w.Code != v.status {
			t.Fatal(v, w.Code, w.Body.String())
		}
		if v.method == "HEAD" && w.Body.Len() != 0 {
			t.Fatal("HEAD body")
		}
		if strings.HasSuffix(v.path, "directory") && !strings.Contains(w.Body.String(), "Save a Slack bot token first.") {
			t.Fatal(w.Body.String())
		}
	}
}

func TestDirectoryRefreshSourceMapLastWinsAndMalformedUnknownIsIgnored(t *testing.T) {
	for _, v := range []struct {
		raw  string
		want bool
	}{{"refresh=true", true}, {"refresh=1", true}, {"refresh=True", false}, {"refresh=true&refresh=false", false}, {"refresh=false&refresh=true", true}, {"refresh=true&refresh=bad%ZZ", false}, {"unrelated=bad%ZZ&refresh=true", true}} {
		if got := refreshRequested(v.raw); got != v.want {
			t.Fatal(v, got)
		}
	}
}

func TestChannelHTTPActualTelegramTestAndShutdownJoinsBorrowedResources(t *testing.T) {
	h, s, ss := channelHTTPFixture(t)
	ctx := context.Background()
	if e := ss.Put("chan-bot-w-telegram", "fixture"); e != nil {
		t.Fatal(e)
	}
	if e := channelsrepo.NewIntegrationsRepo(s).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Telegram, Enabled: false, ChannelID: " 7 "}); e != nil {
		t.Fatal(e)
	}
	var block atomic.Bool
	entered := make(chan struct{}, 1)
	left := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/botfixture/sendMessage" {
			t.Error(r.URL)
		}
		var body struct {
			Chat string `json:"chat_id"`
			Text string `json:"text"`
		}
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		if body.Chat != "7" || body.Text != "Otto is connected ✅" {
			t.Error(body)
		}
		if block.Load() {
			entered <- struct{}{}
			<-r.Context().Done()
			left <- struct{}{}
			return
		}
		w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":7}}}`))
	}))
	defer server.Close()
	h.o.Transports = channels.NewTransports(channels.TransportOptions{HTTP: server.Client(), TelegramAPIBase: server.URL})
	path := "/api/v1/workspaces/w/integrations/telegram/test"
	if w := channelHTTPCall(h, "POST", path, "root", ""); w.Code != 200 || w.Body.String() != `{"ok":true}` {
		t.Fatal(w.Code, w.Body.String())
	}
	block.Store(true)
	done := make(chan struct{})
	go func() { defer close(done); channelHTTPCall(h, "POST", path, "root", "") }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("request not started")
	}
	h.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("handler not joined")
	}
	select {
	case <-left:
	case <-time.After(time.Second):
		t.Fatal("provider request not canceled")
	}
	if e := s.Reader.PingContext(ctx); e != nil {
		t.Fatal("closed borrowed store", e)
	}
	if _, ok, e := ss.Get("chan-bot-w-telegram"); e != nil || !ok {
		t.Fatal("closed borrowed secrets", ok, e)
	}
	if w := channelHTTPCall(h, "GET", "/api/v1/workspaces/w/integrations", "root", ""); w.Code != 503 {
		t.Fatal(w.Code, w.Body.String())
	}
}
func TestSourceListenerTokenUniquenessAllChannelCases(t *testing.T) {
	enabled := []channelmodel.Integration{{WorkspaceID: "ws_a", Channel: channelmodel.Slack, Enabled: true}, {WorkspaceID: "ws_b", Channel: channelmodel.Telegram, Enabled: true}}
	secret := func(ref string) (string, bool) {
		switch ref {
		case "chan-app-ws_a-slack":
			return "xapp-1", true
		case "chan-bot-ws_b-telegram":
			return "123:tg", true
		}
		return "", false
	}
	for _, v := range []struct {
		ws          string
		c           channelmodel.Channel
		token, want string
	}{{"ws_c", channelmodel.Slack, "xapp-1", "ws_a"}, {"ws_c", channelmodel.Slack, "xapp-2", ""}, {"ws_a", channelmodel.Slack, "xapp-1", ""}, {"ws_c", channelmodel.Telegram, "123:tg", "ws_b"}, {"ws_c", channelmodel.Slack, "123:tg", ""}} {
		if got := workspaceListeningWith(enabled, v.ws, v.c, v.token, secret); got != v.want {
			t.Fatal(v, got)
		}
	}
}

func TestChannelHTTPSourcePositionalDefaultsIgnoredUnknownAndKnownUnicode(t *testing.T) {
	h, _, _ := channelHTTPFixture(t)
	path := "/api/v1/workspaces/w/integrations/slack"
	for _, v := range []struct {
		body   string
		status int
	}{{`[false,null,null,"",null,false,"",""]`, 200}, {`{"enabled":false,"allowed_users":"","agent_reply":false,"reply_instructions":"","channel_id":"","ignored":"\ud800"}`, 200}, {`{"enabled":false,"allowed_users":"","agent_reply":false,"reply_instructions":"","channel_id":"","bot_token":"\ud800"}`, 400}, {`{"Enabled":false,"allowed_users":"","agent_reply":false,"reply_instructions":"","channel_id":""}`, 422}, {`{"enabled":false,"allowed_users":null,"agent_reply":false,"reply_instructions":"","channel_id":""}`, 422}} {
		w := channelHTTPCall(h, "PUT", path, "root", v.body)
		if w.Code != v.status {
			t.Fatal(v, w.Code, w.Body.String())
		}
	}
}
