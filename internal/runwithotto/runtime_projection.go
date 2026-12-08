package runwithotto

import (
	"context"
	"otto/internal/events"
	"otto/internal/workgraph"
)

func (r *Runtime) emit(run Run) {
	_, _ = r.o.Events.Publish(events.OttoRunUpdated{WorkspaceID: run.WorkspaceID, RunID: run.ID, Status: string(run.Status)})
}
func (r *Runtime) project(ctx context.Context, run Run) {
	_, _ = r.o.Workgraph.Record(ctx, workgraph.WorkItemUpsert{WorkspaceID: run.WorkspaceID, Kind: workgraph.KindOttoRun, SourceID: run.ID, Title: run.Title, Goal: &run.Goal, Status: workgraph.FromSource(workgraph.KindOttoRun, string(run.Status)), Owner: run.OriginUser, OwnerKind: workgraph.ActorSystem, RepoID: run.RepoID, Branch: run.Branch, RiskLevel: workgraph.Risk(workgraph.KindOttoRun, run.Title), ResultSummary: run.ResultSummary, ContextSummary: run.ContextSummary, StartedByID: &run.CreatedBy})
}
