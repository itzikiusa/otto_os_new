package apiclient

import (
	"context"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
)

const automationCancelled = "Run cancelled. An in-flight request may already have reached its server."
const automationInterrupted = "Daemon stopped during this run; completed steps are retained. Requests are not replayed automatically."

func (engine *AutomationEngine) execute(ctx context.Context, live *liveAutomation, run AutomationRun, inputs automationInputs) AutomationRun {
	rows := inputs.dataset
	if len(rows) == 0 {
		rows = []map[string]any{{}}
	}
	interrupted := func() {
		run.Status = "interrupted"
		message := automationInterrupted
		if live.userCancel.Load() {
			run.Status = "cancelled"
			message = automationCancelled
		}
		run.Error = &message
	}
rowsLoop:
	for rowIdx, row := range rows {
		copied, _ := normalizeValue(inputs.initialVars)
		vars := copied.(map[string]any)
		for key, value := range row {
			vars[key] = value
		}
		for idx, rawStep := range inputs.steps {
			if ctx.Err() != nil {
				interrupted()
				break rowsLoop
			}
			step, _ := rawStep.(map[string]any)
			request := inputs.requests[idx]
			result, err := engine.executor.runStep(ctx, run.WorkspaceID, step, vars, &request, run.CreatedBy, inputs.binding)
			if err != nil {
				if ctx.Err() != nil {
					interrupted()
				} else {
					run.Status = "interrupted"
					message := "Could not execute step: " + ScrubString(err.Error(), inputs.secrets)
					run.Error = &message
				}
				break rowsLoop
			}
			failed := !result.OK
			stepID := core.NewID()
			raw := scrubSavedJSON(decodeValue(jsonText(result)), inputs.secrets)
			if err := decodeWireValue([]byte(jsonText(raw)), &result); err != nil {
				run.Status = "interrupted"
				message := err.Error()
				run.Error = &message
				break rowsLoop
			}
			engine.recordAutomationHistory(ctx, run, request, uint64(rowIdx), stepID, result, inputs.secrets)
			if (len(run.Report.Steps)+1)%50 == 0 {
				engine.pruneHistory(context.WithoutCancel(ctx), run.WorkspaceID)
			}
			if err := engine.executor.repo.AppendRunStep(context.WithoutCancel(ctx), run.WorkspaceID, run.ID, uint64(len(run.Report.Steps)), uint64(rowIdx), stepID, result); err != nil {
				run.Status = "interrupted"
				message := "Could not persist step result: " + err.Error()
				run.Error = &message
				break rowsLoop
			}
			run.Report.Steps = append(run.Report.Steps, result)
			run.ResultRows = append(run.ResultRows, uint64(rowIdx))
			run.ResultIDs = append(run.ResultIDs, stepID)
			engine.publishProgress(run)
			if failed && run.StopOnFailure {
				run.Status = "failed"
				break rowsLoop
			}
		}
	}
	passed := len(run.Report.Steps) == len(inputs.steps)*int(run.DatasetRows)
	for _, step := range run.Report.Steps {
		passed = passed && step.OK
	}
	run.Report.Passed = passed
	if run.Status == "running" {
		run.Status = "failed"
		if passed {
			run.Status = "passed"
		}
	}
	finished := chronotime.Now().RFC3339()
	run.FinishedAt = &finished
	// Finalize best effort, retaining completed durable rows even if the header
	// cannot be saved. Boot recovery marks the surviving running header unknown.
	_ = engine.executor.repo.SaveRunHeader(context.WithoutCancel(ctx), run)
	if len(run.Report.Steps) > 0 {
		engine.pruneHistory(context.WithoutCancel(ctx), run.WorkspaceID)
	}
	engine.pruneRuns(context.WithoutCancel(ctx), run.WorkspaceID, run.AutomationID)
	return run
}

func (engine *AutomationEngine) publishProgress(run AutomationRun) {
	_, _ = engine.executor.events.Publish(events.ApiRunProgress{WorkspaceID: run.WorkspaceID, AutomationID: run.AutomationID, RunID: run.ID, Status: run.Status, StepsDone: uint64(len(run.Report.Steps))})
}
