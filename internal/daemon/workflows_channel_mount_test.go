package daemon

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workflows"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// Root owns the trusted ChannelTransports composition seam. The fixture invokes
// only actual loopback adapter protocols; no installed integration is consulted.
func TestWorkflowChannelNotifyMountedHTTPActualAdapters(t *testing.T) {
	var calls atomic.Int64
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var body map[string]json.RawMessage
		if e := json.NewDecoder(r.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		if r.Header.Get("Accept-Encoding") != "" || string(body["text"]) != `"ABC-7:false"` {
			t.Error(r.Header, body)
		}
		switch r.URL.Path {
		case "/slack/chat.postMessage":
			if r.Header.Get("Authorization") != "Bearer private-slack" || string(body["channel"]) != `"C-DEFAULT"` || body["thread_ts"] != nil {
				t.Error(r.Header, body)
			}
			io.WriteString(w, `{"ok":true,"ts":"123.4"}`)
		case "/telegram/botprivate-telegram/sendMessage":
			if string(body["chat_id"]) != `"T-DEFAULT"` || body["message_thread_id"] != nil {
				t.Error(body)
			}
			io.WriteString(w, `{"ok":true,"result":{"message_id":7,"from":null,"chat":{"id":1},"text":"ok","caption":null,"message_thread_id":null}}`)
		default:
			t.Error("unexpected/cross-workspace send", r.URL.Path)
			w.WriteHeader(500)
		}
	}))
	defer func() { peer.CloseClientConnections(); peer.Close() }()
	credentials := secrets.NewFileStore(t.TempDir())
	factory := channels.NewTransports(channels.TransportOptions{SlackAPIBase: peer.URL + "/slack", TelegramAPIBase: peer.URL + "/telegram"})
	f := integrated(t, func(_ *state.Store, o *BootOptions) { o.Secrets = credentials; o.ChannelTransports = factory })
	owner, token := seedAccount(t, f, "mounted-workflow-notify", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Mounted notify", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, channel := range []channelmodel.Channel{channelmodel.Slack, channelmodel.Telegram} {
		if e := credentials.Put("chan-bot-"+ws.ID+"-"+string(channel), "private-"+string(channel)); e != nil {
			t.Fatal(e)
		}
		chat := "C-DEFAULT"
		if channel == channelmodel.Telegram {
			chat = "T-DEFAULT"
		}
		if e := channelsrepo.NewIntegrationsRepo(f.store).Upsert(context.Background(), channelsrepo.IntegrationInput{WorkspaceID: ws.ID, Channel: channel, Enabled: true, ChannelID: chat}); e != nil {
			t.Fatal(e)
		}
	}
	graph := workflows.Graph{Nodes: []workflows.Node{{ID: "gate", Kind: "budget_gate", Params: json.RawMessage(`{"provider":"claude"}`)}, {ID: "notify", Kind: "channel_notify", Params: json.RawMessage(`{"message":"{ticket}:{exceeded}"}`)}}, Edges: []workflows.Edge{{ID: "a", Source: "gate", Target: "notify"}}}
	body, _ := json.Marshal(map[string]any{"name": "Mounted actual notify", "graph": graph})
	wf := mountedWorkflowDecode[workflows.Workflow](t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/workflows", string(body), token, nil))
	admitted := mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "POST", "/api/v1/workflows/"+wf.ID+"/run", `{"input":{"ticket":"ABC-7","exceeded":true,"channel":"Slack","chat":"C-ORIGIN","thread":"1700.42"}}`, token, nil))
	deadline := time.Now().Add(10 * time.Second)
	var got workflows.WorkflowRun
	for {
		got = mountedWorkflowDecode[workflows.WorkflowRun](t, call(t, f.app.handler, "GET", "/api/v1/workflow-runs/"+admitted.ID, "", token, nil))
		if got.Status == workflows.RunSuccess || got.Status == workflows.RunError {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("mounted notification driver did not settle", got)
		}
		time.Sleep(time.Millisecond)
	}
	var persisted map[string]json.RawMessage
	if e := json.Unmarshal(got.Input, &persisted); e != nil {
		t.Fatal(e)
	}
	if persisted["channel"] != nil || persisted["chat"] != nil || persisted["thread"] != nil {
		t.Fatal("manual HTTP spoofed trusted chat origin", string(got.Input))
	}
	if got.Status != workflows.RunSuccess || len(got.Nodes) != 2 || calls.Load() != 2 || string(got.Nodes[1].Output) != `{"sent":2,"message":"ABC-7:false"}` || !strings.Contains(strings.Join(got.Nodes[1].Logs, "\n"), "channel_notify: sent to 2 integration(s)") {
		t.Fatal("actual borrowed channel host unavailable", got, calls.Load())
	}
}
