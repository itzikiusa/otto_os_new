package skillreview

import (
	"context"
	"fmt"
	"otto/internal/auth"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/skillmodel"
	"otto/internal/transcript"
	"strconv"
)

func (r *Runtime) claimRetry(id, slot string) (*attempt, error) {
	key := id + ":retry:" + slot
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.leases[key] != nil {
		return nil, core.Error{Kind: core.Conflict, Detail: "this agent retry is already running"}
	}
	ctx, cancel := context.WithCancel(r.ctx)
	a := &attempt{ctx: ctx, cancel: cancel, done: make(chan struct{}), key: key}
	r.leases[key] = a
	if r.attempts[id] == nil {
		r.attempts[id] = map[*attempt]bool{}
	}
	r.attempts[id][a] = true
	r.tasks.Add(1)
	return a, nil
}
func (r *Runtime) Retry(parent context.Context, user identity.User, id string, index uint64) (skillmodel.SkillReview, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillReview{}, e
	}
	defer release()
	v, e := r.o.Reviews.Get(ctx, id)
	if e != nil {
		return v, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return v, e
	}
	if index >= uint64(len(v.Agents)) {
		return v, core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("agent #%d", index)}
	}
	agent := v.Agents[index]
	if agent.Name == "summarizer" {
		return v, core.Error{Kind: core.Invalid, Detail: "cannot retry the summarizer"}
	}
	a, e := r.claimRetry(id, strconv.FormatUint(index, 10))
	if e != nil {
		return v, e
	}
	handedOff := false
	defer func() {
		if !handedOff {
			r.retire(id, a)
		}
	}()
	current, e := r.o.Reviews.Get(ctx, id)
	if e != nil {
		return v, e
	}
	if current.Status == "running" || current.Status == "cancelled" {
		return v, core.Error{Kind: core.Conflict, Detail: "retry requires a finished, non-cancelled review"}
	}
	ws, e := r.o.Workspaces.Get(ctx, v.WorkspaceID)
	if e != nil {
		return v, e
	}
	base := skillmodel.SkillReviewAgent{Name: agent.Provider, Provider: agent.Provider, Status: "pending", Findings: []skillmodel.SkillFinding{}}
	ok, e := r.o.Reviews.ClaimRetry(ctx, id, index, base)
	if e != nil {
		return v, e
	}
	if !ok {
		return v, core.Error{Kind: core.Conflict, Detail: "review changed or a retry/fixer is already running"}
	}
	r.emit(v.WorkspaceID, id, "running")
	handedOff = true
	go func() {
		defer r.retire(id, a)
		settle := context.WithoutCancel(a.ctx)
		stage, e := r.packages().Stage(v.SkillName, v.SkillSource)
		if e != nil {
			base.Status = "error"
			base.Note = e.Error()
			_ = r.o.Reviews.SetAgentAt(settle, id, index, base)
			detail := e.Error()
			_ = r.o.Reviews.SetStatus(settle, id, "error", &detail)
			r.emit(v.WorkspaceID, id, "error")
			return
		}
		defer stage.Close()
		_ = r.o.Trust.Ensure(agent.Provider, stage.Path)
		r.runReviewer(a.ctx, &a.flag, v, ws, user, index, base, agent.Provider, stage.Path, reviewerMethod())
		if e = r.refreshAfterRetry(settle, id); e != nil {
			detail := e.Error()
			_ = r.o.Reviews.SetStatus(settle, id, "error", &detail)
		}
		if after, e := r.o.Reviews.Get(settle, id); e == nil {
			r.emit(v.WorkspaceID, id, after.Status)
		}
	}()
	return r.o.Reviews.Get(ctx, id)
}
func (r *Runtime) refreshAfterRetry(ctx context.Context, id string) error {
	v, e := r.o.Reviews.Get(ctx, id)
	if e != nil {
		return e
	}
	if v.Status == "cancelled" {
		return nil
	}
	if v.StaticReport == nil {
		return core.Error{Kind: core.Internal, Detail: "review has no static report to rebuild its summary"}
	}
	findings := []skillmodel.SkillFinding{}
	for _, a := range v.Agents {
		if a.Name != "summarizer" {
			findings = append(findings, a.Findings...)
		}
	}
	if e = r.o.Reviews.SetSummary(ctx, id, mergeSummary(*v.StaticReport, findings)); e != nil {
		return e
	}
	return r.o.Reviews.SetStatus(ctx, id, "done", nil)
}
func (r *Runtime) Apply(parent context.Context, user identity.User, id string, q skillmodel.ApplySkillFixReq) (skillmodel.SkillReview, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return skillmodel.SkillReview{}, e
	}
	defer release()
	v, e := r.o.Reviews.Get(ctx, id)
	if e != nil {
		return v, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Editor); e != nil {
		return v, e
	}
	if v.Status != "done" {
		return v, core.Error{Kind: core.Invalid, Detail: "wait for the review to finish before applying fixes"}
	}
	if a := v.FixAgent; a != nil && (a.Status == "pending" || a.Status == "running" || a.Status == "waiting") {
		return v, core.Error{Kind: core.Invalid, Detail: "a fix agent is already running for this review"}
	}
	findings := []skillmodel.SkillFinding{}
	plan := []string{}
	if v.Summary != nil {
		findings = append(findings, v.Summary.Findings...)
		plan = append(plan, v.Summary.PatchPlan...)
	} else if v.StaticReport != nil {
		findings = append(findings, v.StaticReport.Findings...)
	}
	if len(findings) == 0 && len(plan) == 0 {
		return v, core.Error{Kind: core.Invalid, Detail: "this review has no findings to apply"}
	}
	dir, e := r.packages().EditableDir(v.SkillName, v.SkillSource)
	if e != nil {
		return v, e
	}
	ws, e := r.o.Workspaces.Get(ctx, v.WorkspaceID)
	if e != nil {
		return v, e
	}
	provider, e := r.o.Resolver.Resolve(ctx, &ws, &q.Provider)
	if e != nil {
		return v, e
	}
	row := skillmodel.SkillReviewAgent{Name: "fixer", Provider: provider, Status: "pending", Findings: []skillmodel.SkillFinding{}}
	a, e := r.claimRetry(id, "fix")
	if e != nil {
		return v, e
	}
	handedOff := false
	defer func() {
		if !handedOff {
			r.retire(id, a)
		}
	}()
	ok, e := r.o.Reviews.ClaimFixSnapshot(ctx, v, row)
	if e != nil {
		return v, e
	}
	if !ok {
		return v, core.Error{Kind: core.Conflict, Detail: "review changed or a fixer is already running"}
	}
	out := fixResultPath(r.o.TempDir, id)
	prompt := fixerPrompt(v, findings, plan, q.Instructions, dir, out)
	_ = r.o.Trust.Ensure(provider, dir)
	handedOff = true
	go func() { defer r.retire(id, a); r.runFixer(a.ctx, &a.flag, v, ws, user, row, provider, dir, prompt) }()
	return r.o.Reviews.Get(ctx, id)
}
func fixResultPath(temp, id string) string {
	return transcript.JoinPath(temp, "otto-skillreview-"+id+"-fix.json")
}
