package runtime

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channels"
	"otto/internal/channelsrepo"
	"otto/internal/swarmrepo"
	"sync/atomic"
	"testing"
	"time"
)

func TestNotifyOriginUsesActualIntegrationFixedSecretAndBorrowedTransport(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	r := metaRequest(t, o)
	var calls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls.Add(1)
		if req.URL.Path != "/chat.postMessage" || req.Header.Get("Authorization") != "Bearer fixture-only-swarm-token" {
			t.Error(req.URL.Path, req.Header.Get("Authorization"))
		}
		var body map[string]any
		if e := json.NewDecoder(req.Body).Decode(&body); e != nil {
			t.Error(e)
		}
		if body["channel"] != "private-room" || body["thread_ts"] != "private-thread" || body["text"] != "*source formatted*" {
			t.Error(body)
		}
		_, _ = io.WriteString(w, `{"ok":true,"ts":"fixture"}`)
	}))
	defer peer.Close()
	o.Transports = channels.NewTransports(channels.TransportOptions{SlackAPIBase: peer.URL, HTTP: peer.Client()})
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	e = channelsrepo.NewIntegrationsRepo(o.Store).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: r.Workspace.ID, Channel: channelmodel.Slack, Enabled: false})
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Secrets.Put("chan-bot-"+r.Workspace.ID+"-slack", "fixture-only-swarm-token"); e != nil {
		t.Fatal(e)
	}
	project := swarmrepo.SwarmProject{WorkspaceID: r.Workspace.ID, OriginChannel: valuePointer("slack"), OriginChat: valuePointer("private-room"), OriginThread: valuePointer("private-thread")}
	h.NotifyOrigin(ctx, project, "**source formatted**")
	if calls.Load() != 1 {
		t.Fatal("disabled integration source notification suppressed", calls.Load())
	}
	project.OriginChat = valuePointer(" \t ")
	h.NotifyOrigin(ctx, project, "blank chat must stay quiet")
	if calls.Load() != 1 {
		t.Fatal("blank source send_to chat sent", calls.Load())
	}
	project.OriginChannel = valuePointer("unknown")
	h.NotifyOrigin(ctx, project, "ignored")
	if calls.Load() != 1 {
		t.Fatal("unknown origin sent")
	}
	h.Close()
	if _, e = o.Transports.Slack("fixture-only-swarm-token").SendFormatted(ctx, "private-room", valuePointer("private-thread"), "**source formatted**"); e != nil {
		t.Fatal("borrowed transport closed", e)
	}
}
func TestNotifyOriginOwnedCancellationJoinsBeforeHostClose(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	r := metaRequest(t, o)
	entered := make(chan struct{})
	release := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		close(entered)
		select {
		case <-req.Context().Done():
		case <-release:
		}
	}))
	defer peer.Close()
	defer close(release)
	o.Transports = channels.NewTransports(channels.TransportOptions{TelegramAPIBase: peer.URL, HTTP: peer.Client()})
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	e = channelsrepo.NewIntegrationsRepo(o.Store).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: r.Workspace.ID, Channel: channelmodel.Telegram})
	if e != nil {
		t.Fatal(e)
	}
	if e = o.Secrets.Put("chan-bot-"+r.Workspace.ID+"-telegram", "fixture-only-swarm-token"); e != nil {
		t.Fatal(e)
	}
	done := make(chan struct{})
	go func() {
		h.NotifyOrigin(ctx, swarmrepo.SwarmProject{WorkspaceID: r.Workspace.ID, OriginChannel: valuePointer("telegram"), OriginChat: valuePointer("1")}, "private")
		close(done)
	}()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("actual peer not entered")
	}
	timeout, stop := context.WithTimeout(ctx, time.Second)
	defer stop()
	if e = h.CloseContext(timeout); e != nil {
		t.Fatal(e)
	}
	select {
	case <-done:
	default:
		t.Fatal("close did not join accepted notification")
	}
	if _, e = o.Store.Reader.ExecContext(ctx, "SELECT 1"); e != nil {
		t.Fatal("borrowed SQL closed", e)
	}
}
