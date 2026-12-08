package projector

import (
	"fmt"
	"otto/internal/automation"
	"otto/internal/productrepo"
	"otto/internal/review"
	"otto/internal/swarmrepo"
	"otto/internal/workflows"
	"otto/internal/workgraph"
)

type liveState struct{ runStatus map[string]string }

func runStatusChanged(live *liveState, id, status string) bool {
	if previous, ok := live.runStatus[id]; ok && previous == status {
		return false
	}
	if status == "success" || status == "error" || status == "canceled" {
		delete(live.runStatus, id)
	} else {
		if live.runStatus == nil || len(live.runStatus) >= 4096 {
			live.runStatus = make(map[string]string)
		}
		live.runStatus[id] = status
	}
	return true
}
func prSourceKey(repo string, number uint64) *string {
	if number == 0 {
		return nil
	}
	key := fmt.Sprintf("%s:%d", repo, number)
	return &key
}
func prItemStatus(status workgraph.WorkStatus) workgraph.WorkStatus {
	if status == workgraph.StatusPending || status == workgraph.StatusRunning || status == workgraph.StatusWaiting {
		return workgraph.StatusRunning
	}
	return workgraph.StatusDone
}
func owned[T any](v T) *T { return &v }
func cloned[T any](v *T) *T {
	if v == nil {
		return nil
	}
	return owned(*v)
}
func goalUpsert(g automation.GoalLoop) workgraph.WorkItemUpsert {
	return workgraph.WorkItemUpsert{WorkspaceID: g.WorkspaceID, Kind: workgraph.KindGoalLoop, SourceID: g.ID, Title: g.Name, Goal: owned(g.Name), Status: workgraph.FromSource(workgraph.KindGoalLoop, string(g.Status)), Owner: owned(g.CreatedBy), OwnerKind: workgraph.ActorUser, RepoID: owned(g.RepoPath), Branch: cloned(g.Branch), CostSoFar: owned(g.CostUSD), RiskLevel: workgraph.Risk(workgraph.KindGoalLoop, g.Name), ResultSummary: cloned(g.Summary), ContextSummary: owned(fmt.Sprintf("Goal loop · phase %s, iteration %d (%d%%)", g.Phase, g.CurrentIteration, g.ProgressPct))}
}
func workflowUpsert(run workflows.RunHead, eventNodes *uint32) workgraph.WorkItemUpsert {
	nodes := uint32(0)
	if eventNodes != nil {
		nodes = *eventNodes
	} else if run.NodeCount != nil {
		nodes = *run.NodeCount
	}
	name := "Workflow"
	if run.WorkflowName != nil {
		name = *run.WorkflowName
	}
	title := name + " run"
	return workgraph.WorkItemUpsert{WorkspaceID: run.WorkspaceID, Kind: workgraph.KindWorkflow, SourceID: run.ID, Title: title, Goal: owned(name), Status: workgraph.FromSource(workgraph.KindWorkflow, run.Status), OwnerKind: workgraph.ActorSystem, CostSoFar: owned(0.0), RiskLevel: workgraph.Risk(workgraph.KindWorkflow, title), ResultSummary: cloned(run.Error), ContextSummary: owned(fmt.Sprintf("Workflow run · %d nodes", nodes))}
}
func swarmUpsert(p swarmrepo.SwarmProject, cost *float64) workgraph.WorkItemUpsert {
	description := p.Description
	if description == "" {
		description = "no description"
	}
	return workgraph.WorkItemUpsert{WorkspaceID: p.WorkspaceID, Kind: workgraph.KindSwarm, SourceID: p.ID, Title: p.Name, Goal: cloned(p.GoalMD), Status: workgraph.FromSource(workgraph.KindSwarm, p.Status), Owner: owned(p.CreatedBy), OwnerKind: workgraph.ActorAgent, RepoID: cloned(p.RepoPath), CostSoFar: cloned(cost), RiskLevel: workgraph.Risk(workgraph.KindSwarm, p.Name), ContextSummary: owned("Swarm project · " + description)}
}
func productUpsert(s productrepo.ProductStory) workgraph.WorkItemUpsert {
	return workgraph.WorkItemUpsert{WorkspaceID: s.WorkspaceID, Kind: workgraph.KindProductStory, SourceID: s.ID, Title: s.Title, Status: workgraph.FromSource(workgraph.KindProductStory, s.Stage), Owner: owned(s.CreatedBy), OwnerKind: workgraph.ActorUser, RepoID: cloned(s.CWD), CostSoFar: owned(0.0), RiskLevel: workgraph.Risk(workgraph.KindProductStory, s.Title), ContextSummary: owned(s.SourceKind + " story · stage " + s.Stage)}
}
func reviewLabel(r review.Review, label *string) string {
	if label != nil {
		return *label
	}
	return r.RepoID
}
func reviewUpsert(workspace string, r review.Review, label *string) workgraph.WorkItemUpsert {
	repo := reviewLabel(r, label)
	title := fmt.Sprintf("Review · %s PR #%d", repo, r.PRNumber)
	return workgraph.WorkItemUpsert{WorkspaceID: workspace, Kind: workgraph.KindReview, SourceID: r.ID, Title: title, Goal: owned(fmt.Sprintf("Review PR #%d", r.PRNumber)), Status: workgraph.FromSource(workgraph.KindReview, string(r.Status)), OwnerKind: workgraph.ActorAgent, RepoID: owned(r.RepoID), RiskLevel: workgraph.Risk(workgraph.KindReview, title), ResultSummary: cloned(r.SummaryMD), ContextSummary: owned(fmt.Sprintf("Code review of PR #%d in %s", r.PRNumber, repo))}
}
func reviewPRUpsert(workspace string, r review.Review, label *string) *workgraph.WorkItemUpsert {
	key := prSourceKey(r.RepoID, r.PRNumber)
	if key == nil {
		return nil
	}
	repo := reviewLabel(r, label)
	return &workgraph.WorkItemUpsert{WorkspaceID: workspace, Kind: workgraph.KindPR, SourceID: *key, Title: fmt.Sprintf("PR #%d · %s", r.PRNumber, repo), Status: prItemStatus(workgraph.FromSource(workgraph.KindReview, string(r.Status))), OwnerKind: workgraph.ActorSystem, RepoID: owned(r.RepoID), CostSoFar: owned(0.0), RiskLevel: workgraph.Risk(workgraph.KindPR, repo), ContextSummary: owned(fmt.Sprintf("Pull request #%d in %s", r.PRNumber, repo))}
}
