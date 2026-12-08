package assistantrepo_test

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/assistantrepo"
	"otto/internal/core"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (*assistantrepo.Repo, *state.Store) {
	t.Helper()
	store, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "assistant.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return assistantrepo.New(store), store
}
func text(v string) *string { return &v }
func number(v int64) *int64 { return &v }
func TestSourceOwnerSlotPinAndRowIDPaging(t *testing.T) {
	r, store := fixture(t)
	ctx := context.Background()
	a, err := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Title: "A", Provider: "claude", SpaceSlot: number(2)})
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Title: "B", Provider: "claude", SpaceSlot: number(2)})
	if err != nil {
		t.Fatal(err)
	}
	a, err = r.GetThread(ctx, "alice", a.ID)
	if err != nil || a.SpaceSlot != nil || a.Status != "asleep" {
		t.Fatal("source slot takeover/status", err)
	}
	if _, err = r.GetThread(ctx, "bob", b.ID); !isKind(err, core.NotFound) {
		t.Fatal("owner boundary", err)
	}
	if err = r.SetThreadSession(ctx, b.ID, text("claude-session"), "claude", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err = r.SetThreadPin(ctx, b.ID, true, text("codex"), nil, nil); err != nil {
		t.Fatal(err)
	}
	b, err = r.GetThread(ctx, "alice", b.ID)
	if err != nil || b.SessionID != nil || b.Provider != "codex" {
		t.Fatal("pin switched but retained old session", err)
	}
	for _, item := range []struct{ id, value string }{{"ZZZ", "first"}, {"AAA", "second"}, {"MMM", "third"}} {
		if _, err = store.Writer.ExecContext(ctx, `INSERT INTO assistant_turns(id,thread_id,role,text,created_at) VALUES(?,?,'assistant',?,'same-time')`, item.id, a.ID, item.value); err != nil {
			t.Fatal(err)
		}
	}
	turns, err := r.ListTurns(ctx, a.ID, nil, 2)
	if err != nil || len(turns) != 2 || turns[0].Text != "second" || turns[1].Text != "third" {
		t.Fatal("rowid oldest-first page", turns, err)
	}
	turns, err = r.ListTurns(ctx, a.ID, text("AAA"), 10)
	if err != nil || len(turns) != 1 || turns[0].ID != "ZZZ" {
		t.Fatal("rowid cursor", err)
	}
	raw, _ := json.Marshal(b)
	if string(raw) == "" || containsKey(raw, "owner_user_id") {
		t.Fatal("owner leaked on wire")
	}
}
func containsKey(raw []byte, key string) bool {
	var obj map[string]any
	_ = json.Unmarshal(raw, &obj)
	_, ok := obj[key]
	return ok
}
func isKind(err error, kind core.Kind) bool {
	var e core.Error
	return errors.As(err, &e) && e.Kind == kind
}
func TestSourceIndexedTurnsTerminalFenceAndExplicitNull(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	thread, err := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	input := assistantrepo.NewTurn{ThreadID: thread.ID, Role: "assistant", Text: "growing", SourceRef: text("native-turn")}
	first, err := r.UpsertIndexedTurn(ctx, input)
	if err != nil || first == nil {
		t.Fatal("missing first index", err)
	}
	unchanged, err := r.UpsertIndexedTurn(ctx, input)
	if err != nil || unchanged != nil {
		t.Fatal("unchanged index emitted", err)
	}
	input.Text = "growing final"
	input.Model = text("native-model")
	changed, err := r.UpsertIndexedTurn(ctx, input)
	if err != nil || changed == nil || changed.ID != first.ID || changed.Model == nil {
		t.Fatal("growing reply identity", err)
	}
	task, err := r.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: "alice", ThreadID: &thread.ID, Kind: "reminder", State: "needs_you", NeedsYou: json.RawMessage(`{"why":"private"}`)})
	if err != nil {
		t.Fatal(err)
	}
	task, err = r.SetTaskState(ctx, task.ID, "running", json.RawMessage(`null`), nil)
	if err != nil || task.NeedsYou != nil {
		t.Fatal("explicit null not SQL NULL", err)
	}
	task, err = r.SetTaskState(ctx, task.ID, "done", nil, json.RawMessage(`{"done":true}`))
	if err != nil || task.FinishedAt == nil {
		t.Fatal("terminal stamp", err)
	}
	if _, err = r.SetTaskState(ctx, task.ID, "running", nil, nil); !isKind(err, core.Conflict) {
		t.Fatal("finished task reopened", err)
	}
}
func TestSourceReminderAtomicRecoveryAndAttachmentDelete(t *testing.T) {
	r, store := fixture(t)
	ctx := context.Background()
	thread, err := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	attachment := assistantrepo.Attachment{ID: "private-attachment", Name: "document", Path: filepath.Join(t.TempDir(), "document.txt"), MIME: "text/plain", Size: 3}
	if err = r.AddAttachment(ctx, "alice", thread.ID, attachment); err != nil {
		t.Fatal(err)
	}
	task, err := r.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: "alice", ThreadID: &thread.ID, Kind: "reminder", State: "running", Title: "Recover me", RunAt: text("2026-10-01T00:00:00+00:00")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Writer.ExecContext(ctx, `CREATE TRIGGER reject_notice BEFORE INSERT ON notifications BEGIN SELECT RAISE(ABORT,'fixture rejected notice'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err = r.CompleteReminder(ctx, task.ID, "2026-10-02T00:00:00+00:00"); err == nil {
		t.Fatal("trigger did not abort")
	}
	turns, err := r.ListTurns(ctx, thread.ID, nil, 100)
	if err != nil || len(turns) != 0 {
		t.Fatal("half reminder turn committed", err)
	}
	if _, err = store.Writer.ExecContext(ctx, "DROP TRIGGER reject_notice"); err != nil {
		t.Fatal(err)
	}
	delivered, err := r.CompleteReminder(ctx, task.ID, "2026-10-02T00:00:00+00:00")
	if err != nil || delivered == nil || delivered.Turn == nil || delivered.Task.State != "done" || delivered.Notice.ID == "" {
		t.Fatal("incomplete source delivery", err)
	}
	repeated, err := r.CompleteReminder(ctx, task.ID, "2026-10-02T00:00:00+00:00")
	if err != nil || repeated != nil {
		t.Fatal("duplicate reminder", err)
	}
	deleted, paths, err := r.DeleteThread(ctx, "alice", thread.ID)
	if err != nil || deleted.ID != thread.ID || len(paths) != 1 || paths[0] != attachment.Path {
		t.Fatal("atomic delete attachment snapshot", err)
	}
}

func TestSourceStoredAttachmentStructUsesExactKnownFieldNames(t *testing.T) {
	r, store := fixture(t)
	ctx := context.Background()
	thread, err := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	raw := `[{"id":"source-id","ID":"ignored-case-variant","name":"N","path":"/private/N","mime":"text/plain","size":1}]`
	if _, err = store.Writer.ExecContext(ctx, `INSERT INTO assistant_turns(id,thread_id,role,attachments_json,created_at) VALUES('knowncase',?,'assistant',?,'source-string-time')`, thread.ID, raw); err != nil {
		t.Fatal(err)
	}
	turn, err := r.GetTurn(ctx, "knowncase")
	if err != nil || len(turn.Attachments) != 1 || turn.Attachments[0].ID != "source-id" {
		t.Fatal("Serde struct field matching diverged", turn.Attachments, err)
	}
}

func TestSourceThreadMutationsAttachmentSelectionAndIncognito(t *testing.T) {
	r, store := fixture(t)
	ctx := context.Background()
	slot := int64(1)
	a, err := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Title: "first", Provider: "claude", SpaceSlot: &slot, Incognito: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Provider: "claude", SpaceSlot: number(5)}); !isKind(err, core.Invalid) {
		t.Fatal("invalid slot", err)
	}
	var clear *int64
	a, err = r.UpdateThread(ctx, "alice", a.ID, text("renamed"), &clear)
	if err != nil || a.SpaceSlot != nil || a.Title != "renamed" {
		t.Fatal("explicit slot clear", err)
	}
	if err = r.SetFailoverChoice(ctx, a.ID, "switch"); err != nil {
		t.Fatal(err)
	}
	if err = r.SetFailoverChoice(ctx, a.ID, "unknown"); !isKind(err, core.Invalid) {
		t.Fatal("invalid failover", err)
	}
	if _, err = store.Writer.ExecContext(ctx, "UPDATE assistant_threads SET created_at='2026-01-01',last_turn_at=NULL WHERE id=?", a.ID); err != nil {
		t.Fatal(err)
	}
	expired, err := r.ExpiredIncognito(ctx, "2026-02-01")
	if err != nil || len(expired) != 1 || expired[0].ID != a.ID {
		t.Fatal("incognito cutoff", err)
	}
	for _, id := range []string{"one", "two"} {
		if err = r.AddAttachment(ctx, "alice", a.ID, assistantrepo.Attachment{ID: id, Name: id, Path: "/private/" + id, MIME: "text/plain", Size: 1}); err != nil {
			t.Fatal(err)
		}
	}
	got, err := r.Attachments(ctx, "alice", a.ID, []string{"two", "missing", "one", "two"})
	if err != nil || len(got) != 3 || got[0].ID != "two" || got[2].ID != "two" {
		t.Fatal("source attachment order/duplicates", err)
	}
	got, err = r.Attachments(ctx, "bob", a.ID, []string{"one"})
	if err != nil || len(got) != 0 {
		t.Fatal("attachment owner boundary", err)
	}
	ids := make([]string, 21)
	for i := range ids {
		ids[i] = "missing"
	}
	ids[20] = "one"
	got, err = r.Attachments(ctx, "alice", a.ID, ids)
	if err != nil || len(got) != 0 {
		t.Fatal("first20 source cap", err)
	}
	paths, err := r.AttachmentPaths(ctx, "alice")
	if err != nil || len(paths) != 2 {
		t.Fatal("live attachment references", err)
	}
	page, err := r.ListThreadsPage(ctx, "alice", 0, -1)
	if err != nil || len(page) != 1 {
		t.Fatal("thread page clamp", err)
	}
}
func TestSourceTaskQueriesExecutionCASAndRoutingPrincipal(t *testing.T) {
	r, store := fixture(t)
	ctx := context.Background()
	task, err := r.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: "alice", Kind: "delegation", State: "running"})
	if err != nil {
		t.Fatal(err)
	}
	if err = r.BindTaskExecution(ctx, task.ID, "execution-one"); err != nil {
		t.Fatal(err)
	}
	if err = r.SetTaskAgentRun(ctx, task.ID, "agent", "run"); err != nil {
		t.Fatal(err)
	}
	running, err := r.RunningDelegations(ctx)
	if err != nil || len(running) != 1 || running[0].AgentRunID == nil {
		t.Fatal("running delegation", err)
	}
	if _, err = r.SetTaskStateWithExecution(ctx, task.ID, "needs_you", json.RawMessage(`{"kind":"question"}`), nil, text("execution-two")); err != nil {
		t.Fatal(err)
	}
	queue, err := r.NeedsYou(ctx, "alice")
	if err != nil || len(queue) != 1 || queue[0].ThreadExecutionID == nil || *queue[0].ThreadExecutionID != "execution-two" {
		t.Fatal("needs-you execution binding", err)
	}
	count, err := r.CountNeedsYou(ctx, "bob")
	if err != nil || count != 0 {
		t.Fatal("queue owner", err)
	}
	won, err := r.ClaimTask(ctx, task.ID, "needs_you", "running")
	if err != nil || !won {
		t.Fatal("CAS claim", err)
	}
	won, err = r.ClaimTask(ctx, task.ID, "needs_you", "running")
	if err != nil || won {
		t.Fatal("duplicate claim", err)
	}
	if _, err = r.SetTaskState(ctx, task.ID, "running", nil, json.RawMessage(`{"followup_pending":true}`)); err != nil {
		t.Fatal(err)
	}
	pending, err := r.TasksWithPendingFollowup(ctx)
	if err != nil || len(pending) != 1 {
		t.Fatal("owed followups", err)
	}
	listed, err := r.ListTasks(ctx, "alice", text("running"), nil, 10)
	if err != nil || len(listed) != 1 {
		t.Fatal("task filters", err)
	}
	approval, err := r.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: "bob", Kind: "approval", State: "needs_you"})
	if err != nil {
		t.Fatal(err)
	}
	approvals, err := r.OpenApprovals(ctx)
	if err != nil || len(approvals) != 1 || approvals[0].ID != approval.ID {
		t.Fatal("global approval tick", err)
	}
	if err = r.PutRouting(ctx, "alice", json.RawMessage(`{"targets":{}}`), true, true); err != nil {
		t.Fatal(err)
	}
	if _, err = store.Writer.ExecContext(ctx, "UPDATE assistant_routing SET updated_at='stored-string-time' WHERE owner_user_id='alice'"); err != nil {
		t.Fatal(err)
	}
	if err = r.SetLimits(ctx, "alice", json.RawMessage(`[]`)); err != nil {
		t.Fatal(err)
	}
	routing, err := r.Routing(ctx, "alice")
	if err != nil || routing == nil || !routing.AutoFailover || !routing.MemoryApproval || routing.UpdatedAt == nil || *routing.UpdatedAt != "stored-string-time" {
		t.Fatal("limits changed routing settings/timestamp", err)
	}
	principal, err := r.AssistantPrincipal(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	same, err := r.AssistantPrincipal(ctx, "alice")
	if err != nil || same != principal {
		t.Fatal("principal identity", err)
	}
	if err = r.SetGrant(ctx, principal, "tool_destination", "send|private", "ask"); err != nil {
		t.Fatal(err)
	}
	if err = r.SetGrant(ctx, principal, "tool_destination", "send|private", "deny"); err != nil {
		t.Fatal(err)
	}
	mode, err := r.GrantMode(ctx, principal, "tool_destination", "send|private")
	if err != nil || mode == nil || *mode != "deny" {
		t.Fatal("grant upsert", err)
	}
}
func TestSourceLegacyReminderFragmentsAndCorruptNoticeRollback(t *testing.T) {
	r, store := fixture(t)
	ctx := context.Background()
	thread, err := r.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: "alice", Provider: "claude"})
	if err != nil {
		t.Fatal(err)
	}
	task, err := r.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: "alice", ThreadID: &thread.ID, Kind: "reminder", State: "running", Title: "legacy", RunAt: text("2026-01-01")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.Writer.ExecContext(ctx, `INSERT INTO assistant_turns(id,thread_id,role,kind,text,data_json,created_at) VALUES('legacy-turn',?,'system','reminder','legacy preserved',?,'2026-01-01')`, thread.ID, `{"task_id":"`+task.ID+`"}`); err != nil {
		t.Fatal(err)
	}
	source := "assistant:reminder:" + task.ID
	if _, err = store.Writer.ExecContext(ctx, `INSERT INTO notifications(id,created_at,read,kind,severity,title,body,source_key,user_id) VALUES('legacy-notice','corrupt-time',0,'system','info','legacy','legacy',?,'alice')`, source); err != nil {
		t.Fatal(err)
	}
	if _, err = r.CompleteReminder(ctx, task.ID, "2026-02-01T00:00:00+00:00"); err == nil {
		t.Fatal("corrupt notice was validated after commit")
	}
	task, err = r.GetTaskAny(ctx, task.ID)
	if err != nil || task.State != "running" {
		t.Fatal("failed delivery completed", err)
	}
	if _, err = store.Writer.ExecContext(ctx, `UPDATE notifications SET created_at='2026-01-01T00:00:00+00:00' WHERE id='legacy-notice'`); err != nil {
		t.Fatal(err)
	}
	delivered, err := r.CompleteReminder(ctx, task.ID, "2026-02-01T00:00:00+00:00")
	if err != nil || delivered == nil || delivered.Turn != nil || delivered.Notice.ID != "legacy-notice" {
		t.Fatal("legacy fragments duplicated", err)
	}
}
func TestSourceValueMaterializationPrecedesSQLiteJSONQueries(t *testing.T) {
	r, store := fixture(t)
	ctx := context.Background()
	task, err := r.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: "alice", Kind: "task", State: "queued", Schedule: json.RawMessage(`{"cadence":"wrong","cadence":"once"}`)})
	if err != nil {
		t.Fatal(err)
	}
	var cadence string
	if err = store.Reader.QueryRowContext(ctx, "SELECT json_extract(schedule_json,'$.cadence') FROM assistant_tasks WHERE id=?", task.ID).Scan(&cadence); err != nil || cadence != "once" {
		t.Fatal("stored source Value retained duplicate first key", cadence, err)
	}
}

func TestReminderBeginFailureKeepsSourceStage(t *testing.T) {
	r, store := fixture(t)
	if e := store.Close(); e != nil {
		t.Fatal(e)
	}
	_, e := r.CompleteReminder(context.Background(), "not-opened", "2026-10-24T00:00:00+00:00")
	var problem core.Error
	if !errors.As(e, &problem) || problem.Kind != core.Internal || !strings.HasPrefix(problem.Detail, "begin reminder delivery:") {
		t.Fatal(e)
	}
}
