package improve

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"unicode/utf8"

	"otto/internal/events"
)

const DesignSkill = "design-team-style"
const DesignRulePrefix = "- [rule:"
const MaxDesignProposalsPerPass = 10

type DesignRuleProposal struct {
	Key       string   `json:"key"`
	Rule      string   `json:"rule"`
	Rationale string   `json:"rationale"`
	Evidence  []string `json:"evidence"`
}
type DesignLearnOutcome struct {
	RunID    *string  `json:"run_id"`
	Proposed []string `json:"proposed"`
	Skipped  uint64   `json:"skipped"`
}

func ValidDesignRuleKey(key string) bool {
	if len(key) == 0 || len(key) > 120 {
		return false
	}
	for _, c := range key {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == ':' || c == '-') {
			return false
		}
	}
	return true
}
func DesignSkillHeader() string {
	return "---\nname: " + DesignSkill + "\ndescription: Team design rules Otto learned from this workspace's design decisions (variant picks, edits after agent drafts, accepted accessibility fixes). Every rule was approved by a person. Apply them to every design turn.\n---\n# Design team style\n\nRules learned from this team's design decisions and approved by a person. Apply them unless the request says otherwise, and say \"Applied your team rules: …\" when you do. One rule per line; remove a line (or roll the edit back) to retire a rule.\n\n"
}
func DesignRuleLine(key, rule string) string {
	return DesignRulePrefix + key + "] " + capChars(strings.Join(strings.Fields(rule), " "), 400)
}

// Pairs retain source tuple wire representation and original file order.
func ParseDesignRules(content string) [][2]string {
	out := [][2]string{}
	for _, line := range strings.Split(content, "\n") {
		rest, ok := strings.CutPrefix(strings.TrimSpace(line), DesignRulePrefix)
		if !ok {
			continue
		}
		key, text, ok := strings.Cut(rest, "]")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if ValidDesignRuleKey(key) {
			out = append(out, [2]string{key, strings.TrimSpace(text)})
		}
	}
	return out
}
func WithDesignRule(current *string, key, rule string) *string {
	base := DesignSkillHeader()
	if current != nil {
		base = *current
	}
	for _, pair := range ParseDesignRules(base) {
		if pair[0] == key {
			return nil
		}
	}
	if base != "" && !strings.HasSuffix(base, "\n") {
		base += "\n"
	}
	base += DesignRuleLine(key, rule) + "\n"
	return &base
}
func AddedDesignRules(edit Edit) [][2]string {
	before := ""
	if edit.BeforeContent != nil {
		before = *edit.BeforeContent
	}
	prior := ParseDesignRules(before)
	out := [][2]string{}
	for _, pair := range ParseDesignRules(edit.AfterContent) {
		exists := false
		for _, old := range prior {
			if old[0] == pair[0] {
				exists = true
				break
			}
		}
		if !exists {
			out = append(out, pair)
		}
	}
	return out
}
func (e *Engine) designSkillPath(ctx context.Context, workspace string) (string, error) {
	ws, err := e.workspaces.Get(ctx, workspace)
	if err != nil {
		return "", err
	}
	return resolveTarget(ws.RootPath, Skill, DesignSkill, e.o.LibraryRoot, e.o.Home)
}
func (e *Engine) DesignSkillPath(ctx context.Context, workspace string) (string, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	return e.designSkillPath(ctx, workspace)
}
func designCurrent(path string) *string {
	raw, err := os.ReadFile(path)
	if err != nil || !utf8.Valid(raw) {
		return nil
	}
	value := string(raw)
	return &value
}
func (e *Engine) DesignRulesActive(ctx context.Context, workspace string) ([][2]string, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	path, err := e.designSkillPath(ctx, workspace)
	if err != nil {
		return nil, err
	}
	current := designCurrent(path)
	if current == nil {
		return [][2]string{}, nil
	}
	return ParseDesignRules(*current), nil
}
func (e *Engine) DesignRuleEdits(ctx context.Context, workspace string) ([]Edit, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return nil, err
	}
	defer done()
	out := []Edit{}
	for _, status := range []EditStatus{EditPending, EditApplied, EditConflict, EditRejected, EditRolledBack} {
		rows, err := e.repo.listEditsByStatus(ctx, workspace, status)
		if err != nil {
			return nil, err
		}
		for _, row := range rows {
			if row.Target == string(Skill) && row.TargetRef == DesignSkill {
				out = append(out, publicEdit(row))
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		order := out[i].CreatedAt.Compare(out[j].CreatedAt)
		if order == 0 {
			return out[i].ID < out[j].ID
		}
		return order > 0
	})
	if len(out) > 200 {
		out = out[:200]
	}
	return out, nil
}
func (e *Engine) LearnDesignRules(ctx context.Context, workspace string, proposals []DesignRuleProposal) (DesignLearnOutcome, error) {
	ctx, done, err := e.admit(ctx)
	if err != nil {
		return DesignLearnOutcome{}, err
	}
	defer done()
	out := DesignLearnOutcome{Proposed: []string{}}
	if len(proposals) == 0 {
		return out, nil
	}
	path, err := e.designSkillPath(ctx, workspace)
	if err != nil {
		return out, err
	}
	if len(proposals) > MaxDesignProposalsPerPass {
		proposals = proposals[:MaxDesignProposalsPerPass]
	}
	for _, proposal := range proposals {
		if !ValidDesignRuleKey(proposal.Key) || strings.TrimSpace(proposal.Rule) == "" {
			out.Skipped++
			continue
		}
		source := "design:" + workspace + ":" + proposal.Key
		claim, err := e.repo.claimEvidence(ctx, source)
		if err != nil {
			return out, err
		}
		if claim == nil {
			out.Skipped++
			continue
		}
		var checkpoint map[string]json.RawMessage
		_ = json.Unmarshal([]byte(claim.checkpoint), &checkpoint)
		var prior string
		_ = json.Unmarshal(checkpoint["edit_id"], &prior)
		decided := false
		if prior != "" {
			row, getErr := e.repo.getEdit(ctx, prior)
			decided = getErr == nil && row.Status != string(EditConflict)
		}
		current := designCurrent(path)
		var after *string
		if !decided {
			after = WithDesignRule(current, proposal.Key, proposal.Rule)
		}
		if after == nil {
			if err := e.repo.finishEvidence(ctx, source, claim.token, nil); err != nil {
				return out, err
			}
			out.Skipped++
			continue
		}
		if out.RunID == nil {
			run, err := e.repo.createRunForTrigger(ctx, workspace, TriggerLive)
			if err != nil {
				if finishErr := e.repo.finishEvidence(ctx, source, claim.token, nil); finishErr != nil {
					return out, finishErr
				}
				return out, err
			}
			id := run.ID
			out.RunID = &id
			e.publish(events.ImprovementRunStarted{WorkspaceID: workspace, RunID: id})
		}
		evidence := proposal.Evidence
		if len(evidence) > 20 {
			evidence = evidence[:20]
		}
		kind := Modify
		if current == nil {
			kind = Add
		}
		edit := ProposedEdit{TargetType: Skill, TargetRef: DesignSkill, Kind: kind, Risk: Low, Rationale: "[design] " + capChars(proposal.Rule, 400) + " — " + capChars(proposal.Rationale, 400), Evidence: evidence, Patch: EditPatch{After: *after}}
		row, err := e.repo.createEditRow(ctx, workspace, *out.RunID, path, string(EditPending), edit, current)
		if err != nil {
			_ = e.repo.finishEvidence(ctx, source, claim.token, nil)
			return out, err
		}
		checkpointRaw, _ := json.Marshal(map[string]string{"edit_id": row.ID})
		checkpointText := string(checkpointRaw)
		if err = e.repo.finishEvidence(ctx, source, claim.token, &checkpointText); err != nil {
			return out, err
		}
		e.publish(events.ImprovementApprovalPending{WorkspaceID: workspace, RunID: *out.RunID, EditID: row.ID, TargetRef: DesignSkill})
		e.publish(events.ImprovementUpdated{Kind: "approval_pending", ID: &row.ID})
		out.Proposed = append(out.Proposed, row.ID)
	}
	if out.RunID != nil {
		pending := int64(len(out.Proposed))
		if err := e.repo.finishRun(ctx, *out.RunID, "done", fmt.Sprintf("Design learning: %d team rule(s) proposed from design signals", pending), 0, 0, pending, nil); err != nil {
			return out, err
		}
		e.emitFinished(workspace, *out.RunID, "done", 0, pending)
	}
	return out, nil
}
