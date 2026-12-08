package agentrun

import (
	"context"
	"fmt"
	"os"
	"otto/internal/transcript"
	"strings"
	"time"
)

const HoldLingerCap = 15 * time.Minute
const noteMinInterval = 5 * time.Second

type WatchStatus string

const (
	WatchWaiting WatchStatus = "waiting"
	WatchResumed WatchStatus = "resumed"
)

type LensFile struct{ Slug, Path string }
type WatchGuard struct {
	PendingAware bool
	ResultOK     func(string) bool
	LensFiles    []LensFile
}
type WatchRequest struct {
	SessionID, Provider, CWD, OutPath string
	ProviderSessionID                 *string
	Timeout, WaitingIdle, StuckIdle   time.Duration
	// TimeoutSeconds preserves source std::time::Duration u64 seconds when set;
	// nil retains the established Duration API and deadline behavior.
	TimeoutSeconds *uint64
	TranscriptOK   func(string) bool
	Guard          WatchGuard
	OnStatus       func(WatchStatus)
	OnNote         func(string)
}
type GuardDecision uint8

const (
	GuardAdopt GuardDecision = iota
	GuardHold
	GuardAdoptAfterCap
)

func GuardDecisionFor(outExists bool, scan *transcript.ClaudeScan, heldSince *time.Time, now time.Time) GuardDecision {
	if !outExists || scan == nil || len(scan.Pending) == 0 {
		return GuardAdopt
	}
	if heldSince != nil && elapsed(now, *heldSince) >= HoldLingerCap {
		return GuardAdoptAfterCap
	}
	return GuardHold
}
func LensProgressNote(done []string, total, running int) string {
	note := fmt.Sprintf("lenses %d/%d done", len(done), total)
	if len(done) > 0 {
		ticks := make([]string, len(done))
		for i, lens := range done {
			ticks[i] = lens + " ✓"
		}
		note += " · " + strings.Join(ticks, " ")
	}
	return note + fmt.Sprintf(" · %d sub-agents running", running)
}
func goodOutcome(text, sid string) RunOutcome { return RunOutcome{Raw: &text, SessionID: &sid} }
func failedOutcome(sid string, reason FailReason) RunOutcome {
	return RunOutcome{SessionID: &sid, Reason: reason}
}
func endedOutcome(path string, valid func(string) bool, sid string, reason FailReason) RunOutcome {
	if text, ok := TakeResultFile(path, valid); ok {
		return goodOutcome(text, sid)
	}
	return failedOutcome(sid, reason)
}

// WatchForResult observes a genuinely managed already-prompted session. Caller
// validators/reporters own their domain format, never process lifecycle truth.
func (s *Service) WatchForResult(ctx context.Context, req WatchRequest) RunOutcome {
	hold := s.manager.HoldForTurn(req.SessionID)
	defer hold.Close()
	start := time.Now()
	deadline := start.Add(req.Timeout)
	var wideDeadline *secondsDeadline
	if req.TimeoutSeconds != nil {
		wideDeadline = newSecondsDeadline(start, *req.TimeoutSeconds)
	}
	guarded := req.Guard.PendingAware && req.Provider == "claude"
	var tail *transcript.ClaudeTail
	if req.Provider == "claude" && (guarded || req.TranscriptOK != nil) && req.ProviderSessionID != nil {
		if row, e := s.manager.Get(ctx, req.SessionID); e == nil {
			row.ProviderSessionID = req.ProviderSessionID
			if path := s.claudePath(row, req.CWD); path != nil {
				tail = transcript.NewClaudeTail(*path)
			}
		}
	}
	valid := req.Guard.ResultOK
	if valid == nil {
		valid = req.TranscriptOK
	}
	waiting := false
	var heldSince *time.Time
	lastNote := ""
	lastNoteAt := time.Time{}
	for {
		if ctx.Err() != nil {
			return failedOutcome(req.SessionID, Stopped)
		}
		var scan *transcript.ClaudeScan
		if guarded && tail != nil {
			scan = Blocking(tail.Poll)
		}
		outExists := false
		if guarded {
			if bytes, e := os.ReadFile(req.OutPath); e == nil && validUTF8(bytes) {
				outExists = ResultTextValid(string(bytes), valid)
			}
		}
		pending := 0
		if scan != nil {
			pending = len(scan.Pending)
		}
		if outExists && pending > 0 && heldSince == nil {
			t := time.Now()
			if info, e := os.Stat(req.OutPath); e == nil {
				t = info.ModTime()
			}
			heldSince = &t
		}
		decision := GuardDecisionFor(outExists, scan, heldSince, time.Now())
		if decision != GuardHold {
			if text, ok := TakeResultFile(req.OutPath, valid); ok {
				if decision == GuardAdoptAfterCap && req.OnNote != nil {
					req.OnNote(fmt.Sprintf("⚠ merged after %dm with %d sub-agents still pending", int64(HoldLingerCap/time.Minute), pending))
				}
				return goodOutcome(text, req.SessionID)
			}
		}
		if req.Provider == "claude" && decision != GuardHold && req.ProviderSessionID != nil && req.TranscriptOK != nil {
			settled := scan == nil || scan.TailIsAssistantEndTurn && len(scan.Pending) == 0
			if settled && tail != nil {
				if current := Blocking(tail.Poll); current != nil && current.LastTurnText != nil && req.TranscriptOK(*current.LastTurnText) {
					return goodOutcome(*current.LastTurnText, req.SessionID)
				}
			}
		}
		note := ""
		if decision == GuardHold {
			note = fmt.Sprintf("findings written — %d sub-agents still running", pending)
		} else if len(req.Guard.LensFiles) > 0 {
			done := []string{}
			for _, lens := range req.Guard.LensFiles {
				if _, e := os.Stat(lens.Path); e == nil {
					done = append(done, lens.Slug)
				}
			}
			note = LensProgressNote(done, len(req.Guard.LensFiles), pending)
		}
		if note != "" && note != lastNote && (lastNoteAt.IsZero() || time.Since(lastNoteAt) >= noteMinInterval) {
			if req.OnNote != nil {
				req.OnNote(note)
			}
			lastNote = note
			lastNoteAt = time.Now()
		}
		h := s.manager.LiveHandle(req.SessionID)
		if h == nil {
			return endedOutcome(req.OutPath, valid, req.SessionID, SessionGone)
		}
		if h.HasExited() {
			return endedOutcome(req.OutPath, valid, req.SessionID, Exited)
		}
		idle := time.Since(h.LastOutputAt())
		quiet := idle
		if guarded {
			if artifact := s.manager.ActivityArtifact(ctx, req.SessionID); artifact != nil {
				var sub *string
				if req.ProviderSessionID != nil {
					d := artifactSubdir(*artifact, *req.ProviderSessionID)
					sub = &d
				}
				if stamp := ProgressStamp(*artifact, sub, nil); stamp != nil {
					quiet = time.Since(*stamp)
					if quiet < 0 {
						quiet = 0
					}
				}
			}
		}
		if StuckFires(quiet, req.StuckIdle, outExists) {
			return failedOutcome(req.SessionID, Stuck)
		}
		if idle >= req.WaitingIdle && !waiting {
			waiting = true
			if req.OnStatus != nil {
				req.OnStatus(WatchWaiting)
			}
		} else if idle < req.WaitingIdle && waiting {
			waiting = false
			if req.OnStatus != nil {
				req.OnStatus(WatchResumed)
			}
		}
		deadlineReached := false
		if wideDeadline != nil {
			deadlineReached = wideDeadline.expired(time.Now())
		} else {
			deadlineReached = !time.Now().Before(deadline)
		}
		if deadlineReached && DeadlineFires(quiet, req.WaitingIdle, outExists) {
			return failedOutcome(req.SessionID, Timeout)
		}
		if waitTurn(ctx, turnPoll) != nil {
			return failedOutcome(req.SessionID, Stopped)
		}
	}
}
