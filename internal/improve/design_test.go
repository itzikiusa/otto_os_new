package improve

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/core"
	"otto/internal/events"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceDesignRuleLinesRoundTripAndDedup(t *testing.T) {
	t.Parallel()
	body := WithDesignRule(nil, "variant_direction:bold", "Lead with\n bold heroes.")
	if body == nil || !strings.HasPrefix(*body, "---\nname: design-team-style\n") {
		t.Fatal(body)
	}
	want := [][2]string{{"variant_direction:bold", "Lead with bold heroes."}}
	if got := ParseDesignRules(*body); !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
	if WithDesignRule(body, "variant_direction:bold", "again") != nil {
		t.Fatal("duplicate")
	}
	two := WithDesignRule(body, "a11y:color-contrast", "Check contrast.")
	if two == nil || len(ParseDesignRules(*two)) != 2 {
		t.Fatal(two)
	}
	if ValidDesignRuleKey("Bad Key") || ValidDesignRuleKey("") || !ValidDesignRuleKey("edit_property:scene3d:material.color") {
		t.Fatal("key grammar")
	}
	if got := ParseDesignRules("- [rule:NOPE] x\n- plain bullet"); len(got) != 0 {
		t.Fatal(got)
	}
}
func designProposal(key, rule string) DesignRuleProposal {
	return DesignRuleProposal{Key: key, Rule: rule, Rationale: "Chosen 3× across 2 artifacts.", Evidence: []string{"sig1", "sig2"}}
}
func TestSourceDesignRulesPendingDedupConflictAndHumanDecision(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	// Autonomy does not authorize automatic application of design rules.
	if _, err := f.s.Writer.Exec(`UPDATE workspaces SET settings_json='{"self_improvement":{"autonomy":"auto"}}' WHERE id=?`, f.ws); err != nil {
		t.Fatal(err)
	}
	out, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("variant_direction:bold", "Lead with bold heroes."), designProposal("a11y:contrast", "Check contrast.")})
	if err != nil || out.RunID == nil || len(out.Proposed) != 2 || out.Skipped != 0 {
		t.Fatal(out, err)
	}
	path, err := e.DesignSkillPath(ctx, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("suggest-only file", err)
	}
	edits, err := e.DesignRuleEdits(ctx, f.ws)
	if err != nil || len(edits) != 2 {
		t.Fatal(edits, err)
	}
	var bold, contrast Edit
	for _, edit := range edits {
		if edit.Status != EditPending || !reflect.DeepEqual(edit.Evidence, []string{"sig1", "sig2"}) || edit.Actor != nil || edit.Kind != Add {
			t.Fatal(edit)
		}
		if AddedDesignRules(edit)[0][0] == "variant_direction:bold" {
			bold = edit
		} else {
			contrast = edit
		}
	}
	again, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("variant_direction:bold", "Lead with bold heroes.")})
	if err != nil || len(again.Proposed) != 0 || again.Skipped != 1 || again.RunID != nil {
		t.Fatal(again, err)
	}
	if _, err = e.ApproveEdit(ctx, bold.ID, "u1"); err != nil {
		t.Fatal(err)
	}
	active, err := e.DesignRulesActive(ctx, f.ws)
	if err != nil || len(active) != 1 {
		t.Fatal(active, err)
	}
	c, err := e.ApproveEdit(ctx, contrast.ID, "u1")
	if err != nil || c.Status != EditConflict {
		t.Fatal(c, err)
	}
	re, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a11y:contrast", "Check contrast.")})
	if err != nil || len(re.Proposed) != 1 {
		t.Fatal(re, err)
	}
	fresh, err := e.GetEdit(ctx, re.Proposed[0])
	if err != nil || fresh.Kind != Modify {
		t.Fatal(fresh, err)
	}
	if _, err = e.ApproveEdit(ctx, fresh.ID, "u1"); err != nil {
		t.Fatal(err)
	}
	active, err = e.DesignRulesActive(ctx, f.ws)
	if err != nil || len(active) != 2 {
		t.Fatal(active, err)
	}
	if _, err = e.RollbackEdit(ctx, fresh.ID, "u1"); err != nil {
		t.Fatal(err)
	}
	active, err = e.DesignRulesActive(ctx, f.ws)
	if err != nil || len(active) != 1 {
		t.Fatal(active, err)
	}
	after, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a11y:contrast", "Check contrast.")})
	if err != nil || len(after.Proposed) != 0 || after.Skipped != 1 {
		t.Fatal(after, err)
	}
	run, err := e.GetRun(ctx, *out.RunID)
	if err != nil || run.Status != RunDone || run.Trigger != TriggerLive || run.Pending != 2 || run.Applied != 0 || run.SessionsReviewed != 0 || run.Summary != "Design learning: 2 team rule(s) proposed from design signals" {
		t.Fatal(run, err)
	}
}
func TestDesignSourceCapsOrderAndEmptyOutcomeWire(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	empty, err := e.LearnDesignRules(ctx, "does-not-exist", nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(empty)
	if err != nil || string(raw) != `{"run_id":null,"proposed":[],"skipped":0}` {
		t.Fatal(string(raw), err)
	}
	if ValidDesignRuleKey(strings.Repeat("a", 121)) || !ValidDesignRuleKey(strings.Repeat("a", 120)) || ValidDesignRuleKey("é") {
		t.Fatal("key length")
	}
	rule := strings.Repeat("界", 405)
	line := DesignRuleLine("a", "\u2003"+rule+"\n")
	if line != "- [rule:a] "+strings.Repeat("界", 400) {
		t.Fatal(line)
	}
	// with_rule only deduplicates: validation belongs to the engine boundary.
	if WithDesignRule(nil, "Bad Key", "source still formats") == nil {
		t.Fatal("invented helper restriction")
	}
	before := "- [rule:a] original\n"
	edit := Edit{BeforeContent: &before, AfterContent: "- [rule:a] changed\n- [rule:b] added\n"}
	if got := AddedDesignRules(edit); !reflect.DeepEqual(got, [][2]string{{"b", "added"}}) {
		t.Fatal(got)
	}
	evidence := make([]string, 25)
	for i := range evidence {
		evidence[i] = "signal"
	}
	proposals := []DesignRuleProposal{{Key: "bad key", Rule: "bad"}, {Key: "blank", Rule: " \n"}}
	for _, key := range []string{"a", "b", "c", "d", "e", "f", "g", "h", "i", "j"} {
		proposals = append(proposals, DesignRuleProposal{Key: key, Rule: rule, Rationale: rule, Evidence: evidence})
	}
	out, err := e.LearnDesignRules(ctx, f.ws, proposals)
	if err != nil || len(out.Proposed) != 8 || out.Skipped != 2 {
		t.Fatal(out, err)
	}
	for _, id := range out.Proposed {
		edit, err := e.GetEdit(ctx, id)
		if err != nil || len(edit.Evidence) != 20 || edit.Rationale != "[design] "+strings.Repeat("界", 400)+" — "+strings.Repeat("界", 400) {
			t.Fatal(edit, err)
		}
	}
}

func TestDesignSourceLeaseAdmissionEventsAndFailedInsert(t *testing.T) {
	t.Parallel()
	t.Run("heldEvidenceAndExactEvents", func(t *testing.T) {
		e, f := manualEngine(t)
		ctx := context.Background()
		source := "design:" + f.ws + ":a"
		claim, err := e.repo.claimEvidence(ctx, source)
		if err != nil || claim == nil {
			t.Fatal(claim, err)
		}
		skipped, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a", "one")})
		if err != nil || skipped.Skipped != 1 || skipped.RunID != nil {
			t.Fatal(skipped, err)
		}
		if err = e.repo.finishEvidence(ctx, source, claim.token, nil); err != nil {
			t.Fatal(err)
		}
		sub := f.bus.Subscribe()
		defer sub.Close()
		out, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a", "one")})
		if err != nil || len(out.Proposed) != 1 {
			t.Fatal(out, err)
		}
		id := out.Proposed[0]
		var checkpoint string
		if err = f.s.Reader.QueryRow(`SELECT checkpoint_json FROM learning_checkpoints WHERE source=?`, source).Scan(&checkpoint); err != nil {
			t.Fatal(err)
		}
		var cursor map[string]string
		if err = json.Unmarshal([]byte(checkpoint), &cursor); err != nil || cursor["edit_id"] != id {
			t.Fatal(checkpoint, err)
		}
		a, _ := sub.TryRecv()
		b, _ := sub.TryRecv()
		c, _ := sub.TryRecv()
		d, _ := sub.TryRecv()
		if got, ok := a.(events.ImprovementRunStarted); !ok || got.RunID != *out.RunID {
			t.Fatal(a)
		}
		if got, ok := b.(events.ImprovementApprovalPending); !ok || got.EditID != id || got.TargetRef != DesignSkill {
			t.Fatal(b)
		}
		if got, ok := c.(events.ImprovementUpdated); !ok || got.Kind != "approval_pending" || got.ID == nil || *got.ID != id {
			t.Fatal(c)
		}
		if got, ok := d.(events.ImprovementRunFinished); !ok || got.Status != "done" || got.Pending != 1 || got.Applied != 0 {
			t.Fatal(d)
		}
		if extra, err := sub.TryRecv(); err == nil {
			t.Fatal("source sends no run_finished Updated", extra)
		}
	})
	t.Run("admissionLossReleasesClaim", func(t *testing.T) {
		e, f := manualEngine(t)
		ctx := context.Background()
		if _, err := e.repo.createRunForTrigger(ctx, f.ws, TriggerManual); err != nil {
			t.Fatal(err)
		}
		_, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a", "one")})
		var problem core.Error
		if !errors.As(err, &problem) || problem.Kind != core.Conflict {
			t.Fatal(err)
		}
		var lease *string
		if err = f.s.Reader.QueryRow(`SELECT lease_token FROM learning_checkpoints WHERE source=?`, "design:"+f.ws+":a").Scan(&lease); err != nil || lease != nil {
			t.Fatal(lease, err)
		}
	})
	t.Run("failedEditReleasesClaimButSourceLeavesRunRunning", func(t *testing.T) {
		e, f := manualEngine(t)
		ctx := context.Background()
		if _, err := f.s.Writer.Exec(`CREATE TRIGGER private_design_edit_failure BEFORE INSERT ON improvement_edits BEGIN SELECT RAISE(ABORT,'private edit failure'); END`); err != nil {
			t.Fatal(err)
		}
		_, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a", "one")})
		if err == nil || !strings.Contains(err.Error(), "private edit failure") {
			t.Fatal(err)
		}
		var lease *string
		if err = f.s.Reader.QueryRow(`SELECT lease_token FROM learning_checkpoints WHERE source=?`, "design:"+f.ws+":a").Scan(&lease); err != nil || lease != nil {
			t.Fatal(lease, err)
		}
		var status string
		if err = f.s.Reader.QueryRow(`SELECT status FROM improvement_runs WHERE workspace_id=?`, f.ws).Scan(&status); err != nil || status != "running" {
			t.Fatal(status, err)
		}
	})
}
func TestDesignSourceHistoryCapAndRejectedDecision(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	out, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a", "one")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = e.RejectEdit(ctx, out.Proposed[0], "human"); err != nil {
		t.Fatal(err)
	}
	again, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("a", "again")})
	if err != nil || again.Skipped != 1 || len(again.Proposed) != 0 {
		t.Fatal(again, err)
	}
	for i := 0; i < 202; i++ {
		id := fmt.Sprintf("design-history-%03d", i)
		if _, err = f.s.Writer.Exec(`INSERT INTO improvement_edits (`+editColumns+`) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, id, *out.RunID, f.ws, "skill", DesignSkill, "private", "modify", "low", []string{"pending", "applied", "conflict", "rejected", "rolled_back"}[i%5], "private", "[]", nil, "body", nil, nil, "2020-01-01T00:00:00Z"); err != nil {
			t.Fatal(err)
		}
	}
	edits, err := e.DesignRuleEdits(ctx, f.ws)
	if err != nil || len(edits) != 200 || edits[0].ID != out.Proposed[0] || edits[1].ID != "design-history-000" || edits[199].ID != "design-history-198" {
		t.Fatal(len(edits), err)
	}
}

func TestDesignSourceLexicalRootRetainsSymlinkParentTraversal(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "child"), filepath.Join(f.root, "hop")); err != nil {
		t.Fatal(err)
	}
	root := f.root + "/hop/.."
	if _, err := f.s.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id=?`, root, f.ws); err != nil {
		t.Fatal(err)
	}
	for path, content := range map[string]string{filepath.Join(other, ".claude", "skills", DesignSkill, "SKILL.md"): "- [rule:actual] kernel resolved source root\n", filepath.Join(f.root, ".claude", "skills", DesignSkill, "SKILL.md"): "- [rule:cleaned] wrong lexical root\n"} {
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0600); err != nil {
			t.Fatal(err)
		}
	}
	active, err := e.DesignRulesActive(ctx, f.ws)
	if err != nil || !reflect.DeepEqual(active, [][2]string{{"actual", "kernel resolved source root"}}) {
		t.Fatal(active, err)
	}
	path, err := e.DesignSkillPath(ctx, f.ws)
	if err != nil || path != root+"/.claude/skills/"+DesignSkill+"/SKILL.md" {
		t.Fatal(path, err)
	}
}

func TestDesignSourceLexicalRootApprovalCreatesActualDestination(t *testing.T) {
	t.Parallel()
	e, f := manualEngine(t)
	ctx := context.Background()
	other := t.TempDir()
	if err := os.MkdirAll(filepath.Join(other, "child"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "child"), filepath.Join(f.root, "hop")); err != nil {
		t.Fatal(err)
	}
	root := f.root + "/hop/.."
	if _, err := f.s.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id=?`, root, f.ws); err != nil {
		t.Fatal(err)
	}
	out, err := e.LearnDesignRules(ctx, f.ws, []DesignRuleProposal{designProposal("actual", "write at source root")})
	if err != nil || len(out.Proposed) != 1 {
		t.Fatal(out, err)
	}
	applied, err := e.ApproveEdit(ctx, out.Proposed[0], "human")
	if err != nil || applied.Status != EditApplied {
		t.Fatal(applied, err)
	}
	actual := filepath.Join(other, ".claude", "skills", DesignSkill, "SKILL.md")
	raw, err := os.ReadFile(actual)
	if err != nil || !strings.Contains(string(raw), "- [rule:actual] write at source root") {
		t.Fatal(string(raw), err)
	}
	if _, err = os.Stat(filepath.Join(f.root, ".claude", "skills", DesignSkill, "SKILL.md")); !os.IsNotExist(err) {
		t.Fatal("wrote cleaned root", err)
	}
	if body, ok := readSkill(root, e.o.LibraryRoot, DesignSkill, 8000); !ok || !strings.Contains(body, "- [rule:actual]") {
		t.Fatal("source read_skill path guard", body, ok)
	}
	if _, err = e.RollbackEdit(ctx, applied.ID, "human"); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(actual); !os.IsNotExist(err) {
		t.Fatal("source rollback actual destination", err)
	}
}
