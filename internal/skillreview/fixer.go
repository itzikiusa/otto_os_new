package skillreview

import (
	"context"
	"os"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/skillmodel"
	"otto/internal/workspaces"
	"sync/atomic"
	"time"
)

func (r *Runtime) runFixer(ctx context.Context, flag *atomic.Bool, v skillmodel.SkillReview, ws workspaces.Workspace, user identity.User, row skillmodel.SkillReviewAgent, provider, dir, prompt string) {
	if flag.Load() || ctx.Err() != nil {
		return
	}
	out := fixResultPath(r.o.TempDir, v.ID)
	_ = os.Remove(out)
	persist := func() {
		_ = r.o.Reviews.SetFix(context.WithoutCancel(ctx), v.ID, row)
		r.emit(v.WorkspaceID, v.ID, "done")
	}
	meta := orderedjson.New()
	meta.Set("source", "skillreview")
	meta.Set("review_id", v.ID)
	meta.Set("role", "fixer")
	raw, _ := orderedjson.Marshal(meta)
	session, e := r.o.Manager.Create(ctx, ws, user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, CWD: &dir, Meta: raw}, nil)
	if e != nil {
		row.Status = "error"
		row.Note = "could not start: " + e.Error()
		persist()
		return
	}
	sid := session.ID
	row.Status = "running"
	row.SessionID = &sid
	row.Note = ""
	persist()
	if flag.Load() || ctx.Err() != nil {
		_, _ = r.o.Manager.Archive(context.WithoutCancel(ctx), sid)
		return
	}
	_ = r.o.Manager.SubmitPrompt(ctx, sid, prompt)
	deadline := time.Now().Add(FixTimeout)
	waiting := false
	for {
		if flag.Load() || ctx.Err() != nil {
			_, _ = r.o.Manager.Archive(context.WithoutCancel(ctx), sid)
			return
		}
		if note, ok := readFixNote(out); ok {
			row.Status = "done"
			row.Note = note
			persist()
			return
		}
		handle := r.o.Manager.LiveHandle(sid)
		if handle == nil {
			row.Status = "error"
			row.Note = "session is no longer live"
			persist()
			return
		}
		if handle.HasExited() {
			row.Status = "error"
			row.Note = "session exited before writing its result"
			persist()
			return
		}
		idle := time.Since(handle.LastOutputAt())
		if idle >= WaitingIdle && !waiting {
			waiting = true
			row.Status = "waiting"
			row.Note = "looks blocked on input — Open it to respond"
			persist()
		} else if idle < WaitingIdle && waiting {
			waiting = false
			row.Status = "running"
			row.Note = ""
			persist()
		}
		if !time.Now().Before(deadline) {
			_, _ = r.o.Manager.Archive(context.WithoutCancel(ctx), sid)
			row.Status = "error"
			row.Note = "timed out"
			persist()
			return
		}
		timer := time.NewTimer(OutputPoll)
		select {
		case <-timer.C:
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
		}
	}
}
