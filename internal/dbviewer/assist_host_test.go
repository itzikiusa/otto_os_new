package dbviewer

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/meta"
	"otto/internal/providerresolve"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillinline"
)

func assistantFixture(t *testing.T) (*Assistant, *Service, string, *events.Bus) {
	t.Helper()
	db, id, _ := queryFixture(t, false)
	home, data, work := t.TempDir(), t.TempDir(), t.TempDir()
	_, e := db.pool.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='w'`, work)
	mustOK(t, e)
	_, e = db.pool.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('alice','agents','edit')`)
	mustOK(t, e)
	bus := mustValue(events.NewBus(128))
	t.Cleanup(bus.Close)
	path := filepath.Join(t.TempDir(), "private-db-agent")
	body := `#!/bin/sh
printf 'fixture ready\n'
count=0
hang=0
while IFS= read -r line; do
 printf '%s\n' "$line" >> input-seen
 case "$line" in *HANG*) hang=1 ;; esac
 case "$line" in
 *'OTTO FINAL REPLY:'*)
  if [ "$hang" = 1 ]; then continue; fi
  target=$(printf '%s' "$line" | sed 's/.*atomically rename it to \([^ ]*\) as your FINAL.*/\1/')
  count=$((count+1))
  printf 'GET fixture\n' > ANSWER.sql
  printf 'private note %s\n' "$count" > NOTE.txt
  printf 'private summary %s\n' "$count" > SUMMARY.md
  printf '{"reply":"private reply"}' > "$target.tmp"
  mv "$target.tmp" "$target"
  printf 'published\n'
 ;;
 esac
done
`
	mustOK(t, os.WriteFile(path, []byte(body), 0700))
	providers := meta.NewRegistry(map[string]meta.ProviderOverride{"fixture": {Cmd: path, Args: []string{"fresh", "{sid}"}, ResumeArgs: []string{"resume", "{sid}"}}}, meta.Host{LookupEnv: func(name string) (string, bool) {
		switch name {
		case "HOME":
			return home, true
		case "PATH":
			return "/usr/bin:/bin", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }})
	manager := sessionmanager.New(sessionsrepo.New(db.pool), bus, providers, sessionmanager.Options{Home: home, DataDir: data})
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		_, _, e := manager.ShutdownForRestart(ctx)
		mustOK(t, e)
	})
	library := contextengine.NewLibrary(filepath.Join(data, "context"))
	mustOK(t, library.PutSkill("db-redis", "fixture-specific DB skill"))
	assistant := mustValue(NewAssistant(AssistantOptions{Registry: mustValue(NewAssistRegistry(db)), Manager: manager, Turns: agentrun.NewService(manager), Providers: mustValue(providerresolve.New(db.pool, providers)), Skills: mustValue(skillinline.New(library, home)), Events: bus, DataDir: data, Home: home, Port: 17777}))
	return assistant, db, id, bus
}

func TestAssistantManagedPrivatePTYTurnResumeSummaryAndDiscard(t *testing.T) {
	a, db, id, bus := assistantFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	user := mustValue(identity.New(db.pool).Get(ctx, "alice"))
	sub := bus.Subscribe()
	defer sub.Close()
	req := AssistRequest{Question: "private question", Provider: testPtr("fixture"), Node: testPtr("kdb:3"), Mode: testPtr("investigate"), ResultContext: testPtr("fixture result")}
	first := mustValue(a.Turn(ctx, id, user, req))
	if first.SQL != "GET fixture" || first.Note != "private note 1" || first.AssistID == "" || first.SessionID == "" {
		t.Fatal(first)
	}
	entry, ok := a.registry.lookup(first.AssistID)
	if !ok {
		t.Fatal("entry not published")
	}
	for _, name := range []string{"SCHEMA.md", "CONTEXT.md", "RESULT.md", "q"} {
		if _, e := os.Stat(filepath.Join(entry.dir, name)); e != nil {
			t.Fatal(e)
		}
	}
	q := mustValue(os.ReadFile(filepath.Join(entry.dir, "q")))
	if !strings.Contains(string(q), entry.key) || !strings.Contains(string(q), "17777") {
		t.Fatal("q tool seed absent")
	}
	info := mustValue(os.Stat(filepath.Join(entry.dir, "q")))
	if info.Mode().Perm() != 0755 {
		t.Fatal(info.Mode())
	}
	result := mustValue(a.registry.QueryTool(ctx, first.AssistID, entry.key, "GET fixture"))
	if result.Error != nil || len(result.Rows) != 1 {
		t.Fatal(result)
	}
	second := mustValue(a.Turn(ctx, id, user, AssistRequest{Question: "second", AssistID: &first.AssistID, Provider: testPtr("ignored-provider")}))
	if second.AssistID != first.AssistID || second.SessionID != first.SessionID || second.Note != "private note 2" {
		t.Fatal(second)
	}
	mustOK(t, os.WriteFile(filepath.Join(entry.dir, "SUMMARY.md"), []byte("stale"), 0600))
	summary := mustValue(a.Summary(ctx, id, first.AssistID, user))
	if summary.Markdown != "private summary 3" {
		t.Fatal(summary)
	}
	_, e := a.Turn(ctx, id, user, AssistRequest{Question: "bad binding", AssistID: &first.AssistID, Node: testPtr("kdb:03")})
	assertErrorKind(t, e, core.NotFound, "DB assistant")
	root := mustValue(identity.New(db.pool).Get(ctx, "root"))
	assertErrorKind(t, a.CloseAssist(ctx, id, first.AssistID, root), core.NotFound, "db assist")
	_, e = db.pool.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='alice' AND feature='agents'`)
	mustOK(t, e)
	// Source discard requires only the bound owner's workspace Editor role.
	mustOK(t, a.CloseAssist(ctx, id, first.AssistID, user))
	if _, ok := a.registry.lookup(first.AssistID); ok {
		t.Fatal("registry survived discard")
	}
	if _, e := os.Stat(entry.dir); !os.IsNotExist(e) {
		t.Fatal("directory survived discard", e)
	}
}

func TestAssistantLivePollOnlyPublishesNonemptyAnswerChanges(t *testing.T) {
	a, _, connection, bus := assistantFixture(t)
	sub := bus.Subscribe()
	defer sub.Close()
	entry := assistEntry{dir: t.TempDir(), workspaceID: "w", connectionID: connection}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stop := a.pollAnswer(ctx, entry, "private-assist", "poll-turn")
	defer stop()
	mustOK(t, os.WriteFile(filepath.Join(entry.dir, "NOTE.txt"), []byte("first note"), 0600))
	mustOK(t, os.WriteFile(filepath.Join(entry.dir, "ANSWER.sql"), []byte("  GET first\n"), 0600))
	event := mustValue(sub.Recv(ctx))
	update, ok := event.(events.DbAssistUpdated)
	if !ok || update.SQL != "GET first" || update.Note != "first note" || update.ClientRequestID != "poll-turn" {
		t.Fatal(event)
	}
	mustOK(t, os.WriteFile(filepath.Join(entry.dir, "NOTE.txt"), []byte("second note"), 0600))
	quiet, stopQuiet := context.WithTimeout(ctx, time.Second)
	_, e := sub.Recv(quiet)
	stopQuiet()
	if e != context.DeadlineExceeded {
		t.Fatal("note-only change published", e)
	}
	mustOK(t, os.WriteFile(filepath.Join(entry.dir, "ANSWER.sql"), []byte("GET second"), 0600))
	event = mustValue(sub.Recv(ctx))
	update, ok = event.(events.DbAssistUpdated)
	if !ok || update.SQL != "GET second" || update.Note != "second note" || update.ClientRequestID != "poll-turn" {
		t.Fatal(event)
	}
}

func TestAssistantAdmissionAndInitialKeyPublicationBoundary(t *testing.T) {
	a, db, id, bus := assistantFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	users := identity.New(db.pool)
	alice := mustValue(users.Get(ctx, "alice"))
	bob := mustValue(users.Get(ctx, "bob"))
	_, e := a.Turn(ctx, id, bob, AssistRequest{Question: "denied", Provider: testPtr("fixture")})
	assertErrorKind(t, e, core.Forbidden, "editor")
	_, e = db.pool.Writer.Exec(`DELETE FROM user_feature_grants WHERE user_id='alice' AND feature='agents'`)
	mustOK(t, e)
	_, e = a.Turn(ctx, id, alice, AssistRequest{Question: "denied", Provider: testPtr("fixture")})
	assertErrorKind(t, e, core.Forbidden, "host agents")
	_, e = db.pool.Writer.Exec(`INSERT INTO user_feature_grants(user_id,feature,capability)VALUES('alice','agents','edit')`)
	mustOK(t, e)
	sub := bus.Subscribe()
	defer sub.Close()
	done := make(chan error, 1)
	go func() {
		_, e := a.Turn(ctx, id, alice, AssistRequest{Question: "HANG until canceled", Provider: testPtr("fixture")})
		done <- e
	}()
	var started events.DbAssistSessionStarted
	for started.SessionID == "" {
		event, e := sub.Recv(ctx)
		mustOK(t, e)
		if value, ok := event.(events.DbAssistSessionStarted); ok {
			started = value
		}
	}
	if _, ok := a.registry.lookup(started.AssistID); ok {
		t.Fatal("initial key published before first successful turn")
	}
	_, e = a.registry.QueryTool(ctx, started.AssistID, "guessed", "GET fixture")
	assertErrorKind(t, e, core.NotFound, "db assist")
	closeCtx, stop := context.WithTimeout(context.Background(), 8*time.Second)
	defer stop()
	mustOK(t, db.Close(closeCtx))
	select {
	case e := <-done:
		if e == nil {
			t.Fatal("canceled turn succeeded")
		}
	case <-closeCtx.Done():
		t.Fatal("DB shutdown left assistant turn alive")
	}
	if _, ok := a.registry.lookup(started.AssistID); ok {
		t.Fatal("failed turn published entry")
	}
	if a.o.Manager.IsLive(started.SessionID) {
		t.Fatal("canceled created session remained live")
	}
}
