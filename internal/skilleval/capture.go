package skilleval

import (
	"context"
	"os"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/sessionmanager"
	"otto/internal/sessionmodel"
	"otto/internal/skillevalcore"
	"otto/internal/skillmodel"
	"otto/internal/skillrepo"
	"otto/internal/transcript"
	"otto/internal/workspaces"
	"sync/atomic"
	"time"
)

const outputPoll = time.Second
const waitingIdle = 120 * time.Second
const implementationTimeout = 7200 * time.Second
const validationTimeout = 3600 * time.Second
const improverTimeout = 3600 * time.Second

type liveSlot struct {
	Repo     *skillrepo.EvalsRepo
	IterID   string
	Index    uint64
	Agent    *skillmodel.EvalValidationState
	Worktree *string
}

func (s *liveSlot) set(ctx context.Context, status string, sid *string, note string) {
	if s.Repo == nil {
		return
	}
	if s.Agent != nil {
		s.Agent.Status = status
		if sid != nil {
			s.Agent.SessionID = sid
		}
		runes := []rune(note)
		if len(runes) > 160 {
			runes = runes[:160]
		}
		s.Agent.Note = string(runes)
		_ = s.Repo.SetIterAgentAt(context.WithoutCancel(ctx), s.IterID, s.Index, *s.Agent)
	} else if s.Worktree != nil {
		_ = s.Repo.SetIterImpl(context.WithoutCancel(ctx), s.IterID, sid, note, s.Worktree)
	}
}

type captureDriver struct {
	Manager *sessionmanager.Manager
	Roots   transcript.RootsEnv
}

func (d captureDriver) run(ctx context.Context, ws workspaces.Workspace, user identity.User, provider, cwd, prompt, out string, timeout time.Duration, findings bool, flag *atomic.Bool, slot liveSlot) skillevalcore.AgentOutcome {
	_ = os.Remove(out)
	cancelled := func() bool { return flag.Load() || ctx.Err() != nil }
	if cancelled() {
		return skillevalcore.AgentOutcome{Errored: true}
	}
	meta := orderedjson.New()
	meta.Set("source", "skilleval")
	raw, _ := orderedjson.Marshal(meta)
	s, e := d.Manager.Create(ctx, ws, user.ID, sessionmanager.CreateRequest{Kind: sessionmodel.Agent, Provider: &provider, CWD: &cwd, Meta: raw}, nil)
	if e != nil {
		slot.set(ctx, "error", nil, "could not start: "+e.Error())
		return skillevalcore.AgentOutcome{Errored: true}
	}
	sid := s.ID
	slot.set(ctx, "running", &sid, "")
	failed := func() skillevalcore.AgentOutcome { return skillevalcore.AgentOutcome{SessionID: &sid, Errored: true} }
	success := func(text string) skillevalcore.AgentOutcome {
		return skillevalcore.AgentOutcome{SessionID: &sid, Text: text}
	}
	archive := func() { _, _ = d.Manager.Archive(context.WithoutCancel(ctx), sid) }
	if cancelled() {
		archive()
		return failed()
	}
	_ = d.Manager.SubmitPrompt(ctx, sid, prompt)
	deadline := time.Now().Add(timeout)
	waiting := false
	var lastTurn *string
	var tail *transcript.ClaudeTail
	if provider == "claude" && s.ProviderSessionID != nil {
		dirs := d.Manager.TranscriptRootsIn(d.Roots, s).ClaudeDirs()
		if len(dirs) > 0 {
			tail = transcript.NewClaudeTail(transcript.JoinPath(dirs[0], transcript.EncodeCWD(cwd), *s.ProviderSessionID+".jsonl"))
		}
	}
	for {
		if cancelled() {
			archive()
			return failed()
		}
		if text, ok := skillevalcore.ReadCaptureOutput(out, findings); ok {
			return success(text)
		}
		if tail != nil {
			if scan := tail.Poll(); scan != nil && scan.LastTurnText != nil {
				text := *scan.LastTurnText
				if findings && skillevalcore.CaptureOutputReady(text, true) {
					return success(text)
				}
				lastTurn = &text
			}
		}
		handle := d.Manager.LiveHandle(sid)
		if handle == nil {
			slot.set(ctx, "error", &sid, "session is no longer live")
			return failed()
		}
		if handle.HasExited() {
			if text, ok := skillevalcore.ReadCaptureOutput(out, findings); ok {
				return success(text)
			}
			if lastTurn != nil {
				return success(*lastTurn)
			}
			slot.set(ctx, "error", &sid, "session exited before writing output")
			return failed()
		}
		idle := time.Since(handle.LastOutputAt())
		if idle >= waitingIdle && !waiting {
			waiting = true
			slot.set(ctx, "waiting", &sid, "looks blocked on input — Open it to respond")
		} else if idle < waitingIdle && waiting {
			waiting = false
			slot.set(ctx, "running", &sid, "")
		}
		if !time.Now().Before(deadline) {
			archive()
			slot.set(ctx, "error", &sid, "timed out (grace period elapsed)")
			return failed()
		}
		timer := time.NewTimer(outputPoll)
		select {
		case <-timer.C:
		case <-ctx.Done():
		}
		timer.Stop()
	}
}
