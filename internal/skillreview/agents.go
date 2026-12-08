package skillreview

import (
	"context"
	"fmt"
	"os"
	"otto/internal/agentrun"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"strings"
	"sync/atomic"
	"time"
)

const AgentTimeout = time.Hour
const FixTimeout = time.Hour
const SummarizerTimeout = 600 * time.Second
const OutputPoll = time.Second
const WaitingIdle = 120 * time.Second

func (r *Runtime) runReviewAgents(ctx context.Context, flag *atomic.Bool, v skillmodel.SkillReview, ws workspaces.Workspace, user identity.User, providers []string, dir string, report skillmodel.SkillStaticReport) error {
	agents := make([]skillmodel.SkillReviewAgent, 0, len(providers)+1)
	for _, p := range providers {
		agents = append(agents, skillmodel.SkillReviewAgent{Name: p, Provider: p, Status: "pending", Findings: []skillmodel.SkillFinding{}})
	}
	agents = append(agents, skillmodel.SkillReviewAgent{Name: "summarizer", Provider: "claude", Status: "pending", Findings: []skillmodel.SkillFinding{}})
	if e := r.o.Reviews.SetAgents(ctx, v.ID, agents); e != nil {
		return e
	}
	for _, p := range providers {
		_ = r.o.Trust.Ensure(p, dir)
	}
	method := reviewerMethod()
	reviewers := make([]agentrun.Reviewer[[]skillmodel.SkillFinding], 0, len(providers))
	for i, p := range providers {
		reviewers = append(reviewers, func(ctx context.Context) ([]skillmodel.SkillFinding, error) {
			return r.runReviewer(ctx, flag, v, ws, user, uint64(i), agents[i], p, dir, method), nil
		})
	}
	batches := func(results []agentrun.IndexedResult[[]skillmodel.SkillFinding]) ([]skillmodel.SkillFinding, []string) {
		all := []skillmodel.SkillFinding{}
		batches := []string{}
		for _, result := range results {
			all = append(all, result.Value...)
			if len(result.Value) > 0 {
				b, _ := skillmodel.Marshal(result.Value)
				batches = append(batches, string(b))
			}
		}
		return all, batches
	}
	fallback := func(results []agentrun.IndexedResult[[]skillmodel.SkillFinding]) skillmodel.SkillReviewSummary {
		all, _ := batches(results)
		return mergeSummary(report, all)
	}
	index := uint64(len(providers))
	row := agents[index]
	outcome := agentrun.RunFanoutUntil(ctx, reviewers, 0, flag.Load,
		func(ctx context.Context, results []agentrun.IndexedResult[[]skillmodel.SkillFinding]) (skillmodel.SkillReviewSummary, error) {
			all, batchText := batches(results)
			summary := mergeSummary(report, all)
			if r.beforeSummary != nil {
				r.beforeSummary()
			}
			text, e := r.o.Orchestrator.RunAgent(ctx, summarizerPrompt(v.SkillName, report, batchText, v.Instructions), dir, nil, SummarizerTimeout)
			if e != nil {
				return summary, e
			}
			if parsed, ok := parseSummary(text); ok {
				if len(strings.TrimSpace(parsed.Verdict)) > 0 {
					summary.Verdict = parsed.Verdict
				}
				if len(parsed.PatchPlan) > 0 {
					summary.PatchPlan = parsed.PatchPlan
				}
				if len(parsed.Findings) > 0 {
					summary.Findings = dedupeFindings(append(summary.Findings, parsed.Findings...))
				}
			}
			return summary, nil
		}, fallback, func(slot agentrun.Slot, state agentrun.SlotState) {
			if slot.Kind == agentrun.SummarizerSlot && state.Kind == agentrun.SlotRunning {
				running := row
				running.Status = "running"
				_ = r.o.Reviews.SetAgentAt(ctx, v.ID, index, running)
				r.emit(v.WorkspaceID, v.ID, "running")
			}
		})
	if outcome == nil {
		return nil
	}
	summary := outcome.Summary.Value
	if outcome.Summary.Error == nil {
		row.Status = "done"
		row.Note = fmt.Sprintf("%d finding(s)", len(summary.Findings))
	} else {
		row.Status = "error"
		row.Note = "summarizer failed: " + outcome.Summary.Error.Error()
	}
	_ = r.o.Reviews.SetAgentAt(ctx, v.ID, index, row)
	return r.o.Reviews.SetSummary(ctx, v.ID, summary)
}

func (r *Runtime) runReviewer(ctx context.Context, flag *atomic.Bool, v skillmodel.SkillReview, ws workspaces.Workspace, user identity.User, index uint64, row skillmodel.SkillReviewAgent, provider, dir, method string) []skillmodel.SkillFinding {
	out := findingsPath(r.o.TempDir, v.ID, index)
	_ = os.Remove(out)
	persist := func() { _ = r.o.Reviews.SetAgentAt(context.WithoutCancel(ctx), v.ID, index, row) }
	if flag.Load() || ctx.Err() != nil {
		row.Status = "error"
		persist()
		return nil
	}
	prompt := agentPrompt(v.SkillName, dir, method, v.Instructions, out)
	meta := orderedjson.New()
	meta.Set("source", "skillreview")
	meta.Set("review_id", v.ID)
	meta.Set("agent_index", index)
	metadata, _ := orderedjson.Marshal(meta)
	session, e := r.o.Manager.Create(ctx, ws, user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, CWD: &dir, Meta: metadata}, nil)
	if e != nil {
		row.Status = "error"
		row.Note = "could not start: " + e.Error()
		persist()
		return nil
	}
	sid := session.ID
	row.Status = "running"
	row.SessionID = &sid
	row.Note = ""
	persist()
	if flag.Load() || ctx.Err() != nil {
		_, _ = r.o.Manager.Archive(context.WithoutCancel(ctx), sid)
		return nil
	}
	_ = r.o.Manager.SubmitPrompt(ctx, sid, prompt)
	deadline := time.Now().Add(AgentTimeout)
	waiting := false
	var tail *transcript.ClaudeTail
	if provider == "claude" && session.ProviderSessionID != nil {
		roots := r.o.Manager.TranscriptRootsIn(r.o.Roots, session)
		dirs := roots.ClaudeDirs()
		if len(dirs) > 0 {
			path := transcript.JoinPath(transcript.JoinPath(dirs[0], transcript.EncodeCWD(dir)), *session.ProviderSessionID+".jsonl")
			tail = transcript.NewClaudeTail(path)
		}
	}
	for {
		if flag.Load() || ctx.Err() != nil {
			_, _ = r.o.Manager.Archive(context.WithoutCancel(ctx), sid)
			row.Status = "error"
			persist()
			return nil
		}
		if fs, ok := readSkillFindings(out); ok {
			row.Status = "done"
			suffix := "s"
			if len(fs) == 1 {
				suffix = ""
			}
			row.Note = fmt.Sprintf("%d finding%s", len(fs), suffix)
			row.Findings = fs
			persist()
			return fs
		}
		if tail != nil {
			if scan := tail.Poll(); scan != nil && scan.LastTurnText != nil {
				if fs, ok := parseSkillFindings(*scan.LastTurnText); ok {
					row.Status = "done"
					row.Note = fmt.Sprintf("%d finding(s)", len(fs))
					row.Findings = fs
					persist()
					return fs
				}
			}
		}
		handle := r.o.Manager.LiveHandle(sid)
		if handle == nil {
			row.Status = "error"
			row.Note = "session is no longer live"
			persist()
			return nil
		}
		if handle.HasExited() {
			if fs, ok := readSkillFindings(out); ok {
				row.Status = "done"
				row.Note = fmt.Sprintf("%d finding(s)", len(fs))
				row.Findings = fs
				persist()
				return fs
			}
			row.Status = "error"
			row.Note = "session exited before writing findings"
			persist()
			return nil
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
			return nil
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
