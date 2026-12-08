package skilleval

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"otto/internal/audit"
	"otto/internal/auth"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/identity"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/skillevalcore"
	"otto/internal/skillevalscore"
	"otto/internal/skillmodel"
	"otto/internal/skillscore"
	"otto/internal/transcript"
	"strings"
	"time"
)

func (r *Runtime) iterationGate(ctx context.Context, v skillmodel.SkillEval, it skillmodel.EvalIteration) skillmodel.PromoteGate {
	cfg := r.loadConfig(ctx)
	complete := v.Status == skillmodel.EvalDone && it.Status == "done"
	for _, a := range it.Agents {
		complete = complete && a.Status == "done"
	}
	var composite *float64
	if complete && it.Scoring != nil && it.Scoring.ProofStatus != "pending" {
		score := it.Scoring.Composite
		composite = &score
	}
	status := ""
	if it.ProofPackID != nil {
		if p, e := r.o.Proof.RecomputeAndEmit(ctx, *it.ProofPackID); e == nil && p.WorkspaceID == v.WorkspaceID && p.WorkItemID == it.ID && p.WorkItemKind == proof.WorkItemTask {
			status = string(p.Status)
		}
	}
	return skillscore.PromoteGate(composite, status, cfg.PromoteMinScore, cfg.RequireProofPass)
}
func pickIteration(v skillmodel.SkillEval, id *string) *skillmodel.EvalIteration {
	if id != nil {
		for _, it := range v.Iterations {
			if it.ID == *id {
				copy := it
				return &copy
			}
		}
		return nil
	}
	if v.BestIteration != nil {
		for _, it := range v.Iterations {
			if it.Iter == *v.BestIteration {
				copy := it
				return &copy
			}
		}
	}
	var best *skillmodel.EvalIteration
	score := float64(0)
	for _, it := range v.Iterations {
		s := it.Score
		if it.Scoring != nil {
			s = it.Scoring.Composite
		}
		if best == nil || math.IsNaN(s) || math.IsNaN(score) || s >= score {
			copy := it
			best = &copy
			score = s
		}
	}
	return best
}
func (r *Runtime) PromoteGate(parent context.Context, user identity.User, id string, iteration *string) (skillmodel.PromoteGate, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return skillmodel.PromoteGate{}, e
	}
	defer release()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return skillmodel.PromoteGate{}, e
	}
	if e = r.o.Roles.Check(ctx, user, v.WorkspaceID, auth.Viewer); e != nil {
		return skillmodel.PromoteGate{}, e
	}
	it := pickIteration(v, iteration)
	if it == nil {
		return skillmodel.PromoteGate{}, core.Error{Kind: core.NotFound, Detail: "iteration"}
	}
	return r.iterationGate(ctx, v, *it), nil
}
func backupLibrarySkill(lib *contextengine.Library, name string) (*string, error) {
	src, ok := lib.SkillPath(name)
	if !ok {
		return nil, nil
	}
	info, e := os.Stat(src)
	if e != nil || !info.Mode().IsRegular() {
		return nil, nil
	}
	secs := time.Now().Unix()
	if secs < 0 {
		secs = 0
	}
	dir := transcript.JoinPath(lib.Root, "skills-backup", fmt.Sprintf("%s-%d-%s", name, secs, core.NewID()))
	if e = os.MkdirAll(dir, 0777); e != nil {
		return nil, e
	}
	dest := transcript.JoinPath(dir, "SKILL.md")
	in, e := os.Open(src)
	if e != nil {
		return nil, e
	}
	defer in.Close()
	out, e := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
	if e != nil {
		return nil, e
	}
	_, e = io.Copy(out, in)
	closeErr := out.Close()
	if e != nil {
		return nil, e
	}
	if closeErr != nil {
		return nil, closeErr
	}
	return &dest, nil
}
func (r *Runtime) Promote(parent context.Context, a auth.Context, id string, q skillmodel.PromoteSkillReq) (*contextengine.Skill, error) {
	ctx, release, e := r.admit(parent)
	if e != nil {
		return nil, e
	}
	defer release()
	user := a.EffectiveUser
	if !auth.RootAuthority(ctx, user) {
		return nil, auth.RootRefusal(ctx)
	}
	if a.ManagedSessionID != nil || a.MCPSessionID != nil || a.MCPOnly || a.Scope != nil {
		return nil, core.Error{Kind: core.Forbidden, Detail: "a person signed in to Otto must do this — an agent session's, MCP or share credential cannot"}
	}
	unlock, e := skillevalscore.UpdateGuard(ctx, id)
	if e != nil {
		return nil, e
	}
	defer unlock()
	v, e := r.o.Evals.GetEval(ctx, id)
	if e != nil {
		return nil, e
	}
	it := pickIteration(v, &q.IterationID)
	if it == nil {
		return nil, core.Error{Kind: core.NotFound, Detail: "iteration"}
	}
	gate := r.iterationGate(ctx, v, *it)
	if !gate.Allowed && !q.Force {
		return nil, core.Error{Kind: core.Conflict, Detail: "promote gate not met: " + strings.Join(gate.Reasons, "; ")}
	}
	body := it.SkillBefore
	if q.Source == "improved" {
		if it.SkillAfter == nil {
			return nil, core.Error{Kind: core.Invalid, Detail: "this iteration has no improved skill"}
		}
		body = *it.SkillAfter
	}
	name := strings.TrimSpace(q.Name)
	if !skillevalcore.IsSafeName(name) {
		return nil, core.Error{Kind: core.Invalid, Detail: "skill name must be letters, digits, '-' or '_'"}
	}
	if name == "" {
		return nil, core.Error{Kind: core.Invalid, Detail: "skill name is required"}
	}
	if !gate.Allowed && q.Force {
		if it.ProofPackID != nil {
			if e = r.o.Proof.Repository().Waive(ctx, *it.ProofPackID, user.ID, "force-promoted past the eval-lab gate"); e != nil {
				return nil, e
			}
		}
		detail := orderedjson.New()
		detail.Set("eval_id", id)
		detail.Set("iteration_id", q.IterationID)
		detail.Set("reasons", gate.Reasons)
		detail.Set("score", gate.Score)
		raw, _ := orderedjson.Marshal(detail)
		d := json.RawMessage(raw)
		_, _ = audit.New(r.o.Store).Insert(ctx, audit.NewAuditEntry{UserID: &user.ID, Action: "skill_eval.force_promote", Target: &name, Detail: &d})
	}
	if _, e = backupLibrarySkill(r.o.Library, name); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "back up skill: " + sourceIOError(e)}
	}
	if e = r.o.Library.PutSkill(name, body); e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "write skill: " + sourceIOError(e)}
	}
	if e = r.o.Evals.SetPromoted(ctx, id, user.ID); e != nil {
		var ce core.Error
		if errors.As(e, &ce) && ce.Kind == core.NotFound {
			return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("skill '%s' was written to the library, but its evaluation no longer exists; inspect the library skill before starting another evaluation", name)}
		}
		return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("skill '%s' was written to the library, but promotion metadata could not be saved; retry the same promotion to finish: %v", name, e)}
	}
	skill := r.o.Library.GetSkill(name)
	if skill == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "skill not found after promote"}
	}
	return skill, nil
}
