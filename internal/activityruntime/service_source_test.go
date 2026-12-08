//go:build !otto_git_plugin_only

package activityruntime

import (
	"context"
	"encoding/json"
	"otto/internal/activityrepo"
	"otto/internal/events"
	"otto/internal/notifications"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"testing"
)

func activityServiceFixture(t *testing.T) (*Service, sessionmodel.Session) {
	t.Helper()
	o, s := proofGateFixture(t)
	ctx := context.Background()
	_, e := s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES('u','u','x','U',0,'2026-01-01T00:00:00Z');INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','Private','/fixture','2026-01-01T00:00:00Z')`)
	if e != nil {
		t.Fatal(e)
	}
	sessions := sessionsrepo.New(s)
	session, e := sessions.Create(ctx, sessionsrepo.NewSession{WorkspaceID: "w", CreatedBy: "u", Kind: sessionmodel.Agent, Provider: "claude", Title: "Agent", CWD: "/fixture", Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	manager := sessionmanager.New(sessions, o.Events, nil, sessionmanager.Options{Home: t.TempDir(), DataDir: t.TempDir(), Activity: activityrepo.New(s)})
	repo, e := notifications.New(s)
	if e != nil {
		t.Fatal(e)
	}
	notices, e := notifications.NewService(repo, o.Events)
	if e != nil {
		t.Fatal(e)
	}
	gate, e := NewProofGate(o)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { gate.Close(context.Background()) })
	svc, e := NewService(ServiceOptions{Lifecycle: ctx, Store: s, Manager: manager, Events: o.Events, ProofGate: gate, Notifications: notices})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { svc.Close(context.Background()) })
	return svc, session
}
func TestSourceWaitingPromptSignalsAttentionEvenWithNoticesOff(t *testing.T) {
	svc, session := activityServiceFixture(t)
	ctx := context.Background()
	repo := svc.notifications.Repo()
	settings, e := repo.GetSettings(ctx)
	if e != nil {
		t.Fatal(e)
	}
	notices := func() int {
		rows, e := repo.List(ctx, 50, notifications.Access{})
		if e != nil {
			t.Fatal(e)
		}
		n := 0
		for _, row := range rows {
			if row.SourceKey != nil && *row.SourceKey == "session:"+session.ID+":waiting" {
				n++
			}
		}
		return n
	}
	next := func(sub *events.Subscription) *events.SessionAttention {
		for {
			e, err := sub.TryRecv()
			if err != nil {
				return nil
			}
			if a, ok := e.(events.SessionAttention); ok {
				return &a
			}
		}
	}
	settings.SessionEvents = false
	if _, e = repo.PutSettings(ctx, settings); e != nil {
		t.Fatal(e)
	}
	rx := svc.events.Subscribe()
	defer rx.Close()
	svc.notifyWaiting(ctx, session, "Claude needs your permission to use Bash")
	a := next(rx)
	normalizerPredicate(t, 1004, a != nil && a.SessionID == session.ID && a.Reason == "prompt")
	normalizerPredicate(t, 1008, notices() == 0)
	settings.SessionEvents = true
	if _, e = repo.PutSettings(ctx, settings); e != nil {
		t.Fatal(e)
	}
	svc.notifyWaiting(ctx, session, "Claude needs your permission to use Bash")
	a = next(rx)
	normalizerPredicate(t, 1013, a != nil && a.SessionID == session.ID && a.Reason == "prompt")
	normalizerPredicate(t, 1017, notices() == 1)
}
func TestSourceAttentionIsForInteractiveAgentSessions(t *testing.T) {
	var s sessionmodel.Session
	if e := json.Unmarshal([]byte(`{"id":"s","workspace_id":"w","kind":"agent","provider":"claude","title":"t","status":"idle","cwd":"/tmp","created_by":"u","created_at":"2026-10-11T00:00:00Z","last_active_at":"2026-10-11T00:00:00Z","archived":false,"meta":{}}`), &s); e != nil {
		t.Fatal(e)
	}
	normalizerPredicate(t, 1029, attentionWanted(s))
	s.Provider = "shell"
	normalizerPredicate(t, 1031, !attentionWanted(s))
	s.Provider = "ssh"
	s.Kind = sessionmodel.Connection
	normalizerPredicate(t, 1034, !attentionWanted(s))
	s.Kind = sessionmodel.Agent
	s.Provider = "codex"
	s.Meta = json.RawMessage(`{"source":"insights"}`)
	normalizerPredicate(t, 1041, !attentionWanted(s))
}
