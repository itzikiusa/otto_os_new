package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"otto/internal/mcprepo"
	"strings"
	"testing"
)

func approvalArgs() json.RawMessage {
	return json.RawMessage(`{"where":"private tracker","what":"post fixture comment","who_sees":"private reviewers","reason":"requested","tool":"issues.comment","destination":"fixture-issue","category":"post","password":"fixture-only-sensitive"}`)
}
func TestApprovalRequestCreatesActualCanonicalQueueAndRedactsArgs(t *testing.T) {
	threads, repo, store, owner, _ := threadsFixture(t)
	tasks, _ := NewTasks(threads)
	ctx := context.Background()
	response, e := tasks.RequestApproval(ctx, owner, nil, approvalArgs())
	if e != nil || response.Decision != "pending" || response.Task.State != "needs_you" || string(response.Reason) != "null" {
		t.Fatal(response, e)
	}
	var needs struct {
		ApprovalID string `json:"mcp_approval_id"`
	}
	if e = json.Unmarshal(response.Task.NeedsYou, &needs); e != nil || needs.ApprovalID == "" {
		t.Fatal(needs, e)
	}
	row, e := mcprepo.NewApprovals(store).Get(ctx, needs.ApprovalID)
	if e != nil || row.Status != "pending" || row.Kind != "assistant_outward" || row.RequestedByKind == nil || *row.RequestedByKind != "agent" || row.ExpiresAt == nil || row.Tool == nil || *row.Tool != "assistant:issues.comment" || strings.Contains(row.ArgsRedactedJSON, "fixture-only-sensitive") {
		t.Fatal(row, e)
	}
	if task, e := repo.GetTask(ctx, owner, response.Task.ID); e != nil || task.ID != response.Task.ID {
		t.Fatal(task, e)
	}
}
func TestApprovalCanonicalLoserCannotInstallAlwaysAllowGrant(t *testing.T) {
	threads, repo, store, owner, _ := threadsFixture(t)
	tasks, _ := NewTasks(threads)
	ctx := context.Background()
	response, e := tasks.RequestApproval(ctx, owner, nil, approvalArgs())
	if e != nil {
		t.Fatal(e)
	}
	var needs struct {
		ApprovalID string `json:"mcp_approval_id"`
	}
	json.Unmarshal(response.Task.NeedsYou, &needs)
	reason := "canonical denial"
	if _, e = mcprepo.NewApprovals(store).Decide(ctx, needs.ApprovalID, false, owner, &reason); e != nil {
		t.Fatal(e)
	}
	resource := "issues.comment|fixture-issue|post|post fixture comment"
	settled, e := tasks.SettleApproval(ctx, needs.ApprovalID, true, owner, nil, &resource)
	if e != nil || settled.Decision != "denied" || settled.AlwaysAllow != nil || settled.Reason == nil || *settled.Reason != reason {
		t.Fatal(settled, e)
	}
	principal, e := repo.AssistantPrincipal(ctx, owner)
	if e != nil {
		t.Fatal(e)
	}
	if grant, e := repo.GrantMode(ctx, principal, "tool_destination", resource); e != nil || grant != nil {
		t.Fatal("loser installed grant", grant, e)
	}
	if ApprovalDecision("done", json.RawMessage(`{"decision":"approved"}`)) != "denied" || ApprovalDecision("done", json.RawMessage(`{"decision":"approved","via":"mcp_approvals"}`)) != "approved" {
		t.Fatal("uncanonical approval accepted")
	}
}
func TestApprovalExistingGrantRetainsSourceTerminalUpdateConflict(t *testing.T) {
	threads, repo, store, owner, _ := threadsFixture(t)
	tasks, _ := NewTasks(threads)
	ctx := context.Background()
	card, e := ApprovalCardFrom(approvalArgs())
	if e != nil {
		t.Fatal(e)
	}
	resource := AlwaysAllowResource(card)
	principal, e := repo.AssistantPrincipal(ctx, owner)
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.SetGrant(ctx, principal, "tool_destination", *resource, "allow"); e != nil {
		t.Fatal(e)
	}
	_, e = tasks.RequestApproval(ctx, owner, nil, approvalArgs())
	var d core.Error
	if !errors.As(e, &d) || d.Kind != core.Conflict || d.Detail != "task already finished" {
		t.Fatal("source terminal update contract", e)
	}
	var n int
	if e = store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM mcp_approvals").Scan(&n); e != nil || n != 0 {
		t.Fatal("shortcut created pending queue", n, e)
	}
	rows, e := repo.ListTasks(ctx, owner, nil, nil, 10)
	if e != nil || len(rows) != 1 || rows[0].Kind != "approval" || rows[0].State != "done" || rows[0].Result != nil {
		t.Fatal("source inserted terminal row before failing update", rows, e)
	}
}

func TestApprovalDecisionUsesExactValueKeys(t *testing.T) {
	for _, raw := range []string{`{"VIA":"mcp_approvals","DECISION":"approved"}`, `{"via":"mcp_approvals","Decision":"approved"}`, `{"via":null,"decision":"approved"}`} {
		if got := ApprovalDecision("done", json.RawMessage(raw)); got != "denied" {
			t.Fatalf("unexpected canonical decision %s for %s", got, raw)
		}
	}
}
