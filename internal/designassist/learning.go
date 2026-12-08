package designassist

import (
	"context"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"otto/internal/improve"
	"otto/internal/orderedjson"
)

const LearnLookbackDays = 90
const LearnSignalLimit = 1000

type LearnedRule struct {
	Key       string           `json:"key"`
	Rule      string           `json:"rule"`
	EditID    *string          `json:"edit_id"`
	Evidence  []string         `json:"evidence"`
	AppliedAt *chronotime.Time `json:"applied_at"`
}
type RuleLine struct {
	Key  string `json:"key"`
	Rule string `json:"rule"`
}
type LearnedEdit struct {
	EditID    string           `json:"edit_id"`
	Status    string           `json:"status"`
	Rules     []RuleLine       `json:"rules"`
	Rationale string           `json:"rationale"`
	Evidence  []string         `json:"evidence"`
	CreatedAt chronotime.Time  `json:"created_at"`
	AppliedAt *chronotime.Time `json:"applied_at"`
	Actor     *string          `json:"actor"`
}
type LearnedResponse struct {
	WorkspaceID string                     `json:"workspace_id"`
	Mode        string                     `json:"mode"`
	Skill       string                     `json:"skill"`
	SkillPath   string                     `json:"skill_path"`
	Active      []LearnedRule              `json:"active"`
	Pending     []LearnedEdit              `json:"pending"`
	History     []LearnedEdit              `json:"history"`
	Candidates  []designhall.RuleCandidate `json:"candidates"`
}
type LearnExtractResponse struct {
	Mode       string                     `json:"mode"`
	RunID      *string                    `json:"run_id"`
	Proposed   []string                   `json:"proposed"`
	Skipped    uint64                     `json:"skipped"`
	Candidates []designhall.RuleCandidate `json:"candidates"`
}

func (r *Runtime) workspaceCandidates(ctx context.Context, workspace string) ([]designhall.RuleCandidate, error) {
	delta, e := chronotime.DeltaDays(-LearnLookbackDays)
	if e != nil {
		return nil, e
	}
	at, e := chronotime.Now().CheckedAdd(delta)
	if e != nil {
		return nil, e
	}
	since := designhall.Stamp(at)
	workspaces := []string{workspace}
	signals, e := r.o.Design.Store().ListSignals(ctx, &workspaces, nil, nil, &since, LearnSignalLimit)
	if e != nil {
		return nil, e
	}
	return designhall.ExtractDesignRules(signals), nil
}
func (r *Runtime) runLearningPass(ctx context.Context, workspace string) (LearnExtractResponse, error) {
	ws, e := r.o.Workspaces.Get(ctx, workspace)
	if e != nil {
		return LearnExtractResponse{}, e
	}
	raw, e := orderedjson.Marshal(ws.Settings)
	if e != nil {
		return LearnExtractResponse{}, e
	}
	candidates, e := r.workspaceCandidates(ctx, workspace)
	if e != nil {
		return LearnExtractResponse{}, e
	}
	out := LearnExtractResponse{Mode: LearningMode(raw), Proposed: []string{}, Candidates: candidates}
	if out.Mode == "off" {
		return out, nil
	}
	proposals := []improve.DesignRuleProposal{}
	for _, c := range candidates {
		if c.Ready {
			proposals = append(proposals, improve.DesignRuleProposal{Key: c.Key, Rule: c.Rule, Rationale: c.Rationale, Evidence: append([]string{}, c.SignalIDs...)})
		}
	}
	result, e := r.o.Improve.LearnDesignRules(ctx, workspace, proposals)
	if e != nil {
		return LearnExtractResponse{}, e
	}
	out.RunID = copyPtr(result.RunID)
	out.Proposed = append([]string{}, result.Proposed...)
	out.Skipped = result.Skipped
	if len(out.Proposed) > 0 {
		r.o.Events.Publish(events.DesignLearningUpdate{WorkspaceID: workspace, Kind: "rule_proposed"})
	}
	return out, nil
}
func learnedEdit(e improve.Edit) LearnedEdit {
	rules := []RuleLine{}
	for _, pair := range improve.AddedDesignRules(e) {
		rules = append(rules, RuleLine{pair[0], pair[1]})
	}
	return LearnedEdit{EditID: e.ID, Status: string(e.Status), Rules: rules, Rationale: e.Rationale, Evidence: append([]string{}, e.Evidence...), CreatedAt: e.CreatedAt, AppliedAt: copyPtr(e.AppliedAt), Actor: copyPtr(e.Actor)}
}
func (r *Runtime) ExtractLearned(ctx context.Context, user identity.User, workspace string) (LearnExtractResponse, error) {
	ctx, done, e := r.admit(ctx)
	if e != nil {
		return LearnExtractResponse{}, e
	}
	defer done()
	if e = r.o.Roles.Check(ctx, user, workspace, auth.Editor); e != nil {
		return LearnExtractResponse{}, e
	}
	return r.runLearningPass(ctx, workspace)
}
func (r *Runtime) GetLearned(ctx context.Context, user identity.User, workspace string) (LearnedResponse, error) {
	ctx, done, e := r.admit(ctx)
	if e != nil {
		return LearnedResponse{}, e
	}
	defer done()
	if e = r.o.Roles.Check(ctx, user, workspace, auth.Viewer); e != nil {
		return LearnedResponse{}, e
	}
	ws, e := r.o.Workspaces.Get(ctx, workspace)
	if e != nil {
		return LearnedResponse{}, e
	}
	path, e := r.o.Improve.DesignSkillPath(ctx, ws.ID)
	if e != nil {
		return LearnedResponse{}, e
	}
	lines, e := r.o.Improve.DesignRulesActive(ctx, ws.ID)
	if e != nil {
		return LearnedResponse{}, e
	}
	edits, e := r.o.Improve.DesignRuleEdits(ctx, ws.ID)
	if e != nil {
		return LearnedResponse{}, e
	}
	raw, e := orderedjson.Marshal(ws.Settings)
	if e != nil {
		return LearnedResponse{}, e
	}
	out := LearnedResponse{WorkspaceID: ws.ID, Mode: LearningMode(raw), Skill: improve.DesignSkill, SkillPath: path, Active: []LearnedRule{}, Pending: []LearnedEdit{}, History: []LearnedEdit{}}
	for _, line := range lines {
		rule := LearnedRule{Key: line[0], Rule: line[1], Evidence: []string{}}
		matched := false
		for _, edit := range edits {
			if edit.Status != improve.EditApplied {
				continue
			}
			for _, pair := range improve.AddedDesignRules(edit) {
				if pair[0] == line[0] {
					rule.EditID = ptr(edit.ID)
					rule.Evidence = append([]string{}, edit.Evidence...)
					rule.AppliedAt = copyPtr(edit.AppliedAt)
					matched = true
					break
				}
			}
			if matched {
				break
			}
		}
		out.Active = append(out.Active, rule)
	}
	for _, edit := range edits {
		if edit.Status == improve.EditPending {
			out.Pending = append(out.Pending, learnedEdit(edit))
		} else if len(out.History) < 50 {
			out.History = append(out.History, learnedEdit(edit))
		}
	}
	out.Candidates, e = r.workspaceCandidates(ctx, ws.ID)
	if e != nil {
		return LearnedResponse{}, e
	}
	return out, nil
}
