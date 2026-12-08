package workflows

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceWorkflowNotifyTargetsKeepOnlyWorkspacePushChannels(t *testing.T) {
	t.Parallel()
	all := []channelmodel.Integration{{WorkspaceID: "a", Channel: channelmodel.Slack, ChannelID: "C-A"}, {WorkspaceID: "a", Channel: channelmodel.Telegram, ChannelID: "  "}, {WorkspaceID: "a", Channel: channelmodel.Webhook, ChannelID: "hook"}, {WorkspaceID: "b", Channel: channelmodel.Slack, ChannelID: "C-B"}, {WorkspaceID: "b", Channel: channelmodel.Telegram, ChannelID: "T-B"}}
	if out := WorkflowNotifyTargets(all, "a", nil); len(out) != 1 || out[0].ChannelID != "C-A" {
		t.Fatal(out)
	}
	if out := WorkflowNotifyTargets(all, "b", nil); len(out) != 2 || out[0].ChannelID != "C-B" || out[1].ChannelID != "T-B" {
		t.Fatal(out)
	}
	preferred := channelmodel.Telegram
	if out := WorkflowNotifyTargets(all, "b", &preferred); len(out) != 1 || out[0].ChannelID != "T-B" {
		t.Fatal(out)
	}
	if len(WorkflowNotifyTargets(all, "a", &preferred)) != 0 || len(WorkflowNotifyTargets(all, "c", nil)) != 0 {
		t.Fatal("wrong or empty default chat target included")
	}
}
func TestSourceWorkflowNotifyReplyTargetUsesOnlyMatchingOriginChannel(t *testing.T) {
	t.Parallel()
	slack := channelmodel.Integration{Channel: channelmodel.Slack, ChannelID: " C-DEFAULT "}
	telegram := channelmodel.Integration{Channel: channelmodel.Telegram, ChannelID: "T-DEFAULT"}
	origin, chat, thread := "Slack", "C-ORIGIN", "1700.42"
	got, tail := WorkflowNotifyReplyTarget(slack, &origin, &chat, &thread)
	if got != "C-ORIGIN" || tail == nil || *tail != thread {
		t.Fatal(got, tail)
	}
	got, tail = WorkflowNotifyReplyTarget(telegram, &origin, &chat, &thread)
	if got != "T-DEFAULT" || tail != nil {
		t.Fatal(got, tail)
	}
	got, tail = WorkflowNotifyReplyTarget(slack, nil, nil, nil)
	if got != "C-DEFAULT" || tail != nil {
		t.Fatal(got, tail)
	}
	got, tail = WorkflowNotifyReplyTarget(slack, &origin, nil, &thread)
	if got != "C-DEFAULT" || tail != nil {
		t.Fatal(got, tail)
	}
	nonascii := "ſlack"
	got, tail = WorkflowNotifyReplyTarget(slack, &nonascii, &chat, &thread)
	if got != "C-DEFAULT" || tail != nil {
		t.Fatal("source ASCII comparison widened", got, tail)
	}
}
func TestWorkflowNotifyMessageUsesPersistedRunThenNodeOverlayAndSourceValueText(t *testing.T) {
	t.Parallel()
	message := WorkflowNotifyMessage(json.RawMessage(`{"message":"{ticket}:{score}:{data}:{a}"}`), json.RawMessage(`{"ticket":"ABC-7","score":1,"data":{"n":18446744073709551615},"a":"{b}","b":"ordered"}`), json.RawMessage(`{"score":9}`))
	if message != `ABC-7:9:{"n":18446744073709551615}:ordered` {
		t.Fatal(message)
	}
	if got := WorkflowNotifyMessage(json.RawMessage(`{"message":null}`), json.RawMessage(`null`), json.RawMessage(`1`)); got != "Workflow notification" {
		t.Fatal(got)
	}
	if got := WorkflowNotifyMessage(json.RawMessage(`{"message":""}`), nil, nil); got != "" {
		t.Fatal(got)
	}
}
func workflowActualChannels(t *testing.T, s *Service, store *Store, handler http.HandlerFunc) (*secrets.FileStore, *atomic.Int64) {
	t.Helper()
	calls := &atomic.Int64{}
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); handler(w, r) }))
	t.Cleanup(func() { peer.CloseClientConnections(); peer.Close() })
	credentials := secrets.NewFileStore(t.TempDir())
	s.o.Channels = &WorkflowChannelHost{Integrations: channelsrepo.NewIntegrationsRepo(store.db), Secrets: credentials, Transports: channels.NewTransports(channels.TransportOptions{SlackAPIBase: peer.URL + "/slack", TelegramAPIBase: peer.URL + "/telegram"})}
	return credentials, calls
}
func TestWorkflowChannelNotifyActualAdaptersAndOriginalRunThread(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	credentials, calls := workflowActualChannels(t, s, store, func(w http.ResponseWriter, r *http.Request) {
		var body map[string]json.RawMessage
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		if string(body["text"]) != `"ABC-7:false"` {
			t.Error(string(body["text"]))
		}
		if r.Header.Get("Accept-Encoding") != "" {
			t.Error("unexpected compression feature")
		}
		switch r.URL.Path {
		case "/slack/chat.postMessage":
			if r.Header.Get("Authorization") != "Bearer private-slack" || string(body["channel"]) != `"C-ORIGIN"` || string(body["thread_ts"]) != `"1700.42"` || body["mrkdwn"] != nil {
				t.Error(r.Header, string(body["channel"]), string(body["thread_ts"]))
			}
			io.WriteString(w, `{"ok":true,"ts":"123.4"}`)
		case "/telegram/botprivate-telegram/sendMessage":
			if string(body["chat_id"]) != `"T-DEFAULT"` || body["message_thread_id"] != nil {
				t.Error(body)
			}
			io.WriteString(w, `{"ok":true,"result":{"message_id":7,"from":null,"chat":{"id":1},"text":"ok","caption":null,"message_thread_id":null}}`)
		default:
			t.Error("cross-workspace or unexpected private outbound", r.URL.Path)
			w.WriteHeader(500)
		}
	})
	for _, channel := range []channelmodel.Channel{channelmodel.Slack, channelmodel.Telegram} {
		if e := credentials.Put("chan-bot-w-"+string(channel), "private-"+string(channel)); e != nil {
			t.Fatal(e)
		}
		chat := "C-DEFAULT"
		if channel == channelmodel.Telegram {
			chat = "T-DEFAULT"
		}
		if e := s.o.Channels.Integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channel, Enabled: true, ChannelID: chat}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := store.db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('other','Other','/other','2026-01-01T00:00:00Z')`); e != nil {
		t.Fatal(e)
	}
	if e := credentials.Put("chan-bot-other-slack", "must-not-send"); e != nil {
		t.Fatal(e)
	}
	if e := s.o.Channels.Integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "other", Channel: channelmodel.Slack, Enabled: true, ChannelID: "C-OTHER"}); e != nil {
		t.Fatal(e)
	}
	graph := Graph{Nodes: []Node{{ID: "patch", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"claude"}`)}, {ID: "notify", Kind: "channel_notify", Params: json.RawMessage(`{"message":"{ticket}:{exceeded}","chat_id":"ignored-source-param"}`)}}, Edges: []Edge{{ID: "a", Source: "patch", Target: "notify"}}}
	wf, e := store.Create(context.Background(), "w", "Notify", "", "", graph, "u")
	if e != nil {
		t.Fatal(e)
	}
	admitted, e := s.Start(context.Background(), StartRequest{WorkflowID: wf.ID, WorkspaceID: "w", Input: json.RawMessage(`{"ticket":"ABC-7","exceeded":true,"channel":" Slack ","chat":" C-ORIGIN ","thread":" 1700.42 "}`)})
	if e != nil {
		t.Fatal(e)
	}
	got := awaitWorkflow(t, store, admitted.ID)
	if got.Status != RunSuccess || calls.Load() != 2 || string(got.Nodes[1].Output) != `{"sent":2,"message":"ABC-7:false"}` || !strings.Contains(strings.Join(got.Nodes[1].Logs, "\n"), "channel_notify: sent to 2 integration(s)") {
		t.Fatal(got, calls.Load())
	}
}

func TestWorkflowChannelNotifyActualPartialFailureAndMissingTokens(t *testing.T) {
	t.Parallel()
	for _, mode := range []string{"partial", "missing"} {
		t.Run(mode, func(t *testing.T) {
			s, store, _, _ := workflowService(t)
			credentials, calls := workflowActualChannels(t, s, store, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == "/slack/chat.postMessage" {
					io.WriteString(w, `{"ok":false,"error":"private refusal"}`)
					return
				}
				if r.URL.Path != "/telegram/botprivate-telegram/sendMessage" {
					t.Error(r.URL.Path)
				}
				io.WriteString(w, `{"ok":true,"result":{"message_id":7,"from":null,"chat":{"id":1},"text":"ok","caption":null,"message_thread_id":null}}`)
			})
			for _, channel := range []channelmodel.Channel{channelmodel.Slack, channelmodel.Telegram} {
				if mode == "partial" {
					if e := credentials.Put("chan-bot-w-"+string(channel), "private-"+string(channel)); e != nil {
						t.Fatal(e)
					}
				}
				if e := s.o.Channels.Integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channel, Enabled: true, ChannelID: "default"}); e != nil {
					t.Fatal(e)
				}
			}
			run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "notify", Kind: "channel_notify"}}})
			got := awaitWorkflow(t, store, run.ID)
			if mode == "partial" {
				if got.Status != RunSuccess || calls.Load() != 2 || string(got.Nodes[0].Output) != `{"sent":1,"message":"Workflow notification"}` {
					t.Fatal(got, calls.Load())
				}
			} else if got.Status != RunError || calls.Load() != 0 || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, "channel_notify: all sends failed") {
				t.Fatal(got, calls.Load())
			}
		})
	}
}
func TestWorkflowChannelNotifyCloseJoinsActualBlockedSend(t *testing.T) {
	t.Parallel()
	s, store, _, _ := workflowService(t)
	entered, retired := make(chan struct{}), make(chan struct{})
	abort := make(chan struct{})
	defer close(abort)
	credentials, _ := workflowActualChannels(t, s, store, func(w http.ResponseWriter, r *http.Request) {
		// Read the real body before waiting: net/http needs its background read to
		// observe a disconnected client. Abort separately bounds failure cleanup.
		if _, e := io.Copy(io.Discard, r.Body); e != nil {
			t.Error(e)
			return
		}
		_ = r.Body.Close()
		close(entered)
		select {
		case <-r.Context().Done():
			close(retired)
		case <-abort:
		}
	})
	if e := credentials.Put("chan-bot-w-slack", "private-slack"); e != nil {
		t.Fatal(e)
	}
	if e := s.o.Channels.Integrations.Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Slack, Enabled: true, ChannelID: "default"}); e != nil {
		t.Fatal(e)
	}
	run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "notify", Kind: "channel_notify"}}})
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		t.Fatal("actual outbound request did not reach owned peer")
	}
	closed := make(chan struct{})
	go func() { s.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(3 * time.Second):
		t.Fatal("workflow Close did not join actual channel Send")
	}
	select {
	case <-retired:
	case <-time.After(3 * time.Second):
		t.Fatal("private send request context not canceled")
	}
	s.mu.Lock()
	active, owned := len(s.active), s.owned[run.ID]
	s.mu.Unlock()
	if active != 0 || owned {
		t.Fatal("channel driver outlived Close", active, owned)
	}
}
func TestWorkflowChannelNotifyMissingTargetsAndActualHostAreExplicit(t *testing.T) {
	t.Parallel()
	for _, host := range []bool{false, true} {
		t.Run(fmt.Sprint(host), func(t *testing.T) {
			s, store, _, _ := workflowService(t)
			if host {
				workflowActualChannels(t, s, store, func(http.ResponseWriter, *http.Request) { t.Error("no target should send") })
			}
			run := startGraph(t, s, store, Graph{Nodes: []Node{{ID: "notify", Kind: "channel_notify"}}})
			got := awaitWorkflow(t, store, run.ID)
			expected := "actual channel host unavailable"
			if host {
				expected = "channel_notify: no enabled integration with a default chat configured"
			}
			if got.Status != RunError || got.Nodes[0].Error == nil || !strings.Contains(*got.Nodes[0].Error, expected) {
				t.Fatal(got)
			}
		})
	}
}
