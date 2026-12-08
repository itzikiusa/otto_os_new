package assistant

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/assistantrepo"
	"otto/internal/events"
	"otto/internal/mcprepo"
	"otto/internal/personalagentsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"testing"
	"time"
)

func supervisorFixture(t *testing.T) (*TaskSupervisor, *Threads, *Memories, string) {
	t.Helper()
	memories, threads, _, owner := memoriesFixture(t)
	tasks, _ := NewTasks(threads)
	actions, _ := NewTaskActions(tasks, memories)
	files, _ := NewAttachments(threads)
	supervisor, e := NewTaskSupervisor(context.Background(), actions, files)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := supervisor.Close(context.Background()); e != nil {
			t.Error(e)
		}
	})
	return supervisor, threads, memories, owner
}
func TestSupervisorRealReminderTransactionPublishesExactlyOnce(t *testing.T) {
	s, threads, _, owner := supervisorFixture(t)
	ctx := context.Background()
	thread, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	stamp := "2000-01-01T00:00:00+00:00"
	task, e := threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, ThreadID: &thread.ID, Kind: "reminder", State: "queued", Title: "private reminder", RunAt: &stamp, Timezone: "UTC", Schedule: json.RawMessage(`{"cadence":"once","run_at":"2000-01-01T00:00:00Z"}`)})
	if e != nil {
		t.Fatal(e)
	}
	sub := threads.o.Events.Subscribe()
	defer sub.Close()
	done := make(chan error, 2)
	go func() { done <- s.Tick(ctx) }()
	go func() { done <- s.Tick(ctx) }()
	for range 2 {
		if e = <-done; e != nil {
			t.Fatal(e)
		}
	}
	got, e := threads.repo.GetTask(ctx, owner, task.ID)
	if e != nil || got.State != "done" {
		t.Fatal(got, e)
	}
	var notices int
	if e = threads.o.Store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM notifications WHERE source_key=?", "assistant:reminder:"+task.ID).Scan(&notices); e != nil || notices != 1 {
		t.Fatal(notices, e)
	}
	counts := map[string]int{}
	for {
		event, e := sub.TryRecv()
		if e != nil {
			break
		}
		counts[event.TypeName()]++
	}
	if counts[(events.Notification{}).TypeName()] != 1 || counts[(events.AssistantTurn{}).TypeName()] != 1 || counts[(events.AssistantTaskUpdate{}).TypeName()] != 1 {
		t.Fatal(counts)
	}
}
func TestSupervisorSyncsCanonicalDecisionAndClearsThreadlessOwedAnswer(t *testing.T) {
	s, threads, _, owner := supervisorFixture(t)
	ctx := context.Background()
	response, e := s.actions.tasks.RequestApproval(ctx, owner, nil, approvalArgs())
	if e != nil {
		t.Fatal(e)
	}
	aid := valueString(response.Task.NeedsYou, "mcp_approval_id")
	if _, e = mcprepo.NewApprovals(threads.o.Store).Decide(ctx, *aid, false, owner, nil); e != nil {
		t.Fatal(e)
	}
	task, e := threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, Kind: "task", State: "running", Title: "owed"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = threads.repo.SetTaskState(ctx, task.ID, "running", nil, json.RawMessage(`{"followup_pending":true,"followup":"private answer","keep":9007199254740993,"as_float":1.0}`)); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	approval, e := threads.repo.GetTask(ctx, owner, response.Task.ID)
	if e != nil || approval.State != "done" || ApprovalDecision(approval.State, approval.Result) != "denied" {
		t.Fatal(approval, e)
	}
	task, e = threads.repo.GetTask(ctx, owner, task.ID)
	if e != nil || OwedFollowup(task.Result) != nil {
		t.Fatal(task, e)
	}
	var preserved map[string]json.RawMessage
	if e = json.Unmarshal(task.Result, &preserved); e != nil || string(preserved["keep"]) != "9007199254740993" || string(preserved["as_float"]) != "1.0" {
		t.Fatal("owed result lost source Number kind/precision", string(task.Result), e)
	}
	rows, e := threads.repo.NeedsYou(ctx, owner)
	if e != nil || len(rows) != 0 {
		t.Fatal(rows, e)
	}
}
func TestSupervisorExpiresPrivateIncognitoAndUnlinksOnlyInbox(t *testing.T) {
	s, threads, _, owner := supervisorFixture(t)
	ctx := context.Background()
	thread, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude", Incognito: true})
	if e != nil {
		t.Fatal(e)
	}
	inbox := s.files.Inbox(owner)
	if e = os.MkdirAll(inbox, 0700); e != nil {
		t.Fatal(e)
	}
	owned := filepath.Join(inbox, "private.txt")
	outside := filepath.Join(t.TempDir(), "keep.txt")
	for i, path := range []string{owned, outside} {
		if e = os.WriteFile(path, []byte("fixture"), 0600); e != nil {
			t.Fatal(e)
		}
		if e = threads.repo.AddAttachment(ctx, owner, thread.ID, assistantrepo.Attachment{ID: []string{"owned", "outside"}[i], Name: "private", Path: path, MIME: "text/plain", Size: 7}); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = threads.o.Store.Writer.ExecContext(ctx, "UPDATE assistant_threads SET created_at='2000-01-01T00:00:00+00:00' WHERE id=?", thread.ID); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	if _, e = threads.repo.GetThread(ctx, owner, thread.ID); e == nil {
		t.Fatal("expired thread retained")
	}
	if _, e = os.Stat(owned); !os.IsNotExist(e) {
		t.Fatal("inbox attachment retained", e)
	}
	if _, e = os.Stat(outside); e != nil {
		t.Fatal("outside path removed", e)
	}
}
func TestSupervisorCloseCancelsActualBlockedReaderAndJoinsLoop(t *testing.T) {
	s, threads, _, _ := supervisorFixture(t)
	ctx := context.Background()
	threads.o.Store.Reader.SetMaxOpenConns(1)
	conn, e := threads.o.Store.Reader.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	before := threads.o.Store.Reader.Stats().WaitCount
	if e = s.Start(); e != nil {
		t.Fatal(e)
	}
	deadline := time.After(time.Second)
	for threads.o.Store.Reader.Stats().WaitCount == before {
		select {
		case <-deadline:
			t.Fatal("supervisor did not enter actual queued read")
		case <-time.After(time.Millisecond):
		}
	}
	closed, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	if e = s.Close(closed); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e == nil {
		t.Fatal("closed supervisor accepted tick")
	}
	if e = s.Start(); e == nil {
		t.Fatal("closed supervisor restarted")
	}
}

func TestSupervisorSettlesActualFinishedDelegationAndPrunedRun(t *testing.T) {
	s, threads, _, owner := supervisorFixture(t)
	ctx := context.Background()
	if _, e := workspaces.New(threads.o.Store).EnsureScratch(ctx, t.TempDir()); e != nil {
		t.Fatal(e)
	}
	repo := personalagentsrepo.New(threads.o.Store)
	input := personalagentsrepo.NewPersonalAgentDefaults("scratch", "Asked internal")
	input.CreatedBy = &owner
	agent, e := repo.Create(ctx, input)
	if e != nil {
		t.Fatal(e)
	}
	run, e := repo.CreateRun(ctx, personalagentsrepo.NewAgentRun{AgentID: agent.ID, WorkspaceID: "scratch", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.FinishRun(ctx, run.ID, personalagentsrepo.FinishAgentRun{Status: "ok", Summary: "  private summary  "}); e != nil {
		t.Fatal(e)
	}
	thread, e := threads.repo.CreateThread(ctx, assistantrepo.NewThread{OwnerUserID: owner, Provider: "claude"})
	if e != nil {
		t.Fatal(e)
	}
	task, e := threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, ThreadID: &thread.ID, Kind: "delegation", State: "running", Title: "Asked " + agent.Name})
	if e != nil {
		t.Fatal(e)
	}
	if e = threads.repo.SetTaskAgentRun(ctx, task.ID, agent.ID, run.ID); e != nil {
		t.Fatal(e)
	}
	pruned, e := threads.repo.CreateTask(ctx, assistantrepo.NewTask{OwnerUserID: owner, Kind: "delegation", State: "running", Title: "Asked missing"})
	if e != nil {
		t.Fatal(e)
	}
	if e = threads.repo.SetTaskAgentRun(ctx, pruned.ID, agent.ID, "missing-run"); e != nil {
		t.Fatal(e)
	}
	if e = s.Tick(ctx); e != nil {
		t.Fatal(e)
	}
	done, e := threads.repo.GetTask(ctx, owner, task.ID)
	if e != nil || done.State != "done" {
		t.Fatal(done, e)
	}
	turns, e := threads.repo.ListTurns(ctx, thread.ID, nil, 10)
	if e != nil || len(turns) != 1 || turns[0].Text != "*internal* finished: private summary" {
		t.Fatal("source repeated Asked-prefix removal", turns, e)
	}
	failed, e := threads.repo.GetTask(ctx, owner, pruned.ID)
	if e != nil || failed.State != "failed" || valueString(failed.Result, "error") == nil || *valueString(failed.Result, "error") != "run was pruned" {
		t.Fatal(failed, e)
	}
}
