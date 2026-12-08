package automation

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/httpjson"
	"strings"
)

func (h *goalHTTP) handle(w http.ResponseWriter, r *http.Request, a auth.Context, rt goalRoute, m map[string]json.RawMessage, summary bool, idx uint32, agent uint) error {
	ctx, release, e := h.o.Service.admit(r.Context())
	if e != nil {
		return e
	}
	defer release()
	r = r.WithContext(ctx)
	service, repo := h.o.Service, h.o.Service.repo()
	write := func(v any) { scheduledJSON(w, r, 200, v) }
	role := func(ws string, level auth.Role) error { return h.o.Policy.Workspace(ctx, a, ws, level) }
	if rt.kind == "define" {
		return h.define(w, r.WithContext(ctx), a, rt.ws, m)
	}
	if rt.kind == "collection" {
		if r.Method != "POST" {
			if e = role(rt.ws, auth.Viewer); e != nil {
				return e
			}
			rows, e := repo.ListByWorkspace(ctx, rt.ws)
			if e == nil {
				write(rows)
			}
			return e
		}
		if e = role(rt.ws, auth.Editor); e != nil {
			return e
		}
		var definition GoalLoopDefinition
		var config GoalLoopConfig
		var limits GoalLoopLimits
		if e = json.Unmarshal(m["definition"], &definition); e != nil {
			return e
		}
		if e = json.Unmarshal(m["config"], &config); e != nil {
			return e
		}
		if e = json.Unmarshal(m["limits"], &limits); e != nil {
			return e
		}
		if e = validateGoalSettings(config, limits); e != nil {
			return e
		}
		if e = validateGoalDefinition(&definition, config); e != nil {
			return e
		}
		row, e := repo.Create(ctx, NewGoalLoop{WorkspaceID: rt.ws, Name: scheduledString(m, "name", ""), RepoPath: scheduledString(m, "repo_path", ""), Definition: definition, Limits: limits, Config: config, CreatedBy: a.EffectiveUser.ID})
		if e != nil {
			return e
		}
		if scheduledBool(m, "autostart", false) {
			if e = h.budget(ctx, rt.ws); e != nil {
				return e
			}
			if e = service.Start(ctx, row.ID); e != nil {
				return e
			}
			row, e = repo.Get(ctx, row.ID)
			if e != nil {
				return e
			}
		}
		write(row)
		return nil
	}
	human := rt.kind == "verify" || rt.kind == "answer"
	if human {
		if e = requireGoalHumanCredential(a.ManagedSessionID, a.MCPOnly); e != nil {
			return e
		}
	}
	mutating := r.Method != "GET" && r.Method != "HEAD"
	if mutating {
		operation, e := service.registry().Operation(ctx, rt.id)
		if e != nil {
			return e
		}
		defer operation()
	}
	if human {
		if e = service.registry().RequireIdle(rt.id); e != nil {
			return e
		}
	}
	loop, e := repo.Get(ctx, rt.id)
	if e != nil {
		return e
	}
	level := auth.Viewer
	if mutating {
		level = auth.Editor
	}
	if e = role(loop.WorkspaceID, level); e != nil {
		return e
	}
	switch rt.kind {
	case "loop":
		switch r.Method {
		case "GET", "HEAD":
			var detail GoalLoopDetail
			if summary {
				detail, e = repo.GetDetailSummary(ctx, loop.ID)
			} else {
				detail, e = repo.GetDetail(ctx, loop.ID)
			}
			if e == nil {
				write(detail)
			}
			return e
		case "PATCH":
			return h.patch(w, r, a, loop, m)
		case "DELETE":
			_ = service.stopLocked(ctx, loop.ID)
			if e = repo.Delete(ctx, loop.ID); e == nil {
				w.WriteHeader(204)
			}
			return e
		}
	case "iteration":
		it, e := repo.GetIteration(ctx, loop.ID, idx)
		if e == nil {
			write(it)
		}
		return e
	case "start", "resume":
		if rt.kind == "start" && loop.Status != GoalDraft {
			return invalidTask("only a draft loop can be started; use resume to continue an existing loop")
		}
		if rt.kind == "resume" && loop.Status != GoalPaused && loop.Status != GoalBlocked && loop.Status != GoalExhausted {
			return invalidTask("only paused, blocked, or exhausted loops can be resumed")
		}
		if loop.Summary != nil && strings.Contains(*loop.Summary, "Work is ready for human verification") {
			for _, criterion := range loop.Definition.AcceptanceCriteria {
				if criterion.VerifyKind == "human" && loop.Ledger.Verification(criterion) == nil {
					return invalidTask("verify the pending human criteria before resuming")
				}
			}
		}
		for _, question := range loop.Ledger.Questions {
			if question.Answer == nil {
				return invalidTask("answer the pending loop questions before resuming")
			}
		}
		if e = h.budget(ctx, loop.WorkspaceID); e != nil {
			return e
		}
		e = service.startLocked(ctx, loop.ID)
	case "pause":
		if loop.Status != GoalRunning {
			return invalidTask("loop is not running")
		}
		e = service.pauseLocked(ctx, loop.ID)
	case "stop":
		e = service.stopLocked(ctx, loop.ID)
	case "retry":
		if e = service.retryLocked(ctx, loop.ID, idx, agent); e == nil {
			w.WriteHeader(202)
		}
		return e
	case "verify":
		if loop.Status != GoalPaused && loop.Status != GoalBlocked && loop.Status != GoalExhausted {
			return invalidTask("human verification is available while paused, blocked or exhausted")
		}
		evidence := strings.TrimSpace(scheduledString(m, "evidence", ""))
		if evidence == "" {
			return invalidTask("record the evidence you verified")
		}
		var criterion *AcceptanceCriterion
		for i := range loop.Definition.AcceptanceCriteria {
			c := &loop.Definition.AcceptanceCriteria[i]
			if c.ID == rt.criterion && c.VerifyKind == "human" {
				criterion = c
				break
			}
		}
		if criterion == nil {
			return core.Error{Kind: core.NotFound, Detail: "human criterion"}
		}
		e = repo.EditLedger(ctx, loop.ID, func(ledger *GoalLoopLedger) error {
			kept := []GoalHumanVerification{}
			for _, v := range ledger.Verifications {
				if v.CriterionID != criterion.ID {
					kept = append(kept, v)
				}
			}
			ledger.Verifications = append(kept, GoalHumanVerification{CriterionID: criterion.ID, CriterionRevision: criterion.Revision(), VerifiedBy: a.EffectiveUser.ID, Evidence: evidence, VerifiedAt: chronotime.Now()})
			return nil
		})
	case "answer":
		answer := strings.TrimSpace(scheduledString(m, "answer", ""))
		if loop.Status != GoalBlocked || answer == "" {
			return invalidTask("provide a nonempty answer while the loop is blocked")
		}
		e = repo.EditLedger(ctx, loop.ID, func(ledger *GoalLoopLedger) error {
			for i := range ledger.Questions {
				q := &ledger.Questions[i]
				if q.ID == rt.question && q.Answer == nil {
					q.Answer = &answer
					user := a.EffectiveUser.ID
					now := chronotime.Now()
					q.AnsweredBy = &user
					q.AnsweredAt = &now
					ledger.RepeatedFailures = 0
					ledger.LastFailureSignature = ""
					return nil
				}
			}
			return core.Error{Kind: core.NotFound, Detail: "pending question"}
		})
	}
	if e != nil {
		return e
	}
	fresh, e := repo.Get(ctx, loop.ID)
	if e == nil {
		write(fresh)
	}
	return e
}
func (h *goalHTTP) patch(w http.ResponseWriter, r *http.Request, a auth.Context, loop GoalLoop, m map[string]json.RawMessage) error {
	ctx := r.Context()
	name := httpjson.StringField(m, "name")
	var limits *GoalLoopLimits
	var config *GoalLoopConfig
	if raw, ok := m["limits"]; ok && string(raw) != "null" {
		limits = &GoalLoopLimits{}
		if e := json.Unmarshal(raw, limits); e != nil {
			return e
		}
	}
	if raw, ok := m["config"]; ok && string(raw) != "null" {
		config = &GoalLoopConfig{}
		if e := json.Unmarshal(raw, config); e != nil {
			return e
		}
	}
	if name != nil && loop.Status.IsTerminal() {
		return invalidTask("cannot rename a finished loop")
	}
	if limits != nil && loop.Status == GoalRunning {
		return invalidTask("pause the loop before changing limits")
	}
	if config != nil {
		if config.Mode != loop.Config.Mode {
			return invalidTask("mode cannot change after creation; create a new goal")
		}
		if loop.Status != GoalDraft {
			return invalidTask("config can only be edited while the loop is a draft")
		}
		candidate, _ := sourceJSON(*config)
		original, _ := sourceJSON(loop.Config)
		if !bytes.Equal(candidate, original) && loop.CreatedBy != a.EffectiveUser.ID {
			if e := h.o.Policy.Workspace(ctx, a, loop.WorkspaceID, auth.Admin); e != nil {
				return core.Error{Kind: core.Forbidden, Detail: "This loop runs as its owner; only the owner or a workspace admin can change its configuration."}
			}
		}
	}
	if limits != nil || config != nil {
		c, l := loop.Config, loop.Limits
		if config != nil {
			c = *config
		}
		if limits != nil {
			l = *limits
		}
		if e := validateGoalSettings(c, l); e != nil {
			return e
		}
	}
	if e := h.o.Service.repo().UpdateSettings(ctx, loop.ID, name, limits, config); e != nil {
		return e
	}
	fresh, e := h.o.Service.repo().Get(ctx, loop.ID)
	if e == nil {
		scheduledJSON(w, r, 200, fresh)
	}
	return e
}
func (h *goalHTTP) define(w http.ResponseWriter, r *http.Request, a auth.Context, ws string, m map[string]json.RawMessage) error {
	ctx := r.Context()
	if e := h.o.Policy.Workspace(ctx, a, ws, auth.Editor); e != nil {
		return e
	}
	if e := h.budget(ctx, ws); e != nil {
		return e
	}
	cfg := DefaultGoalLoopConfig()
	cfg.Definer.Provider = scheduledString(m, "provider", "")
	cfg.Definer.Model = scheduledString(m, "model", "")
	cfg.Mode = scheduledString(m, "mode", "build")
	if e := validateGoalSettings(cfg, DefaultGoalLoopLimits()); e != nil {
		return e
	}
	prompt := cfg.Definer.Prompt + "\n\n## Rough goal\n" + scheduledString(m, "seed", "") + "\n"
	for _, part := range []struct{ key, title string }{{"context", "Existing draft / context"}, {"feedback", "Refine with this feedback"}} {
		if value := httpjson.StringField(m, part.key); value != nil && strings.TrimSpace(*value) != "" {
			prompt += "\n## " + part.title + "\n" + *value + "\n"
		}
	}
	prompt += "\n---\nReply with ONLY a JSON object of this exact shape (no prose, no fence):\n{\"title\": string, \"summary\": string, \"objectives\": [string], \"acceptance_criteria\": [{\"id\": string, \"text\": string, \"verify\": string, \"verify_kind\": \"command\"|\"agent\"|\"human\", \"verify_cmd\": string|null}], \"constraints\": [string], \"out_of_scope\": [string], \"success_signal\": string}\nEvery criterion's \"verify\" MUST be concrete. Prefer verify_kind=\"command\" with a shell verify_cmd that exits 0 when the criterion is met."
	workspace, e := h.o.Service.o.Roles.o.Workspaces.Get(ctx, ws)
	if e != nil {
		return e
	}
	research, e := os.MkdirTemp(h.o.Service.o.Roles.o.TempDir, "otto-goal-research-")
	if e != nil {
		return internal(e.Error())
	}
	defer os.RemoveAll(research)
	cwd := scheduledString(m, "repo_path", "")
	if cfg.Mode == "research" {
		cwd = research
		prompt += "\nThis is research: define questions answered by cited evidence and a findings.md report. Do not require repository modifications, commits or code-review stages."
	}
	text, e := h.o.Service.o.Roles.Define(ctx, workspace, a.EffectiveUser, cfg.Definer, prompt, cwd)
	if e != nil {
		return e
	}
	definition := ParseDefinition(text)
	if definition == nil {
		return internal("could not parse a goal definition from the agent's reply")
	}
	scheduledJSON(w, r, 200, GoalLoopDraft{Definition: *definition, SuggestedLimits: DefaultGoalLoopLimits(), SuggestedConfig: cfg})
	return nil
}

func requireGoalHumanCredential(managed *string, mcpOnly bool) error {
	if managed != nil || mcpOnly {
		return core.Error{Kind: core.Forbidden, Detail: "a person must record goal verification or answer decisions; managed agent credentials cannot approve work"}
	}
	return nil
}
