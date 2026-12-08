package agentrun

import (
	"context"
	"fmt"
	"os"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"path/filepath"
	"time"
)

const reminderNudge = "You have not done the task — you only restated the instructions. Read the referenced context files, DO the actual work now, and write your handoff summary to the required file. Do not repeat or restate these instructions."
const handoffNudge = "Write your handoff file now — the step cannot finish until it exists."

func (s *Service) runTurn(ctx context.Context, row sessionmodel.Session, cwd string, req TurnRequest, opts TurnOptions) (string, error) {
	if err := s.turnCurrent(ctx, opts); err != nil {
		return "", err
	}
	path := s.claudePath(row, cwd)
	var ct *transcript.ClaudeTail
	var before *transcript.ClaudeScan
	if path != nil {
		ct = transcript.NewClaudeTail(*path)
		before = Blocking(ct.Poll)
	}
	baseline, userBaseline := uint64(0), uint64(0)
	if before != nil {
		baseline = before.CompletedTurns
		userBaseline = before.UserTurns
	}
	codexBaseline := uint64(0)
	if row.Provider == "codex" {
		codexBaseline = readCodexOrdinal(s.turnArtifact(ctx, row.ID, opts))
	}
	phase := func(p Phase) {
		if opts.OnPhase != nil {
			opts.OnPhase(p)
		}
	}
	phase(Phase{Kind: PhaseBooting})
	if !s.submitTurnPrompt(ctx, row.ID, req.Prompt, opts) {
		if err := s.turnCurrent(ctx, opts); err != nil {
			return "", err
		}
		return "", upstream("agent TUI never drew — retrying")
	}
	if err := s.recordTurnUserMessage(ctx, row.ID, req.Prompt, opts); err != nil {
		return "", err
	}
	if ct != nil {
		deadline := time.Now().Add(SubmitConfirmFor(s.manager.LiveCount()))
		next := time.Now().Add(8 * time.Second)
		attempts := 1
		entered := false
		needle := ConfirmNeedle(req.Prompt)
		for {
			if e := ctx.Err(); e != nil {
				return "", e
			}
			if err := s.turnCurrent(ctx, opts); err != nil {
				return "", err
			}
			if scan := Blocking(ct.Poll); scan != nil {
				if scan.APIError != nil {
					return "", upstream("agent error: " + *scan.APIError)
				}
				if scan.UserTurns > userBaseline && userTextHas(scan.LastUserText, needle) {
					baseline = scan.CompletedBeforeLastUser
					entered = true
					break
				}
			}
			h := s.turnHandle(ctx, row.ID, opts)
			if h == nil {
				return "", upstream("agent session vanished")
			}
			if h.HasExited() {
				return "", upstream("agent session exited before accepting the prompt")
			}
			if !time.Now().Before(deadline) {
				break
			}
			if !time.Now().Before(next) && attempts < 4 {
				_ = s.submitTurnPrompt(ctx, row.ID, req.Prompt, opts)
				attempts++
				next = time.Now().Add(8 * time.Second)
			}
			if e := waitTurn(ctx, turnPoll); e != nil {
				return "", e
			}
		}
		if !entered {
			return "", upstream("agent never accepted the prompt (stuck on a startup screen?)")
		}
	}
	if err := s.turnCurrent(ctx, opts); err != nil {
		return "", err
	}
	phase(Phase{Kind: PhasePromptAccepted})
	if opts.Oracle || opts.DoneFileValidator != nil {
		return s.oracleWatch(ctx, row, cwd, req.StuckAfter, opts, baseline, codexBaseline, ct, path)
	}
	return s.legacyWatch(ctx, row, req.StuckAfter, opts, baseline, ct)
}
func (s *Service) legacyWatch(ctx context.Context, row sessionmodel.Session, stuck time.Duration, opts TurnOptions, baseline uint64, ct *transcript.ClaudeTail) (string, error) {
	progress := time.Now()
	var artifact *string
	lookup := time.Time{}
	var stamp *time.Time
	nudges := 0
	for {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if err := s.turnCurrent(ctx, opts); err != nil {
			return "", err
		}
		if text, _ := validDoneFile(opts); text != nil {
			if err := s.turnCurrent(ctx, opts); err != nil {
				return "", err
			}
			return *text, nil
		}
		if ct != nil {
			if scan := Blocking(ct.Poll); scan != nil {
				if scan.APIError != nil {
					return "", upstream("agent error: " + *scan.APIError)
				}
				if scan.CompletedTurns > baseline {
					reply := ""
					if scan.LastTurnText != nil {
						reply = *scan.LastTurnText
					}
					if IsInjectedReminderEcho(reply) && nudges < 2 {
						nudges++
						baseline = scan.CompletedTurns
						_ = s.submitTurnPrompt(ctx, row.ID, reminderNudge, opts)
					} else {
						if err := s.turnCurrent(ctx, opts); err != nil {
							return "", err
						}
						return reply, nil
					}
				}
			}
		}
		h := s.turnHandle(ctx, row.ID, opts)
		if h == nil {
			return "", upstream("agent session vanished")
		}
		if h.HasExited() {
			return "", upstream("agent session exited before replying")
		}
		if artifact == nil && !time.Now().Before(lookup) {
			artifact = s.turnArtifact(ctx, row.ID, opts)
			lookup = time.Now().Add(5 * time.Second)
		}
		if artifact != nil {
			if info, e := os.Stat(*artifact); e == nil {
				t := info.ModTime()
				if !sameTime(stamp, &t) {
					stamp = &t
					progress = time.Now()
				}
			}
		} else if time.Since(h.LastOutputAt()) < 2*turnPoll {
			progress = time.Now()
		}
		if time.Since(progress) >= stuck {
			if s.turnTreeActive(ctx, row.ID, opts) {
				progress = time.Now()
			} else {
				return "", upstream(fmt.Sprintf("step made no progress for %dm (agent looks stuck)", int64(stuck/time.Minute)))
			}
		}
		if e := waitTurn(ctx, turnPoll); e != nil {
			return "", e
		}
	}
}
func (s *Service) oracleWatch(ctx context.Context, row sessionmodel.Session, cwd string, stuck time.Duration, opts TurnOptions, baseline, codexBaseline uint64, ct *transcript.ClaudeTail, main *string) (string, error) {
	var clock OracleClock
	var xt *transcript.CodexTail
	var artifact *string
	var sub, tasks *string
	if main != nil && row.ProviderSessionID != nil {
		v := filepath.Join(filepath.Dir(*main), *row.ProviderSessionID, "subagents")
		sub = &v
	}
	if row.Provider == "codex" {
		artifact = s.turnArtifact(ctx, row.ID, opts)
	}
	lookup := time.Now().Add(5 * time.Second)
	tasksLookup := time.Time{}
	lastProgress := time.Now()
	var progressStamp *time.Time
	var lastPhase *Phase
	nudges := 0
	for {
		if e := ctx.Err(); e != nil {
			return "", e
		}
		if err := s.turnCurrent(ctx, opts); err != nil {
			return "", err
		}
		handoff, mtime := validDoneFile(opts)
		if row.Provider != "claude" && artifact == nil && !time.Now().Before(lookup) {
			artifact = s.turnArtifact(ctx, row.ID, opts)
			lookup = time.Now().Add(5 * time.Second)
		}
		if tasks == nil && row.ProviderSessionID != nil && !time.Now().Before(tasksLookup) {
			tasks = claudeTasksDir(cwd, *row.ProviderSessionID)
			tasksLookup = time.Now().Add(5 * time.Second)
		}
		if row.Provider == "codex" && artifact != nil && (xt == nil || xt.Path() != *artifact || xt.AfterOrdinal() != codexBaseline) {
			xt = transcript.NewCodexTail(*artifact, codexBaseline)
		}
		var c *transcript.ClaudeScan
		var x *transcript.CodexScan
		if ct != nil {
			c = Blocking(ct.Poll)
		}
		if xt != nil {
			x = Blocking(xt.Poll)
		}
		childMoved := Blocking(func() *time.Time { return newestArtifact(sub, ".jsonl") })
		v := Verdict(row.Provider, c, x, handoff, &clock, time.Now(), OracleOptions{BaselineTurns: baseline, BaselineOrdinal: codexBaseline, HandoffMTime: mtime, SubagentMovedAt: childMoved})
		if opts.DoneFile == nil && v.Kind == VerdictWorking && v.Phase.Kind == PhaseHandoffMissingGrace {
			reply := ""
			if c != nil && c.LastTurnText != nil {
				reply = *c.LastTurnText
			} else if x != nil && x.LastAgentMessage != nil {
				reply = *x.LastAgentMessage
			}
			v = complete(reply, IdleTurnNoHandoff)
		}
		v = gateValidatedResult(v, requiresValidatedResult(opts), handoff != nil)
		switch v.Kind {
		case VerdictComplete:
			if v.Via == IdleTurnNoHandoff && IsInjectedReminderEcho(v.Text) && nudges < 2 {
				nudges++
				if c != nil {
					baseline = c.CompletedTurns
				}
				clock.EndTurnSince = nil
				_ = s.submitTurnPrompt(ctx, row.ID, reminderNudge, opts)
				if e := waitTurn(ctx, turnPoll); e != nil {
					return "", e
				}
				continue
			}
			if err := s.turnCurrent(ctx, opts); err != nil {
				return "", err
			}
			if opts.OnComplete != nil {
				opts.OnComplete(v.Via)
			}
			return v.Text, nil
		case VerdictFailed:
			if v.Error == "codex turn aborted" {
				return "", upstream(v.Error)
			}
			return "", upstream("agent error: " + v.Error)
		case VerdictWorking:
			if lastPhase == nil || phaseKey(*lastPhase) != phaseKey(v.Phase) {
				p := v.Phase
				lastPhase = &p
				if opts.OnPhase != nil {
					opts.OnPhase(p)
				}
			}
			if v.Phase.Kind == PhaseHandoffMissingGrace && !clock.Nudged && HandoffMissingGrace-v.Phase.Left >= NudgeAfter {
				clock.Nudged = true
				_ = s.submitTurnPrompt(ctx, row.ID, handoffNudge, opts)
			}
			h := s.turnHandle(ctx, row.ID, opts)
			if h == nil {
				return "", upstream("agent session vanished")
			}
			if h.HasExited() {
				return "", upstream("agent session exited before replying")
			}
			mainArtifact := main
			if mainArtifact == nil {
				mainArtifact = artifact
			}
			var stamp *time.Time
			if mainArtifact != nil {
				stamp = Blocking(func() *time.Time { return ProgressStamp(*mainArtifact, sub, tasks) })
			}
			if stamp != nil {
				if !sameTime(progressStamp, stamp) {
					progressStamp = stamp
					lastProgress = time.Now()
				}
			} else if time.Since(h.LastOutputAt()) < 2*turnPoll {
				lastProgress = time.Now()
			}
			pending := 0
			if c != nil {
				pending = len(c.Pending)
			}
			if StallTripFires(v.Phase, pending, time.Since(lastProgress), stuck) {
				if s.turnTreeActive(ctx, row.ID, opts) {
					lastProgress = time.Now()
				} else {
					return "", upstream(fmt.Sprintf("step made no progress for %dm (agent looks stuck; %d tasks pending)", int64(stuck/time.Minute), pending))
				}
			}
		}
		if e := waitTurn(ctx, turnPoll); e != nil {
			return "", e
		}
	}
}
func phaseKey(p Phase) [3]any {
	switch p.Kind {
	case PhaseSubagents:
		return [3]any{p.Kind, p.Running, p.Done}
	case PhaseHandoffWrittenWaiting, PhaseBashLinger:
		return [3]any{p.Kind, p.Pending, 0}
	default:
		return [3]any{p.Kind, 0, 0}
	}
}

func gateValidatedResult(v TurnVerdict, required, present bool) TurnVerdict {
	if required && !present && v.Kind == VerdictComplete {
		return failed("agent ended its turn without a valid final result after the handoff grace period")
	}
	return v
}
