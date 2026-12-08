package channels

import (
	"context"
	"errors"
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
)

func TestSlackRecoveryPhysicalDeletionAcrossProcessRestartRestoresFreshConversation(t *testing.T) {
	for _, retry := range []bool{false, true} {
		name := "complete-history"
		if retry {
			name = "history-failure-then-another-process-restart"
		}
		t.Run(name, func(t *testing.T) {
			b, r, s := bridgeFixture(t)
			ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
			defer cancel()
			home, data := t.TempDir(), t.TempDir()
			program := filepath.Join(t.TempDir(), "synthetic-deleted-slack-agent")
			if e := os.WriteFile(program, []byte("#!/bin/sh\nstty raw -echo\nprintf 'READY\\n'\ncat | tee \"$HOME/$OTTO_SESSION_ID.input\"\n"), 0700); e != nil {
				t.Fatal(e)
			}
			registry := meta.NewRegistry(map[string]meta.ProviderOverride{"claude": {Cmd: program, Args: []string{}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{})
			manager := sessionmanager.New(r, nil, registry, sessionmanager.Options{Home: home, DataDir: data})
			b.manager = manager
			mirror := &staleLookupMirror{}
			b.mirror = mirror
			defer func() { b.Close(); _, _ = manager.ShutdownAll(context.Background()) }()
			if _, e := s.Writer.Exec("UPDATE workspaces SET root_path=? WHERE id='w'", home); e != nil {
				t.Fatal(e)
			}
			older := bridgeRow(t, r, "older-resumable", `{"source":"channel","channel":"slack","chat":"C","thread":"10.000001"}`)
			if e := r.SetProviderSession(ctx, older.ID, "older-provider-conversation"); e != nil {
				t.Fatal(e)
			}
			if _, e := s.Writer.Exec("UPDATE sessions SET created_at='2026-01-01T00:00:01Z',cwd=? WHERE id=?", home, older.ID); e != nil {
				t.Fatal(e)
			}
			failHistory := retry
			var cursors []string
			transport := recoveryRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.Path != "/api/conversations.replies" {
					return recoveryReply(map[string]any{"ok": true, "ts": "notice"}), nil
				}
				rows, e := r.ListAll(ctx)
				if e != nil || len(rows) != 1 || rows[0].ID != older.ID {
					t.Error("replacement existed before full history", len(rows), e)
				}
				q := req.URL.Query()
				if q.Get("channel") != "C" || q.Get("ts") != "10.000001" || q.Get("latest") != "10.000004" {
					t.Error("incorrect conversation/cutoff", q)
				}
				cursors = append(cursors, q.Get("cursor"))
				if q.Get("cursor") == "" {
					return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000001", "user": "alice", "text": "original human root"}, map[string]any{"ts": "10.000002", "bot_id": "original-agent", "text": "previous agent answer"}}, "response_metadata": map[string]any{"next_cursor": "page-two"}}), nil
				}
				if failHistory {
					return nil, errors.New("synthetic full-history page unavailable")
				}
				return recoveryReply(map[string]any{"ok": true, "messages": []any{map[string]any{"ts": "10.000003", "user": "bob", "text": "second human correction"}, map[string]any{"ts": "10.000004", "user": "alice", "text": "CURRENT-ONCE"}}, "response_metadata": map[string]any{"next_cursor": ""}}), nil
			})
			client := &http.Client{Transport: transport}
			adapter := slackAt("owned-fixture-token", "https://slack.fixture/api", client, client)
			thread := "10.000001"
			integration := channelmodel.Integration{WorkspaceID: "w", Channel: channelmodel.Slack, AllowedUsers: "alice", PreferredCLI: "claude"}
			// Use the actual fresh-session creation path to establish durable authority,
			// never insert an invented binding directly. The root event has no past.
			initial := Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, User: "alice", Text: "original human root", InboundMessageID: thread}
			latest, _, e := b.createConversationSession(ctx, integration, adapter, initial)
			if e != nil || latest == "" || latest == older.ID {
				t.Fatal("could not establish real latest binding", latest, e)
			}
			key := bridgeConversation(channelmodel.Slack, initial)
			if got, e := b.lookupSessionChecked(ctx, key); e != nil || got != latest {
				t.Fatal("newest session was never actually bound", got, e)
			}
			restart := func() {
				b.Close()
				if _, e := manager.ShutdownAll(context.Background()); e != nil {
					t.Fatal("synthetic original owner failed to shut down", e)
				}
				manager = sessionmanager.New(r, nil, registry, sessionmanager.Options{Home: home, DataDir: data})
				mirror = &staleLookupMirror{}
				var e error
				b, e = NewBridge(context.Background(), BridgeOptions{Store: s, Manager: manager, RootUserID: "root", Mirror: mirror, Admission: NewInboundAdmission(), Health: NewListenerHealth()})
				if e != nil {
					t.Fatal(e)
				}
				b.mu.Lock()
				cached := len(b.sessions)
				b.mu.Unlock()
				if cached != 0 || manager.LiveHandle(latest) != nil {
					t.Fatal("fixture retained former process/cache authority", cached)
				}
			}
			// End the original process owner, remove the actual authoritative session,
			// then replace the bridge and manager as on daemon startup.
			b.Close()
			if _, e = manager.ShutdownAll(context.Background()); e != nil {
				t.Fatal(e)
			}
			if e = r.Delete(ctx, latest); e != nil {
				t.Fatal("physical delete failed", e)
			}
			if _, e = r.Get(ctx, latest); !bridgeNotFound(e) {
				t.Fatal("fixture row was not physically removed", e)
			}
			restart()
			msg := Inbound{WorkspaceID: "w", Chat: "C", Thread: &thread, User: "alice", Text: "CURRENT-ONCE", InboundMessageID: "10.000004"}
			if retry {
				b.handle(ctx, integration, adapter, msg, nil)
				if !reflect.DeepEqual(cursors, []string{"", "page-two"}) {
					t.Fatalf("deleted latest session fell back to older provider instead of reading thread: %v", cursors)
				}
				rows, e := r.ListAll(ctx)
				if e != nil || len(rows) != 1 || len(mirror.attached) != 0 || manager.LiveHandle(older.ID) != nil {
					t.Fatal("failed history launched/submitted a conversation", len(rows), mirror.attached, e)
				}
				restart()
				failHistory = false
			}
			b.handle(ctx, integration, adapter, msg, nil)
			want := []string{"", "page-two"}
			if retry {
				want = append(want, want...)
			}
			if !reflect.DeepEqual(cursors, want) {
				t.Fatalf("restart did not restore full prior Slack thread: got=%v want=%v attached=%v", cursors, want, mirror.attached)
			}
			rows, e := r.ListAll(ctx)
			if e != nil || len(rows) != 2 || len(mirror.attached) != 1 {
				t.Fatal("expected exactly one fresh session after physical deletion", len(rows), mirror.attached, e)
			}
			fresh := mirror.attached[0]
			if fresh == older.ID || fresh == latest {
				t.Fatal("did not create NEW session", fresh)
			}
			if manager.LiveHandle(older.ID) != nil {
				t.Fatal("older provider conversation launched")
			}
			if _, e = os.Stat(filepath.Join(home, older.ID+".input")); !os.IsNotExist(e) {
				t.Fatal("older conversation received input", e)
			}
			raw, e := os.ReadFile(filepath.Join(home, fresh+".input"))
			if e != nil {
				t.Fatal(e)
			}
			prompt := strings.ReplaceAll(string(raw), "\r", "")
			if strings.Count(prompt, "CURRENT-ONCE") != 1 {
				t.Fatal("inbound replayed or missing", prompt)
			}
			_, history := recoveryFile(t, prompt)
			for _, text := range []string{"alice", "original human root", "original-agent", "previous agent answer", "bob", "second human correction"} {
				if !strings.Contains(history, text) {
					t.Fatal("full all-author/both-direction history omitted", text)
				}
			}
			if strings.Contains(history, "CURRENT-ONCE") || strings.Index(history, "original human root") > strings.Index(history, "previous agent answer") || strings.Index(history, "previous agent answer") > strings.Index(history, "second human correction") {
				t.Fatal("thread cutoff/order incorrect", history)
			}
			b.unmap(key)
			if got, e := b.lookupSessionChecked(ctx, key); e != nil || got != fresh {
				t.Fatal("replacement authority not stable after eviction", got, e)
			}
		})
	}
}
