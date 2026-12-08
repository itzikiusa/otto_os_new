package archive

import (
	"context"
	"errors"
	"testing"

	"otto/internal/core"
	"otto/internal/sessionsrepo"
)

func TestNativeArchiveFullStatePreservesHistoryAndInvalidatesLiveEpoch(t *testing.T) {
	ctx := context.Background()
	source := pool(t)
	seedSource(t, source)
	src, _ := engine(t, source)
	const thread = "11111111-1111-4111-8111-111111111111"
	const home = "/unavailable/original-provider-home"
	for _, q := range []string{
		`UPDATE sessions SET created_at='2026-10-28T12:00:00+00:00',last_active_at='2026-10-28T12:00:00+00:00',meta_json='{"agent_transport":"codex_app_server","account_id":"missing-account"}',provider_session_id='11111111-1111-4111-8111-111111111111' WHERE id='session'`,
		`INSERT INTO session_agent_state(session_id,epoch,phase,thread_id,active_turn_id,revision,transcript_revision,account_id,provider_home) VALUES('session',42,'working','11111111-1111-4111-8111-111111111111','native-turn',12,2,'missing-account','/unavailable/original-provider-home')`,
		`INSERT INTO session_native_turns(session_id,thread_id,turn_id,status) VALUES('session','11111111-1111-4111-8111-111111111111','native-turn','inProgress')`,
		`INSERT INTO session_native_items(session_id,thread_id,turn_id,item_id,kind,body_json,complete) VALUES('session','11111111-1111-4111-8111-111111111111','native-turn','user-item','userMessage','{"id":"user-item","type":"userMessage","content":[{"type":"text","text":"Saved native question"}]}',1)`,
		`INSERT INTO session_native_items(session_id,thread_id,turn_id,item_id,kind,body_json,complete) VALUES('session','11111111-1111-4111-8111-111111111111','native-turn','assistant-item','agentMessage','{"id":"assistant-item","type":"agentMessage","text":"Saved native answer"}',1)`,
	} {
		if _, e := source.Writer.Exec(q); e != nil {
			t.Fatal(e)
		}
	}
	before, e := sessionsrepo.New(source).NativeTranscript(ctx, "session")
	if e != nil || len(before.Turns) != 2 {
		t.Fatal("durable source transcript fixture invalid", before, e)
	}
	full, e := src.BuildSnapshot(ctx, SnapshotOptions{})
	if e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"session_agent_state", "session_native_turns", "session_native_items"} {
		if len(full.Records[table]) == 0 {
			t.Fatalf("full state archive omitted authoritative native history/epoch table %s", table)
		}
	}
	live, e := sessionsrepo.New(source).NativeState(ctx, "session")
	if e != nil || live.Epoch != 42 || live.Phase != "working" {
		t.Fatal("read-only archive mutated original live control state", live, e)
	}
	portable, e := src.BuildSnapshot(ctx, SnapshotOptions{Portable: true})
	if e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"sessions", "session_agent_state", "session_native_turns", "session_native_items"} {
		if _, ok := portable.Records[table]; ok {
			t.Fatal("portable config archive imported conversation history", table)
		}
	}
	target := pool(t)
	dst, _ := engine(t, target)
	preview, e := dst.PreviewRestore(ctx, full, Abort)
	if e != nil || !preview.CanRestore {
		t.Fatal("native archive is not restorable into fresh schema", preview, e)
	}
	if _, e = dst.RestoreSnapshot(ctx, full, RestoreOptions{Abort, preview.PreviewToken, true}); e != nil {
		t.Fatal(e)
	}
	repo := sessionsrepo.New(target)
	row, e := repo.Get(ctx, "session")
	if e != nil || row.Status != "exited" || row.ProviderSessionID != nil {
		t.Fatal("native archive weakened original inert session-provider identity policy", row, e)
	}
	n, e := repo.NativeState(ctx, "session")
	if e != nil || n.Epoch <= 42 || n.Phase != "disconnected" || n.ActiveTurnID != "" || n.ThreadID != thread {
		t.Fatal("restore reused live native authority or discarded actual thread identity", n, e)
	}
	// Reading does not construct a provider account resolver, touch a native home,
	// start a process, or require the original account/home to be available.
	after, e := repo.NativeTranscript(ctx, "session")
	if e != nil || after.SessionID == nil || *after.SessionID != thread || len(after.Turns) != 2 || after.Cursor != before.Cursor {
		t.Fatal("restored native history unavailable without original profile", after, e)
	}
	if after.Turns[0].Blocks[0].MD != "Saved native question" || after.Turns[1].Blocks[0].MD != "Saved native answer" {
		t.Fatal("archive changed saved native message content", after)
	}
	oldErr := repo.ApplyNativeTurn(ctx, "session", 42, thread, "native-turn", "completed")
	var domain core.Error
	if !errors.As(oldErr, &domain) || domain.Kind != core.Conflict {
		t.Fatal("old source epoch remained a writable restored control token", oldErr)
	}
	next, e := repo.ReserveNativeGeneration(ctx, "session", "missing-account", home)
	if e != nil || next <= n.Epoch || next <= 42 {
		t.Fatal("next native owner reused restored generation", next, n, e)
	}
	n, e = repo.NativeState(ctx, "session")
	if e != nil || n.Phase != "bootstrap" || n.ActiveTurnID != "" {
		t.Fatal("generation reservation auto-activated native work", n, e)
	}
}
