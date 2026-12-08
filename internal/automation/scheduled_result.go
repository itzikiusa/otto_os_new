package automation

import (
	"context"
	"os"
	"otto/internal/cadence"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/proof"
	"path/filepath"
	"time"
)

type executionResult struct {
	Report                   *string
	SessionID, WorkflowRunID *string
	Attempts                 int64
	Failure                  error
	Canceled, Skipped        bool
}

func parseTaskTime(v *string) *chronotime.Time {
	if v == nil {
		return nil
	}
	t, e := chronotime.ParseRFC3339(*v)
	if e != nil {
		return nil
	}
	return &t
}
func servedFor(task ScheduledTask) chronotime.Time {
	now := chronotime.Now()
	created := parseTaskTime(&task.CreatedAt)
	cursor := cadence.EffectiveCursor(task.Schedule, parseTaskTime(task.LastRunAt), parseTaskTime(task.ArmedAt))
	return cadence.ServedOccurrence(task.Schedule, cursor, created, now, cadence.TaskTZ(task.Timezone))
}
func SettleSchedule(ctx context.Context, repo *ScheduledTasksRepo, task ScheduledTask, status string, served chronotime.Time) error {
	var next *string
	if t := cadence.NextRun(task.Schedule, served, cadence.TaskTZ(task.Timezone)); t != nil {
		v := t.RFC3339()
		next = &v
	}
	at := served.RFC3339()
	_, e := repo.SettleGeneration(ctx, task.ID, task.ScheduleGeneration, &at, status, next)
	return e
}
func (s *ScheduledService) settle(task ScheduledTask, status string, served chronotime.Time) {
	wait := s.settleWait
	if wait == nil {
		wait = scheduledSleep
	}
	for i := 0; i < 5; i++ {
		e := SettleSchedule(context.Background(), s.o.Tasks, task, status, served)
		if e == nil {
			return
		}
		s.log("scheduled task cursor write", e)
		if !wait(s.ctx, time.Duration(i+1)*200*time.Millisecond) {
			break
		}
	}
	_ = wait(s.ctx, s.settleHold)
	s.log("scheduled task final cursor write", SettleSchedule(context.Background(), s.o.Tasks, task, status, served))
}
func (s *ScheduledService) recordFinish(id string, f FinishRun) bool {
	write := s.o.Tasks.FinishRunIfRunning
	if f.Status == "canceled" {
		write = s.o.Tasks.FinishCanceledRun
	}
	var last error
	for i := 0; i < 3; i++ {
		updated, err := write(context.Background(), id, f)
		if err == nil {
			return updated
		}
		last = err
		s.log("scheduled task result write", last)
		if !scheduledSleep(s.ctx, time.Duration(i+1)*200*time.Millisecond) {
			break
		}
	}
	message := "The run finished but its result couldn’t be saved: "
	if last != nil {
		message += last.Error()
	}
	updated, err := s.o.Tasks.FinishRunIfRunning(context.Background(), id, FinishRun{Status: "error", Error: &message})
	s.log("scheduled task minimal result write", err)
	return updated
}
func (s *ScheduledService) saveReport(taskID, runID, body string) (path, relative *string, failure *string) {
	rel := ReportRel(taskID, runID, chronotime.Now())
	abs := filepath.Join(s.o.DataDir, "scheduled", rel)
	var e error
	if e = os.MkdirAll(filepath.Dir(abs), 0755); e != nil {
		e = internal("create report dir: " + e.Error())
	} else if e = os.WriteFile(abs, []byte(body), 0666); e != nil {
		e = internal("write report: " + e.Error())
	}
	if e != nil {
		message := "The report couldn’t be saved: " + e.Error()
		return nil, nil, &message
	}
	return &abs, &rel, nil
}
func (s *ScheduledService) finishResult(task ScheduledTask, id, trigger string, served chronotime.Time, result executionResult) {
	ctx := context.Background()
	if existing, ge := s.o.Tasks.GetRun(ctx, id); ge == nil && existing.Status != "running" && !(result.Canceled && existing.Status == "canceled") {
		// Already settled (e.g. canceled via CancelHandoff) before finishResult started:
		// skip report write, external delivery, proof pack, cursor advance, and events.
		return
	}
	f := FinishRun{Status: "ok", SessionID: result.SessionID, WorkflowRunID: result.WorkflowRunID, Attempts: max(result.Attempts, 1)}
	if result.Failure == nil {
		body := ""
		if result.Report != nil {
			body = *result.Report
		}
		f.Summary = ExtractSummary(body)
		f.ReportPath, f.ReportRel, f.Error = s.saveReport(task.ID, id, body)
		hash := ReportHash(body)
		f.ReportHash = &hash
		if f.Error != nil {
			f.Status = "error"
		}
		if task.NotifyOnChange {
			prev, e := s.o.Tasks.LastOKReportHash(ctx, task.ID, id, task.Destination)
			if e == nil && prev != nil && ReportHashMatches(*prev, body) {
				f.SkippedDelivery = true
			}
		}
		if !f.SkippedDelivery && s.o.Delivery != nil {
			delivered := s.o.Delivery.Deliver(s.ctx, task.WorkspaceID, task.CreatedBy, task.Name, task.Destination, f.Summary, body)
			f.Delivered, f.DeliveryError = delivered.Delivered, delivered.Error
		}
		if task.AttachProof && s.o.Proof != nil {
			owner := "system"
			if task.CreatedBy != nil {
				owner = *task.CreatedBy
			}
			pack, e := s.o.Proof.Repository().EnsurePack(ctx, task.WorkspaceID, proof.WorkItemTask, id, "Scheduled task: "+task.Name, owner)
			if e == nil {
				_, _ = s.o.Proof.UpsertContentArtifact(ctx, pack, proof.ArtifactLog, "Scheduled run report", body, proof.ArtifactInfo, map[string]any{"task_id": task.ID, "provider": task.Provider, "session_id": result.SessionID, "workflow_run_id": result.WorkflowRunID, "attempts": result.Attempts}, owner)
				_, _ = s.o.Proof.RecomputeAndEmit(ctx, pack.ID)
				f.ProofPackID = &pack.ID
			}
		}
		// The report and execution outcome remain independent of destination errors.
	} else {
		f.Status = "error"
		if result.Canceled {
			f.Status = "canceled"
		} else if result.Skipped {
			f.Status = "skipped"
		}
		message := result.Failure.Error()
		f.Error = &message
		if result.Report != nil {
			f.Summary = ExtractSummary(*result.Report)
			var saveError *string
			f.ReportPath, f.ReportRel, saveError = s.saveReport(task.ID, id, *result.Report)
			if saveError != nil {
				message += ". " + *saveError
			}
		}
	}
	if !s.recordFinish(id, f) {
		existing, ge := s.o.Tasks.GetRun(ctx, id)
		// Allow stopResult's own canceled settlement (CancelHandoff already set status='canceled'),
		// but refuse late non-cancel writers so cancellation, report, and cursor state stay intact.
		if ge != nil || !(result.Canceled && existing.Status == "canceled") {
			if f.ReportPath != nil && (ge != nil || existing.ReportPath == nil || *existing.ReportPath != *f.ReportPath) {
				_ = os.Remove(*f.ReportPath)
				_ = os.Remove(filepath.Dir(*f.ReportPath))
			}
			return
		}
	}
	if SettlesSchedule(trigger, result.Skipped) {
		s.settle(task, f.Status, served)
	} else {
		s.log("scheduled task status write", s.o.Tasks.SetLastStatus(ctx, task.ID, f.Status))
	}
	paths, e := s.o.Tasks.PruneRuns(ctx, task.ID, 100)
	if e != nil {
		s.log("scheduled task report pruning", e)
	} else {
		for _, p := range paths {
			_ = os.Remove(p)
		}
	}
	s.emit(task, id, f.Status)
	key := StreakKey("scheduled_task", task.ID)
	deliveryFailure := f.DeliveryError
	if f.Delivered {
		deliveryFailure = nil
	}
	if result.Failure == nil && f.Error == nil && deliveryFailure == nil {
		s.o.Notices.Clear(key)
	} else if !result.Canceled && !result.Skipped {
		body := ""
		title := "Scheduled task “" + task.Name + "” failed"
		if result.Failure != nil {
			body = result.Failure.Error()
		} else if f.Error != nil {
			body = *f.Error
		} else if deliveryFailure != nil {
			body = *deliveryFailure
			title = "Scheduled task “" + task.Name + "” couldn’t deliver its report"
		}
		s.log("scheduled task notice", s.o.Notices.NotifyFailure(ctx, RunNotice{Key: key, Severity: events.NoticeSeverityError, Title: title, Body: body, Route: "scheduled-tasks/" + task.ID + "/runs/" + id, WorkspaceID: &task.WorkspaceID, UserID: task.CreatedBy}))
	}
}
