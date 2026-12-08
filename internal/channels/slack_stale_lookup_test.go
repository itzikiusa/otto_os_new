package channels

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"otto/internal/channelmodel"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
)

func TestSlackRecoveryCacheMissNeverReusesOlderConversation(t *testing.T) {
	for _, cache := range []string{"restart", "eviction"} {
		t.Run(cache, func(t *testing.T) {
			b, r, s := bridgeFixture(t)
			old := bridgeRow(t, r, "older", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			if e := r.SetProviderSession(context.Background(), old.ID, "older-provider-conversation"); e != nil {
				t.Fatal(e)
			}
			newest := bridgeRow(t, r, "newest-invalid", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			for id, stamp := range map[string]string{old.ID: "2026-01-01T00:00:01Z", newest.ID: "2026-01-01T00:00:02Z"} {
				if _, e := s.Writer.Exec("UPDATE sessions SET created_at=? WHERE id=?", stamp, id); e != nil {
					t.Fatal(e)
				}
			}
			thread := "10.000001"
			k := bridgeConversation(channelmodel.Slack, Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread})
			if cache == "eviction" {
				b.mapSession(k, newest.ID)
				for n := range bridgeMapCap {
					b.mapSession(bridgeKey{chat: fmt.Sprint("other-", n)}, "other")
				}
			}
			b.mu.Lock()
			cached := b.sessions[k]
			b.mu.Unlock()
			if cached != "" {
				t.Fatal("fixture did not evict authoritative binding", cached)
			}
			for attempt := range 2 {
				got, e := b.lookupSessionChecked(context.Background(), k)
				if e != nil || got != "" {
					t.Fatalf("attempt %d: invalid newest binding must create NEW conversation; got older %q, err=%v", attempt, got, e)
				}
			}
			saved, e := r.Get(context.Background(), newest.ID)
			if e != nil || !strings.Contains(string(saved.Meta), `"channel_detached":true`) {
				t.Fatal("invalid binding was not durably detached", saved, e)
			}
		})
	}
}

type staleLookupMirror struct{ attached []string }

func (m *staleLookupMirror) Attach(_ context.Context, id string, _ Adapter, _ string, _ *string, _ bool) error {
	m.attached = append(m.attached, id)
	return nil
}
func (*staleLookupMirror) BeginTurn(string)                                          {}
func (*staleLookupMirror) WaitTurnDone(context.Context, string, time.Duration) error { return nil }
func (*staleLookupMirror) Cancel(string)                                             {}

func TestSlackRecoveryCacheMissDispatcherRetriesFullHistoryBeforeFreshSession(t *testing.T) {
	b, r, s := bridgeFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	home := t.TempDir()
	program := filepath.Join(t.TempDir(), "synthetic-slack-agent")
	// Owned local PTY peer: records and echoes bytes, never invokes an installed CLI.
	if e := os.WriteFile(program, []byte("#!/bin/sh\nstty raw -echo\nprintf 'READY\\n'\ncat | tee \"$HOME/$OTTO_SESSION_ID.input\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	registry := meta.NewRegistry(map[string]meta.ProviderOverride{"claude": {Cmd: program, Args: []string{}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{})
	manager := sessionmanager.New(r, nil, registry, sessionmanager.Options{Home: home, DataDir: t.TempDir()})
	defer manager.ShutdownAll(context.Background())
	b.manager = manager
	mirror := &staleLookupMirror{}
	b.mirror = mirror
	if _, e := s.Writer.Exec("UPDATE workspaces SET root_path=? WHERE id='w'", home); e != nil {
		t.Fatal(e)
	}
	old := bridgeRow(t, r, "older", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	if e := r.SetProviderSession(ctx, old.ID, "older-provider-conversation"); e != nil {
		t.Fatal(e)
	}
	newest := bridgeRow(t, r, "newest-invalid", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
	for id, stamp := range map[string]string{old.ID: "2026-01-01T00:00:01Z", newest.ID: "2026-01-01T00:00:02Z"} {
		if _, e := s.Writer.Exec("UPDATE sessions SET created_at=?,cwd=? WHERE id=?", stamp, home, id); e != nil {
			t.Fatal(e)
		}
	}
	failHistory := true
	var cursors []string
	transport := recoveryRoundTrip(func(req *http.Request) (*http.Response, error) {
		if req.URL.Path != "/api/conversations.replies" {
			return recoveryReply(map[string]any{"ok": true, "ts": "notice"}), nil
		}
		rows, e := r.ListAll(ctx)
		if e != nil || len(rows) != 2 {
			t.Error("fresh session was created before complete history", len(rows), e)
		}
		q := req.URL.Query()
		if q.Get("channel") != "C" || q.Get("ts") != "10.000001" || q.Get("latest") != "10.000004" {
			t.Error("wrong immutable thread bounds", q)
		}
		cursors = append(cursors, q.Get("cursor"))
		if q.Get("cursor") == "" {
			return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000001", "user": "alice", "text": "human root"}, map[string]any{"ts": "10.000002", "bot_id": "otto-bot", "text": "agent reply"}}, "response_metadata": map[string]any{"next_cursor": "second"}}), nil
		}
		if failHistory {
			return nil, errors.New("synthetic second-page failure")
		}
		return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000003", "user": "bob", "text": "other human correction"}, map[string]any{"ts": "10.000004", "user": "alice", "text": "CURRENT-ONCE"}}, "response_metadata": map[string]any{"next_cursor": ""}}), nil
	})
	client := &http.Client{Transport: transport}
	adapter := slackAt("owned-fixture-token", "https://slack.fixture/api", client, client)
	thread := "10.000001"
	msg := Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, User: "alice", Text: "CURRENT-ONCE", InboundMessageID: "10.000004"}
	integration := channelmodel.Integration{WorkspaceID: "w", Channel: channelmodel.Slack, AllowedUsers: "alice", PreferredCLI: "claude"}
	b.handle(ctx, integration, adapter, msg, nil)
	if !reflect.DeepEqual(cursors, []string{"", "second"}) {
		t.Fatalf("cache miss resumed old conversation instead of reading complete thread: cursors=%v attached=%v", cursors, mirror.attached)
	}
	rows, e := r.ListAll(ctx)
	if e != nil || len(rows) != 2 || len(mirror.attached) != 0 || manager.LiveHandle(old.ID) != nil {
		t.Fatal("failed history launched/submitted an agent", len(rows), mirror.attached, e)
	}
	failHistory = false
	b.handle(ctx, integration, adapter, msg, nil)
	if !reflect.DeepEqual(cursors, []string{"", "second", "", "second"}) {
		t.Fatal("retry did not reread complete thread from page one", cursors)
	}
	rows, e = r.ListAll(ctx)
	if e != nil || len(rows) != 3 || len(mirror.attached) != 1 {
		t.Fatal("expected exactly one NEW initialized session", len(rows), mirror.attached, e)
	}
	fresh := mirror.attached[0]
	if fresh == old.ID || fresh == newest.ID {
		t.Fatal("reused stale/older session", fresh)
	}
	raw, e := os.ReadFile(filepath.Join(home, fresh+".input"))
	if e != nil {
		t.Fatal(e)
	}
	prompt := string(raw)
	if strings.Count(prompt, "CURRENT-ONCE") != 1 {
		t.Fatal("inbound duplicated or missing", prompt)
	}
	_, history := recoveryFile(t, strings.ReplaceAll(prompt, "\r", ""))
	for _, text := range []string{"alice", "human root", "otto-bot", "agent reply", "bob", "other human correction"} {
		if !strings.Contains(history, text) {
			t.Fatal("full all-author/both-direction context missing", text)
		}
	}
	if strings.Contains(history, "CURRENT-ONCE") || strings.Index(history, "human root") > strings.Index(history, "agent reply") || strings.Index(history, "agent reply") > strings.Index(history, "other human correction") {
		t.Fatal("history replay/order violated", history)
	}
	if _, e = os.Stat(filepath.Join(home, old.ID+".input")); !os.IsNotExist(e) {
		t.Fatal("submitted to older provider conversation", e)
	}
	k := bridgeConversation(channelmodel.Slack, msg)
	b.unmap(k)
	if got, e := b.lookupSessionChecked(ctx, k); e != nil || got != fresh {
		t.Fatal("replacement was not durably authoritative after eviction", got, e)
	}
	saved, e := r.Get(ctx, newest.ID)
	if e != nil || !strings.Contains(string(saved.Meta), `"channel_detached":true`) {
		t.Fatal("stale binding detach missing", saved, e)
	}
	if saved.Kind != sessionmodel.Agent {
		t.Fatal("fixture kind changed")
	}
}
