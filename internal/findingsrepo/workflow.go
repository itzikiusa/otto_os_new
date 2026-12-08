package findingsrepo

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/identity"
	"otto/internal/reporules"
	"otto/internal/state"
	"otto/internal/workspaces"
	"strings"
)

type WorkflowOptions struct {
	Store         *state.Store
	Findings      *Repository
	FindingEvents *Events
	Rules         *reporules.Repository
	Workspaces    *workspaces.Repo
	Bus           *events.Bus
}
type Workflow struct {
	WorkflowOptions
	roles *access.RoleChecker
}

func NewWorkflow(o WorkflowOptions) (*Workflow, error) {
	if o.Store == nil || o.Findings == nil || o.Findings.store != o.Store || o.FindingEvents == nil || o.FindingEvents.store != o.Store || o.Rules == nil || !o.Rules.UsesStore(o.Store) || o.Workspaces == nil || !o.Workspaces.UsesStore(o.Store) || o.Bus == nil {
		return nil, core.Error{Kind: core.Internal, Detail: "findings workflow requires shared store and event bus"}
	}
	return &Workflow{WorkflowOptions: o, roles: access.NewRoleChecker(o.Store)}, nil
}
func actorLabel(user identity.User) string {
	if strings.TrimSpace(user.DisplayName) != "" {
		return user.DisplayName
	}
	return user.ID
}
func (s *Workflow) load(ctx context.Context, user identity.User, id string, role auth.Role) (findingmodel.Finding, error) {
	f, e := s.Findings.GetFull(ctx, id)
	if e != nil {
		return f, e
	}
	return f, s.roles.Check(ctx, user, f.WorkspaceID, role)
}
func (s *Workflow) emit(f findingmodel.Finding) {
	_, _ = s.Bus.Publish(events.FindingUpdated{WorkspaceID: f.WorkspaceID, ReviewID: f.ReviewID, FindingID: f.ID, Status: string(f.Status)})
}
func (s *Workflow) audit(ctx context.Context, f findingmodel.Finding, kind, who string, from, to *string, detail any) {
	b, _ := json.Marshal(detail)
	_, _ = s.FindingEvents.Append(ctx, f.ID, f.WorkspaceID, kind, who, from, to, b)
}
func (s *Workflow) Detail(ctx context.Context, user identity.User, id string) (findingmodel.FindingDetail, error) {
	f, e := s.load(ctx, user, id, auth.Viewer)
	if e != nil {
		return findingmodel.FindingDetail{}, e
	}
	ev, e := s.FindingEvents.ListForFinding(ctx, id)
	return findingmodel.FindingDetail{Finding: f, Events: ev}, e
}
func (s *Workflow) transition(ctx context.Context, user identity.User, id string, status findingmodel.FindingStatus, kind string, detail any) (findingmodel.Finding, error) {
	cur, e := s.load(ctx, user, id, auth.Editor)
	if e != nil {
		return cur, e
	}
	who := actorLabel(user)
	f, e := s.Findings.SetStatus(ctx, id, status, who)
	if e != nil {
		return f, e
	}
	from, to := string(cur.Status), string(status)
	s.audit(ctx, f, kind, who, &from, &to, detail)
	s.emit(f)
	return f, nil
}
func (s *Workflow) Accept(ctx context.Context, user identity.User, id string) (findingmodel.Finding, error) {
	return s.transition(ctx, user, id, findingmodel.StatusAccepted, "accepted", map[string]any{})
}
func (s *Workflow) Waive(ctx context.Context, user identity.User, id string, reason *string) (findingmodel.Finding, error) {
	return s.transition(ctx, user, id, findingmodel.StatusWaived, "waived", map[string]any{"reason": reason})
}
func (s *Workflow) FalsePositive(ctx context.Context, user identity.User, id string, reason *string) (findingmodel.Finding, error) {
	return s.transition(ctx, user, id, findingmodel.StatusFalsePositive, "false_positive", map[string]any{"reason": reason})
}
func (s *Workflow) RequireApproval(ctx context.Context, user identity.User, id string) (findingmodel.Finding, error) {
	cur, e := s.load(ctx, user, id, auth.Editor)
	if e != nil {
		return cur, e
	}
	gate := true
	f, e := s.Findings.SetFields(ctx, id, FindingPatch{RequiresHumanApproval: &gate})
	if e != nil {
		return f, e
	}
	s.audit(ctx, f, "approval_required", actorLabel(user), nil, nil, map[string]any{})
	s.emit(f)
	return f, nil
}
func (s *Workflow) Approve(ctx context.Context, user identity.User, id, decision string, note *string) (findingmodel.Finding, error) {
	cur, e := s.load(ctx, user, id, auth.Editor)
	if e != nil {
		return cur, e
	}
	who, now, gate := actorLabel(user), chronotime.Now().RFC3339(), false
	approved := decision == "approve" || decision == "approved" || decision == "accept"
	label := "rejected"
	if approved {
		label = "approved"
	}
	f, e := s.Findings.SetFields(ctx, id, FindingPatch{RequiresHumanApproval: &gate, ApprovedBy: &who, ApprovedAt: &now, ApprovalDecision: &label})
	if e != nil {
		return f, e
	}
	if !approved {
		f, e = s.Findings.SetStatus(ctx, id, findingmodel.StatusFalsePositive, who)
	} else if cur.Status == findingmodel.StatusOpen {
		f, e = s.Findings.SetStatus(ctx, id, findingmodel.StatusAccepted, who)
	}
	if e != nil {
		return f, e
	}
	from, to := string(cur.Status), string(f.Status)
	s.audit(ctx, f, label, who, &from, &to, map[string]any{"note": note})
	s.emit(f)
	return f, nil
}

type RepoRuleRequest struct{ Title, Body, Glob *string }

func nonblankOr(value *string, fallback string) string {
	if value != nil && strings.TrimSpace(*value) != "" {
		return *value
	}
	return fallback
}
func (s *Workflow) ToRepoRule(ctx context.Context, user identity.User, id string, req RepoRuleRequest) (findingmodel.RepoRule, error) {
	f, e := s.load(ctx, user, id, auth.Editor)
	if e != nil {
		return findingmodel.RepoRule{}, e
	}
	who, severity := actorLabel(user), string(f.Severity)
	rule, e := s.Rules.Create(ctx, f.WorkspaceID, who, reporules.NewRule{Title: nonblankOr(req.Title, f.Title), Body: nonblankOr(req.Body, nonblankOr(f.SuggestedFix, f.AgentReasoningSummary)), Category: f.Category, Severity: &severity, Glob: req.Glob, SourceFindingID: &f.ID})
	if e != nil {
		return rule, e
	}
	_, _ = s.Findings.SetFields(ctx, id, FindingPatch{RepoRuleID: &rule.ID})
	_ = s.Rules.ApplyToContext(ctx, s.Workspaces, f.WorkspaceID)
	s.audit(ctx, f, "repo_rule_added", who, nil, nil, map[string]any{"repo_rule_id": rule.ID})
	if current, err := s.Findings.GetFull(ctx, id); err == nil {
		s.emit(current)
	}
	return rule, nil
}
