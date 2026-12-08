package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"otto/internal/assistantrepo"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/personalagents"
	"otto/internal/personalagentsrepo"
	"otto/internal/serdejson"
)

type TaskActions struct {
	tasks    *Tasks
	memories *Memories
}

func NewTaskActions(tasks *Tasks, memories *Memories) (*TaskActions, error) {
	if tasks == nil || memories == nil || tasks.threads != memories.threads {
		return nil, errors.New("assistant task actions: same shared threads and memory required")
	}
	return &TaskActions{tasks: tasks, memories: memories}, nil
}

type DecisionReq struct {
	Reason      *string `json:"reason"`
	Answer      *string `json:"answer"`
	AlwaysAllow bool    `json:"always_allow"`
	Provider    *string `json:"provider"`
}

func valueString(raw json.RawMessage, key string) *string {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	var value string
	if json.Unmarshal(obj[key], &value) != nil {
		return nil
	}
	return &value
}
func nestedRaw(raw json.RawMessage, key string) json.RawMessage {
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return obj[key]
}
func storedApprovalCard(raw json.RawMessage) *ApprovalCard {
	fields, e := serdejson.ParseContent(raw, serdejson.Schema{Name: "ApprovalCard", Fields: []serdejson.Field{{Name: "where", Kind: serdejson.String, Required: true}, {Name: "what", Kind: serdejson.String, Required: true}, {Name: "who_sees", Kind: serdejson.String, Required: true}, {Name: "reason", Kind: serdejson.String, Required: true}, {Name: "tool", Kind: serdejson.String, Nullable: true}, {Name: "destination", Kind: serdejson.String, Nullable: true}, {Name: "category", Kind: serdejson.String, Required: true}, {Name: "always_allow_allowed", Kind: serdejson.Bool, Required: true}}})
	if e != nil {
		return nil
	}
	var card ApprovalCard
	if json.Unmarshal(wire(fields), &card) != nil {
		return nil
	}
	return &card
}
func (a *TaskActions) Act(ctx context.Context, user identity.User, id, action string, req DecisionReq) (assistantrepo.Task, error) {
	owner := user.ID
	s := a.tasks
	release, e := lockTask(ctx, id)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	defer release()
	task, e := s.threads.repo.GetTask(ctx, owner, id)
	if e != nil {
		return assistantrepo.Task{}, e
	}
	needs := needsKind(task)
	to, e := NextTaskState(task.Kind, task.State, needs, action)
	if e != nil {
		return assistantrepo.Task{}, core.Error{Kind: core.Conflict, Detail: e.Error()}
	}
	reason := cloneString(req.Reason)
	if reason != nil {
		*reason = takeChars(*reason, 2000)
	}
	decision := action
	if action == "approve" {
		decision = "approved"
	} else if action == "deny" {
		decision = "denied"
	}
	result := map[string]any{"decision": decision, "reason": reason, "decided_at": chronotime.Now().RFC3339()}
	var followup *string
	kind := ""
	if needs != nil {
		kind = *needs
	}
	switch {
	case (action == "approve" || action == "deny") && kind == "approval":
		approved := action == "approve"
		var grant *string
		if approved && req.AlwaysAllow {
			card := storedApprovalCard(nestedRaw(task.NeedsYou, "approval"))
			if card == nil {
				return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "approval card missing"}
			}
			if !card.AlwaysAllowAllowed {
				return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("\"always allow\" is never offered for %s", card.Category)}
			}
			grant = AlwaysAllowResource(*card)
			if grant == nil {
				return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "always allow needs a tool and a destination"}
			}
		}
		aid := valueString(task.NeedsYou, "mcp_approval_id")
		if aid == nil {
			return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "canonical approval missing"}
		}
		settled, e := s.SettleApproval(ctx, *aid, approved, owner, reason, grant)
		if e != nil {
			return assistantrepo.Task{}, e
		}
		_ = json.Unmarshal(wire(settled), &result)
	case action == "approve" && kind == "question":
		if req.Answer == nil || strings.TrimSpace(*req.Answer) == "" {
			return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "an answer is required"}
		}
		answer := strings.TrimSpace(*req.Answer)
		result["answer"] = answer
		prompt := ""
		if v := valueString(task.NeedsYou, "prompt"); v != nil {
			prompt = *v
		}
		v := "Answer to your question “" + prompt + "”: " + answer
		followup = &v
	case (action == "approve" || action == "deny") && kind == "memory":
		if mid := valueString(task.NeedsYou, "memory_id"); mid != nil {
			if action == "approve" {
				_, _ = a.memories.facts.SetState(ctx, "scratch", *mid, "accepted")
			} else {
				_, _ = a.memories.ForgetOne(ctx, owner, *mid)
			}
		}
	case action == "approve" && kind == "limit":
		provider := cloneString(req.Provider)
		if provider == nil {
			provider = valueString(nestedRaw(task.NeedsYou, "suggestion"), "provider")
		}
		if provider == nil {
			return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: "which provider should it continue on?"}
		}
		if !ValidProvider(*provider) {
			return assistantrepo.Task{}, core.Error{Kind: core.Invalid, Detail: fmt.Sprintf("provider '%s'", *provider)}
		}
		result["provider"] = *provider
		if task.ThreadID != nil {
			if e = s.threads.repo.SetFailoverChoice(ctx, *task.ThreadID, "switch"); e != nil {
				return assistantrepo.Task{}, e
			}
			s.threads.resendLastOn(ctx, owner, *task.ThreadID, *provider)
		}
	case action == "deny" && kind == "limit":
		if task.ThreadID != nil {
			if e = s.threads.repo.SetFailoverChoice(ctx, *task.ThreadID, "stay"); e != nil {
				return assistantrepo.Task{}, e
			}
		}
	case action == "takeover":
		if e = a.stopTaskExecution(ctx, task, true); e != nil {
			return assistantrepo.Task{}, e
		}
	case action == "handback":
		note := ""
		if req.Reason != nil {
			note = strings.TrimSpace(*req.Reason)
		}
		v := "I've handed control back — please continue: " + task.Title
		if note != "" {
			v = "I've handed control back (" + note + ") — please continue: " + task.Title
		}
		followup = &v
	case action == "cancel" || (action == "deny" && kind == "question"):
		if e = a.stopTaskExecution(ctx, task, false); e != nil {
			return assistantrepo.Task{}, e
		}
		if aid := valueString(task.NeedsYou, "mcp_approval_id"); aid != nil {
			canonical, _, e := s.canonicalDecision(ctx, *aid, false, owner, reason)
			if e != nil {
				return assistantrepo.Task{}, e
			}
			result["decision"] = canonical.Status
			result["reason"] = canonical.DecisionNote
		}
	}
	if followup != nil {
		result["followup"] = *followup
		result["followup_pending"] = true
	}
	payload := json.RawMessage("null")
	if to == "needs_you" {
		payload = wire(map[string]any{"kind": "takeover", "prompt": "You have control of: " + task.Title + ". Hand back when you're done."})
	}
	if followup != nil {
		if _, e = s.threads.repo.SetTaskState(ctx, id, to, payload, wire(result)); e != nil {
			return assistantrepo.Task{}, e
		}
		if task.Kind == "delegation" && a.deliverDelegationAnswer(ctx, task.AgentRunID, *followup) {
			result["delegation_answer_sent"] = true
		}
		sent := task.ThreadID == nil
		if task.ThreadID != nil && !IsInFlight(*task.ThreadID) {
			_, err := s.threads.Send(ctx, owner, *task.ThreadID, SendReq{Text: *followup, Origin: stringPointer("app")}, nil)
			if err == nil {
				if execution := ExecutionID(*task.ThreadID); execution != nil {
					if e = s.threads.repo.BindTaskExecution(ctx, id, *execution); e != nil {
						return assistantrepo.Task{}, e
					}
				}
				sent = true
			} else if !threadBusy(err) {
				slog.Warn("assistant follow-up will retry", "task", id, "error", err)
			}
		}
		if sent {
			result["followup_pending"] = false
		}
	}
	updated, e := s.threads.repo.SetTaskState(ctx, id, to, payload, wire(result))
	if e != nil {
		return assistantrepo.Task{}, e
	}
	s.emitTaskOnly(updated)
	if (task.State == "needs_you") != (updated.State == "needs_you") {
		s.emitNeeds(ctx, updated)
	}
	return updated, nil
}
func threadBusy(e error) bool {
	var d core.Error
	return errors.As(e, &d) && d.Kind == core.Conflict && strings.Contains(d.Detail, "still answering")
}
func (a *TaskActions) stopTaskExecution(ctx context.Context, task assistantrepo.Task, takeover bool) error {
	if task.Kind == "delegation" {
		if task.AgentRunID != nil {
			repo := personalagentsrepo.New(a.tasks.threads.o.Store)
			if !personalagents.CancelRun(*task.AgentRunID) {
				run, e := repo.GetRun(ctx, *task.AgentRunID)
				if e != nil {
					return e
				}
				if run.Status == "running" {
					return core.Error{Kind: core.Conflict, Detail: "the delegated run cannot be stopped here; open its session"}
				}
			} else {
				until := time.Now().Add(30 * time.Second)
				for {
					run, e := repo.GetRun(ctx, *task.AgentRunID)
					if e != nil {
						return e
					}
					if run.Status != "running" {
						break
					}
					if !time.Now().Before(until) {
						return core.Error{Kind: core.Conflict, Detail: "the delegated run is still stopping; retry shortly"}
					}
					timer := time.NewTimer(50 * time.Millisecond)
					select {
					case <-ctx.Done():
						timer.Stop()
						return ctx.Err()
					case <-timer.C:
					}
				}
			}
		}
		return nil
	}
	if task.Kind != "task" {
		return nil
	}
	if !takeover && task.State == "queued" && task.ThreadExecutionID == nil {
		return nil
	}
	if task.ThreadID != nil && task.ThreadExecutionID != nil {
		if takeover && !sameString(ExecutionID(*task.ThreadID), task.ThreadExecutionID) {
			return core.Error{Kind: core.Conflict, Detail: "this task no longer owns a running turn"}
		}
		return StopExecution(ctx, *task.ThreadID, *task.ThreadExecutionID)
	}
	if takeover || (task.ThreadID != nil && IsInFlight(*task.ThreadID)) {
		return core.Error{Kind: core.Conflict, Detail: "this task has no owned execution to stop"}
	}
	return nil
}
func (a *TaskActions) deliverDelegationAnswer(ctx context.Context, runID *string, text string) bool {
	if runID == nil {
		return false
	}
	run, e := personalagentsrepo.New(a.tasks.threads.o.Store).GetRun(ctx, *runID)
	if e != nil || run.Status != "running" || run.SessionID == nil {
		return false
	}
	return a.tasks.threads.o.Manager.SubmitText(ctx, *run.SessionID, text) == nil
}
