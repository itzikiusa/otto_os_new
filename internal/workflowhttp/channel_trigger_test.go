package workflowhttp

import (
	"context"
	"encoding/json"
	"otto/internal/channels"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

func workflowChatFixture(t *testing.T) (*fixture, *ChannelTrigger) {
	t.Helper()
	f := setup(t)
	trigger, e := NewChannelTrigger(context.Background(), f.h)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(trigger.Close)
	return f, trigger
}
func workflowChatDefinition(t *testing.T, f *fixture, name string, graph workflows.Graph) workflows.Workflow {
	t.Helper()
	wf, e := f.store.Create(context.Background(), f.ws, name, "First hint\nSecond line", "", graph, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	return wf
}
func workflowChatMessage(f *fixture, text string) channels.ChannelTriggerInput {
	thread := "thread-one"
	return channels.ChannelTriggerInput{WorkspaceID: f.ws, Channel: "slack", Chat: "owned-chat", Thread: &thread, User: "external-chat-user", Text: text}
}
func workflowChatAwait(t *testing.T, f *fixture, id string, want workflows.RunStatus) workflows.WorkflowRun {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		r, e := f.store.GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if r.Status == want {
			return r
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("actual chat workflow did not reach", want)
	return workflows.WorkflowRun{}
}
func TestWorkflowChatSourceHelpUnknownAndClosedAdmission(t *testing.T) {
	f, trigger := workflowChatFixture(t)
	workflowChatDefinition(t, f, "Learn", workflows.Graph{})
	q := workflowChatMessage(f, "help")
	ack := trigger.TryControl(context.Background(), q)
	if ack == nil || !strings.Contains(ack.Reply, workflows.WFControlsHelp()) || !strings.Contains(ack.Reply, "• *Learn* — First hint") || strings.Contains(ack.Reply, "Second line") {
		t.Fatal(ack)
	}
	q.Text = "workflow Unknown: private task"
	ack = trigger.TryStart(context.Background(), q)
	if ack == nil || ack.Reply != "No workflow named **Unknown**. Check `Workflows` for the exact name." {
		t.Fatal(ack)
	}
	q.Text = "run Unknown: private task"
	if got := trigger.TryStart(context.Background(), q); got != nil {
		t.Fatal(got)
	}
	q.Text = workflows.AckPrefix + " **Learn**"
	if got := trigger.TryStart(context.Background(), q); got != nil {
		t.Fatal(got)
	}
	trigger.Close()
	q.Text = "help"
	if got := trigger.TryControl(context.Background(), q); got != nil {
		t.Fatal("closed owner admitted", got)
	}
}
func TestWorkflowChatSourceLegacyActualInputAndStrictLocation(t *testing.T) {
	f, trigger := workflowChatFixture(t)
	wf := workflowChatDefinition(t, f, "Learn", workflows.Graph{Nodes: []workflows.Node{{ID: "log", Kind: "log"}}})
	q := workflowChatMessage(f, "Action: Workflow\nName: Learn\nMsg: preserve exact source\nBranch: develop\nGoals:\n- one\n- two")
	ack := trigger.TryStart(context.Background(), q)
	if ack == nil || !strings.Contains(ack.Reply, "goals: one; two.") {
		t.Fatal(ack)
	}
	runs, e := f.store.ListRuns(context.Background(), wf.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	row := workflowChatAwait(t, f, runs[0].ID, workflows.RunSuccess)
	var input map[string]json.RawMessage
	if e = json.Unmarshal(row.Input, &input); e != nil {
		t.Fatal(e)
	}
	for key, want := range map[string]string{"trigger": "chat", "origin_workspace_id": f.ws, "channel": "slack", "chat": "owned-chat", "thread": "thread-one", "user": "external-chat-user", "name": "Learn", "prompt": "preserve exact source", "msg": "preserve exact source", "base": "develop"} {
		var got string
		if e = json.Unmarshal(input[key], &got); e != nil || got != want {
			t.Fatal(key, got, e)
		}
	}
	var creator *string
	if e = f.db.Reader.QueryRow(`SELECT created_by FROM workflow_runs WHERE id=?`, row.ID).Scan(&creator); e != nil || creator != nil {
		t.Fatal("external user became principal", creator, e)
	}
	q.Text = "Action: Workflow\nName: Learn\nMsg: refused\nWorking Directory: relative-not-a-repo"
	ack = trigger.TryStart(context.Background(), q)
	if ack == nil || !strings.HasPrefix(ack.Reply, "⚠️ Can't start **Learn**:") || !strings.Contains(ack.Reply, "must be an absolute path") {
		t.Fatal(ack)
	}
	runs, e = f.store.ListRuns(context.Background(), wf.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal("rejected location started a run", runs, e)
	}
}
func TestWorkflowChatSourceBindingThreadDedupStatusAndAbort(t *testing.T) {
	f, trigger := workflowChatFixture(t)
	wf := workflowChatDefinition(t, f, "Bound", workflows.Graph{Nodes: []workflows.Node{{ID: "wait", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}}})
	_, e := f.o.Triggers.Create(context.Background(), workflows.NewWorkflowTrigger{WorkflowID: wf.ID, Kind: "chat", Spec: json.RawMessage(`{"channel":"slack","chat":"owned-chat"}`), Enabled: true}, nil)
	if e != nil {
		t.Fatal(e)
	}
	q := workflowChatMessage(f, "<@OTTO> preserve source")
	ack := trigger.TryStart(context.Background(), q)
	if ack == nil || !strings.HasPrefix(ack.Reply, workflows.AckPrefix) {
		t.Fatal(ack)
	}
	runs, e := f.store.ListRuns(context.Background(), wf.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	workflowChatAwait(t, f, runs[0].ID, workflows.RunRunning)
	q.Text = "also check cancellation"
	ack = trigger.TryStart(context.Background(), q)
	if ack == nil || !strings.Contains(ack.Reply, "already running in this thread") {
		t.Fatal(ack)
	}
	runs, e = f.store.ListRuns(context.Background(), wf.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	q.Text = "status"
	ack = trigger.TryControl(context.Background(), q)
	if ack == nil || !strings.Contains(ack.Reply, "*Bound*") || !strings.Contains(ack.Reply, "wait") {
		t.Fatal(ack)
	}
	q.Text = "abort"
	ack = trigger.TryControl(context.Background(), q)
	if ack == nil || !strings.Contains(ack.Reply, "🛑 Aborting run") {
		t.Fatal(ack)
	}
	workflowChatAwait(t, f, runs[0].ID, workflows.RunCanceled)
}
func TestWorkflowChatSourceApprovalCannotBeSkipped(t *testing.T) {
	f, trigger := workflowChatFixture(t)
	wf := workflowChatDefinition(t, f, "Approval", workflows.Graph{Nodes: []workflows.Node{{ID: "approve", Kind: "human_approval"}}})
	q := workflowChatMessage(f, "workflow Approval: private request")
	if ack := trigger.TryStart(context.Background(), q); ack == nil {
		t.Fatal("no accepted source ack")
	}
	runs, e := f.store.ListRuns(context.Background(), wf.ID)
	if e != nil || len(runs) != 1 {
		t.Fatal(runs, e)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		row, e := f.store.GetRun(context.Background(), runs[0].ID)
		if e != nil {
			t.Fatal(e)
		}
		if row.WaitingApproval {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("approval did not park", row)
		}
		time.Sleep(time.Millisecond)
	}
	q.Text = "skip"
	ack := trigger.TryControl(context.Background(), q)
	if ack == nil || !strings.Contains(ack.Reply, "approval step can't be skipped") {
		t.Fatal(ack)
	}
	row, e := f.store.GetRun(context.Background(), runs[0].ID)
	if e != nil || !row.WaitingApproval || row.Status != workflows.RunRunning {
		t.Fatal(row, e)
	}
}

func TestWorkflowChatSourceBindingsNeverCrossWorkspaceAndThreadlessStartsAreDistinct(t *testing.T) {
	f, trigger := workflowChatFixture(t)
	ctx := context.Background()
	other, e := f.o.Workspaces.Create(ctx, "Other", t.TempDir(), f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	foreign, e := f.store.Create(ctx, other.ID, "Foreign", "", "", workflows.Graph{}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	local := workflowChatDefinition(t, f, "Local", workflows.Graph{Nodes: []workflows.Node{{ID: "wait", Kind: "delay", Params: json.RawMessage(`{"ms":10000}`)}}})
	for _, wf := range []workflows.Workflow{foreign, local} {
		_, e = f.o.Triggers.Create(ctx, workflows.NewWorkflowTrigger{WorkflowID: wf.ID, Kind: "chat", Spec: json.RawMessage(`{"channel":"slack","chat":"owned-chat"}`), Enabled: true}, nil)
		if e != nil {
			t.Fatal(e)
		}
	}
	q := workflowChatMessage(f, "workflow Foreign: no cross workspace")
	if ack := trigger.TryStart(ctx, q); ack == nil || !strings.Contains(ack.Reply, "No workflow named **Foreign**") {
		t.Fatal(ack)
	}
	q.Thread = nil
	q.Text = "ordinary bound request"
	for range 2 {
		ack := trigger.TryStart(ctx, q)
		if ack == nil || !strings.Contains(ack.Reply, "**Local**") {
			t.Fatal(ack)
		}
	}
	runs, e := f.store.ListRuns(ctx, local.ID)
	if e != nil || len(runs) != 2 {
		t.Fatal(runs, e)
	}
	rows, e := f.store.ListRuns(ctx, foreign.ID)
	if e != nil || len(rows) != 0 {
		t.Fatal("foreign workspace binding was admitted", rows, e)
	}
	for _, run := range runs {
		if _, e = f.service.Cancel(ctx, run.ID); e != nil {
			t.Fatal(e)
		}
	}
}
func TestWorkflowChatCloseCancelsAndJoinsActualDatabaseWait(t *testing.T) {
	f, trigger := workflowChatFixture(t)
	ctx := context.Background()
	f.db.Reader.SetMaxOpenConns(1)
	conn, e := f.db.Reader.Conn(ctx)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	baseline := f.db.Reader.Stats().WaitCount
	done := make(chan *channels.ChannelTriggerAck, 1)
	go func() { done <- trigger.TryControl(ctx, workflowChatMessage(f, "help")) }()
	deadline := time.Now().Add(5 * time.Second)
	for f.db.Reader.Stats().WaitCount == baseline {
		if time.Now().After(deadline) {
			t.Fatal("actual Reader wait not established")
		}
		time.Sleep(time.Millisecond)
	}
	closed := make(chan struct{})
	go func() { trigger.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("trigger Close failed to cancel and join callback")
	}
	select {
	case <-done:
	default:
		t.Fatal("callback still active after Close")
	}
}
