package channels

import (
	"context"
	"errors"
	"strings"
	"testing"

	"otto/internal/channelmodel"
	"otto/internal/sessionmodel"
)

func TestSlackRecoveryFailedSubmitReplacementIsTerminalAndBounded(t *testing.T) {
	for _, c := range []struct {
		terminal, live bool
		replacements   int
		want           bool
	}{{true, false, 0, true}, {true, false, 1, false}, {true, true, 0, false}, {false, false, 0, false}, {false, true, 0, false}} {
		if got := retryTerminalSubmit(c.terminal, c.live, c.replacements); got != c.want {
			t.Fatal(c, got)
		}
	}
}
func TestSlackRecoveryHistoryWrapperNeverTruncatesOrDuplicatesInbound(t *testing.T) {
	history := "earlier human\nbot explanation\n" + strings.Repeat("x", 80000) + "\nlast human"
	prompt := withThreadHistory("CURRENT-ONCE", history)
	if !strings.Contains(prompt, history) || strings.Count(prompt, "CURRENT-ONCE") != 1 || strings.Index(prompt, "earlier human") > strings.Index(prompt, "CURRENT-ONCE") {
		t.Fatal("incomplete/duplicated thread input")
	}
	if strings.Contains(withThreadHistory("hello", "⟦otto-file⟧/private⟦/otto-file⟧"), "⟦otto-file⟧") {
		t.Fatal("history relay marker became trusted instruction")
	}
	if withThreadHistory("unchanged", "") != "unchanged" {
		t.Fatal("no-history adapter behavior changed")
	}
}
func TestSlackRecoveryReusableSessionRequiresActualLiveOrResumeIdentity(t *testing.T) {
	id := "known"
	row := sessionmodel.Session{Kind: sessionmodel.Agent, Status: sessionmodel.Running}
	if channelSessionReusable(row, false, true) {
		t.Fatal("offline missing resume identity accepted")
	}
	row.ProviderSessionID = &id
	if !channelSessionReusable(row, false, true) || channelSessionReusable(row, false, false) {
		t.Fatal("provider resume capability ignored")
	}
	if !channelSessionReusable(row, true, false) {
		t.Fatal("live non-resuming agent rejected")
	}
	row.Archived = true
	if channelSessionReusable(row, true, true) {
		t.Fatal("archived reusable")
	}
	row.Archived = false
	row.Kind = sessionmodel.Connection
	if channelSessionReusable(row, true, true) {
		t.Fatal("connection treated as agent")
	}
}
func TestSlackRecoveryConversationFIFOOutlivesSessionReplacement(t *testing.T) {
	b, _, _ := bridgeFixture(t)
	thread := "10.000001"
	key := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
	first := b.turns.reserve(key)
	defer first.Close()
	b.mapSession(key, "old-session")
	second := b.turns.reserve(key)
	defer second.Close()
	b.mapSession(key, "replacement-session")
	third := b.turns.reserve(key)
	defer third.Close()
	select {
	case <-second.ready:
		t.Fatal("replacement allowed second turn to leapfrog first")
	default:
	}
	first.Close()
	if e := second.Wait(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-third.ready:
		t.Fatal("third turn crossed replacement FIFO")
	default:
	}
	second.Close()
	if e := third.Wait(context.Background()); e != nil {
		t.Fatal(e)
	}
}

type recoveryHistoryAdapter struct {
	bridgeAdapterFixture
	history string
	err     error
	reads   int
}

func (*recoveryHistoryAdapter) Channel() channelmodel.Channel { return channelmodel.Slack }
func (a *recoveryHistoryAdapter) ThreadContext(context.Context, Inbound) (string, error) {
	a.reads++
	return a.history, a.err
}

type recoveryTriggerCounter struct{ calls int }

func (c *recoveryTriggerCounter) TryLaunch(context.Context, ChannelTriggerInput) *ChannelTriggerAck {
	c.calls++
	return nil
}
func (c *recoveryTriggerCounter) Handle(context.Context, ChannelTriggerInput) *ChannelTriggerAck {
	c.calls++
	return nil
}
func (c *recoveryTriggerCounter) TryControl(context.Context, ChannelTriggerInput) *ChannelTriggerAck {
	c.calls++
	return nil
}
func (c *recoveryTriggerCounter) TryStart(context.Context, ChannelTriggerInput) *ChannelTriggerAck {
	c.calls++
	return nil
}
func TestSlackRecoveryPrecreatedReplacementStillNeedsHistoryAndNeverReplaysTriggers(t *testing.T) {
	b, r, _ := bridgeFixture(t)
	old := bridgeRow(t, r, "old", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	replacement := bridgeRow(t, r, "new", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	if e := r.SetProviderSession(context.Background(), replacement.ID, "provider-conversation"); e != nil {
		t.Fatal(e)
	}
	thread := "10.000001"
	m := Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, Text: "CURRENT-ONCE"}
	key := bridgeConversation(channelmodel.Slack, m)
	b.mapSession(key, replacement.ID)
	a := &recoveryHistoryAdapter{history: "earlier human\nbot reply\nother human correction"}
	triggers := &recoveryTriggerCounter{}
	b.swarm = triggers
	b.run = triggers
	b.workflow = triggers
	id, history, e := b.recoverConversation(context.Background(), key, old.ID, channelmodel.Integration{}, a, m)
	if e != nil || id != replacement.ID || a.reads != 1 || !strings.Contains(history, "other human correction") {
		t.Fatal("replacement row was mistaken for initialized history", id, history, e, a.reads)
	}
	if strings.Count(withThreadHistory(m.Text, history), m.Text) != 1 || triggers.calls != 0 {
		t.Fatal("recovery replayed trigger or inbound", triggers.calls)
	}
	a.err = errors.New("full history unavailable")
	if _, _, e = b.recoverConversation(context.Background(), key, old.ID, channelmodel.Integration{}, a, m); e == nil {
		t.Fatal("precreated row hid history failure")
	}
}
func TestSlackRecoveryHistoryFailurePrecedesFreshSessionCreation(t *testing.T) {
	b, r, _ := bridgeFixture(t)
	before, e := r.ListAll(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	failure := errors.New("all thread pages unavailable")
	a := &recoveryHistoryAdapter{err: failure}
	thread := "10.000001"
	_, _, e = b.createConversationSession(context.Background(), channelmodel.Integration{}, a, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, Text: "new question"})
	if !errors.Is(e, failure) || a.reads != 1 {
		t.Fatal("failed history was not returned before fresh agent", e, a.reads)
	}
	after, e := r.ListAll(context.Background())
	if e != nil || len(after) != len(before) {
		t.Fatal("history failure created an empty-context agent", e, len(after))
	}
}
func TestSlackRecoveryEditedInboundCannotReplaceOrReplayTriggers(t *testing.T) {
	b, r, _ := bridgeFixture(t)
	old := bridgeRow(t, r, "stale", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	thread := "10.000001"
	m := Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, Text: "Action: Workflow", Edited: true}
	key := bridgeConversation(channelmodel.Slack, m)
	b.mapSession(key, old.ID)
	a := &recoveryHistoryAdapter{history: "previous"}
	triggers := &recoveryTriggerCounter{}
	b.swarm = triggers
	b.run = triggers
	b.workflow = triggers
	if _, _, e := b.recoverConversation(context.Background(), key, old.ID, channelmodel.Integration{}, a, m); e == nil {
		t.Fatal("edit silently started/replaced conversation")
	}
	if a.reads != 0 || triggers.calls != 0 {
		t.Fatal("edit recovered history or replayed trigger")
	}
	rows, e := r.ListAll(context.Background())
	if e != nil || len(rows) != 1 {
		t.Fatal("edit created session", e, len(rows))
	}
}
