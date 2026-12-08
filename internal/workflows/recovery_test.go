package workflows

import (
	"strings"
	"testing"
)

// Source: workflow_engine::classify_resume tests. This calls only the pure
// classifier; it neither loads copied state nor starts any run/session.
func TestSourceRecoverySafeAndUnknownOutcome(t *testing.T) {
	t.Parallel()
	g := Graph{Nodes: []Node{{ID: "a", Kind: "agent_prompt"}, {ID: "b", Kind: "log"}}, Edges: []Edge{{ID: "ab", Source: "a", Target: "b"}}}
	r := WorkflowRun{Status: RunRunning, Nodes: []NodeRunState{{NodeID: "a", Status: NodeRunning}, {NodeID: "b", Status: NodePending}}}
	prior := RunScope{StartNode: ptr("a"), OnlyNode: true}
	d := ClassifyResume(g, r, &prior)
	if d.Kind != ResumeRun || !d.Scope.ContinueUnfinished || !d.Scope.OnlyNode || d.Nodes[0].Status != NodePending || r.Nodes[0].Status != NodeRunning {
		t.Fatalf("safe %+v / input %+v", d, r)
	}
	g.Nodes[0].Kind = "git_pr"
	d = ClassifyResume(g, r, &prior)
	if d.Kind != FailRun || d.Nodes[0].Status != NodeError || d.Nodes[1].Status != NodeSkipped || !strings.Contains(d.Error, "outcome is unknown") {
		t.Fatalf("side effect %+v", d)
	}
	r.WaitingApproval = true
	r.ApprovalNodeID = ptr("gate")
	if got := ClassifyResume(g, r, nil); got.Kind != FailRun {
		t.Fatalf("stale approval hid external effect %+v", got)
	}
	for _, kind := range []string{"git_pr", "channel_notify", "api_run", "http_request", "product_rewrite", "product_plan", "product_publish", "self_improve", "swarm_task"} {
		if RestartResumableKind(kind) {
			t.Fatal("unsafe kind", kind)
		}
	}
}
func TestSourceRecoveryApprovalScopeAndFinished(t *testing.T) {
	t.Parallel()
	g := Graph{Nodes: []Node{{ID: "gate", Kind: "human_approval"}}}
	r := WorkflowRun{Status: RunRunning, WaitingApproval: true, ApprovalNodeID: ptr("gate"), Nodes: []NodeRunState{{NodeID: "gate", Status: NodeRunning}}}
	if d := ClassifyResume(g, r, nil); d.Kind != ResumeRun || d.Nodes[0].Status != NodePending {
		t.Fatalf("approval %+v", d)
	}
	r.WaitingApproval = false
	r.Status = RunPending
	r.Nodes[0].Status = NodeSuccess
	if d := ClassifyResume(g, r, nil); d.Kind != FailRun || !strings.Contains(d.Error, "retry scope was lost") {
		t.Fatalf("lost scope %+v", d)
	}
	scope := RunScope{StartNode: ptr("gate"), OnlyNode: true}
	if d := ClassifyResume(g, r, &scope); d.Kind != ResumeRun || d.Scope.ContinueUnfinished || !d.Scope.OnlyNode {
		t.Fatalf("pending exact scope %+v", d)
	}
	r.Status = RunRunning
	if d := ClassifyResume(g, r, nil); d.Kind != FinishRun || d.Status != RunSuccess {
		t.Fatalf("settled %+v", d)
	}
	r.Nodes[0].Status = NodeError
	if d := ClassifyResume(g, r, nil); d.Kind != FinishRun || d.Status != RunError || d.Error != "one or more nodes failed" {
		t.Fatalf("settled error %+v", d)
	}
}
func TestSourceRecoveryCheckpointedLoopAndSettlement(t *testing.T) {
	t.Parallel()
	g := Graph{Nodes: []Node{{ID: "loop", Kind: "loop"}}}
	r := WorkflowRun{Status: RunRunning, Nodes: []NodeRunState{{NodeID: "loop", Status: NodeRunning}}}
	if d := ClassifyResume(g, r, nil); d.Kind != FailRun {
		t.Fatalf("loop without durable evidence %+v", d)
	}
	r.Checkpoints = []WorkflowCheckpoint{{NodeID: "loop", Kind: "loop", Status: NodeRunning}, {NodeID: "loop#1.0", Kind: "agent_prompt", Status: NodeRunning}}
	if d := ClassifyResume(g, r, nil); d.Kind != ResumeRun {
		t.Fatalf("safe checkpoint %+v", d)
	}
	r.Checkpoints[1].Kind = "git_pr"
	if d := ClassifyResume(g, r, nil); d.Kind != FailRun {
		t.Fatalf("unknown inner operation %+v", d)
	}
	states := []NodeRunState{{NodeID: "a", Status: NodeRunning, Activity: &NodeActivity{Phase: "working"}}, {NodeID: "b", Status: NodePending}, {NodeID: "c", Status: NodeSuccess}}
	got := SettleInterruptedNodes(states)
	if got[0].Status != NodeError || got[0].Error == nil || got[0].Activity != nil || got[1].Status != NodeSkipped || got[2].Status != NodeSuccess || states[0].Status != NodeRunning {
		t.Fatalf("settled %+v", got)
	}
}
