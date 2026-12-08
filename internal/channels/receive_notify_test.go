package channels

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/channelmodel"
	"otto/internal/channelsrepo"
	"otto/internal/events"
	"otto/internal/secrets"
	"otto/internal/settings"
	"strings"
	"testing"
	"time"
)

func TestChannelNotifySourceClassifications(t *testing.T) {
	ws := "ws_1"
	for _, v := range []struct {
		e                    events.Event
		key, workspace, text string
		global, skip         bool
	}{
		{events.ImprovementEditApplied{WorkspaceID: ws, TargetRef: "big-win-legitimacy-verification"}, NotifySelfImprovement, ws, "Self-improvement: skill `big-win-legitimacy-verification` — applied", false, false},
		{events.ImprovementEditApplied{WorkspaceID: ws, TargetRef: "MEMORY.md"}, NotifySelfImprovement, ws, "Self-improvement: memory `MEMORY.md` — applied", false, false},
		{events.ImprovementApprovalPending{WorkspaceID: ws, TargetRef: "support-triage-router"}, NotifySelfImprovement, ws, "Self-improvement: proposed edit to skill `support-triage-router` — needs approval", false, false},
		{events.ImprovementRunFinished{WorkspaceID: ws, Applied: 2, Pending: 1}, NotifySelfImprovement, ws, "Self-improvement run: 2 applied, 1 queued", false, false},
		{events.ImprovementRunFinished{WorkspaceID: ws}, "", "", "", false, true},
		{events.Notice{Level: "info", Title: "hi", Body: "there"}, "", "", "", false, true},
		{events.ImprovementRunStarted{WorkspaceID: ws}, "", "", "", false, true},
		{events.ReviewChanged{WorkspaceID: "ws_2", Status: "done"}, NotifyReviewDone, "ws_2", "Code review done", false, false},
		{events.ReviewChanged{WorkspaceID: "ws_2", Status: "queued"}, "", "", "", false, true},
		{events.SwarmStatus{WorkspaceID: "ws_3", SwarmID: "sw1", Status: "done"}, NotifySwarmDone, "ws_3", "Agent swarm `sw1` completed", false, false},
		{events.SwarmStatus{WorkspaceID: "ws_3", Status: "active"}, "", "", "", false, true},
		{events.InsightReady{Period: "daily 2026-06-20"}, NotifyInsightReady, "", "Insights report ready: daily 2026-06-20", true, false},
		{events.BudgetExceeded{WorkspaceID: "ws_4", Provider: "claude", SpendUSD: 5.25, CapUSD: 5, Direction: "exceeded"}, NotifyBudgetExceeded, "ws_4", "Budget exceeded: claude spent $5.25 (cap $5.00)", false, false},
		{events.BudgetExceeded{WorkspaceID: "ws_4", Direction: "recovered"}, "", "", "", false, true},
	} {
		key, workspace, text, ok := classifyChannelNotification(v.e)
		if ok == v.skip {
			t.Fatal(v.e, ok)
		}
		if !ok {
			continue
		}
		if key != v.key || text != v.text || ((workspace == nil) != v.global) || (workspace != nil && *workspace != v.workspace) {
			t.Fatal(v.e, key, workspace, text)
		}
		if strings.Contains(text, "\n") {
			t.Fatal(text)
		}
	}
}
func TestChannelNotifierActualStoreBusWireLiveOptInAndClose(t *testing.T) {
	b, _, s := bridgeFixture(t)
	_ = b
	ctx := context.Background()
	secret := secrets.NewFileStore(t.TempDir())
	if e := secret.Put("chan-bot-w-telegram", "fixture"); e != nil {
		t.Fatal(e)
	}
	if e := channelsrepo.NewIntegrationsRepo(s).Upsert(ctx, channelsrepo.IntegrationInput{WorkspaceID: "w", Channel: channelmodel.Telegram, Enabled: true, ChannelID: " 7 "}); e != nil {
		t.Fatal(e)
	}
	sent := make(chan string, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v struct {
			ChatID string `json:"chat_id"`
			Text   string `json:"text"`
		}
		if e := json.NewDecoder(r.Body).Decode(&v); e != nil {
			t.Error(e)
		}
		if v.ChatID != "7" {
			t.Error(v.ChatID)
		}
		sent <- v.Text
		w.Write([]byte(`{"ok":true,"result":{"message_id":1,"chat":{"id":7}}}`))
	}))
	defer server.Close()
	bus, e := events.NewBus(8)
	if e != nil {
		t.Fatal(e)
	}
	defer bus.Close()
	n, e := NewChannelNotifier(ctx, ChannelNotifierOptions{Store: s, Secrets: secret, Events: bus, Transports: NewTransports(TransportOptions{TelegramAPIBase: server.URL, HTTP: server.Client()})})
	if e != nil {
		t.Fatal(e)
	}
	defer n.Close()
	if _, e = bus.Publish(events.ImprovementEditApplied{WorkspaceID: "w", TargetRef: "MEMORY.md"}); e != nil {
		t.Fatal(e)
	}
	select {
	case text := <-sent:
		t.Fatal("default-on", text)
	case <-time.After(30 * time.Millisecond):
	}
	if e = settings.New(s).Put(ctx, NotifySelfImprovement, json.RawMessage(`true`)); e != nil {
		t.Fatal(e)
	}
	bus.Publish(events.ImprovementEditApplied{WorkspaceID: "w", TargetRef: "MEMORY.md"})
	select {
	case text := <-sent:
		if text != "Self-improvement: memory `MEMORY.md` — applied" {
			t.Fatal(text)
		}
	case <-time.After(time.Second):
		t.Fatal("no notification")
	}
	n.Close()
	borrowed := bus.Subscribe()
	defer borrowed.Close()
	if _, e = bus.Publish(events.Notice{}); e != nil {
		t.Fatal("closed borrowed bus", e)
	}
	if e = s.Reader.PingContext(ctx); e != nil {
		t.Fatal("closed borrowed store", e)
	}
}
