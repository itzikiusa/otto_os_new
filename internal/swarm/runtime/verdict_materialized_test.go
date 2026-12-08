package runtime

import (
	"context"
	"encoding/json"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

// This exact decimal is retained from the pinned Rust serde differential corpus.
// ParseVerdict has already constructed source Value numbers before SQL writes.
func TestVerifierOnceParsedFindingsPersistValueBitsKindsAndOrder(t *testing.T) {
	o, store := hostFixture(t)
	ctx := context.Background()
	task, _ := verifyTaskFixture(t, o)
	verdict := swarm.ParseVerdict(`{"target_met":false,"findings":[{"z":8.016964310355091e-172,"a":1.0,"zero":-0,"u64":18446744073709551615}]}`)
	if verdict == nil {
		t.Fatal("source verdict rejected")
	}
	raw, e := json.Marshal(verdict)
	if e != nil {
		t.Fatal(e)
	}
	expected := `"findings":[{"z":8.016964310355092e-172,"a":1.0,"zero":-0.0,"u64":18446744073709551615}]`
	if !strings.Contains(string(raw), expected) {
		t.Fatal("unexpected once-parsed source fixture", string(raw))
	}
	goal, e := o.Repository.CreateGoal(ctx, swarmrepo.NewGoal{SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, ProjectID: &task.ProjectID, TaskID: &task.ID, Title: "exact", Kind: "explicit", CreatedBy: task.CreatedBy})
	if e != nil {
		t.Fatal(e)
	}
	t.Run("persisted_verdict", func(t *testing.T) {
		if _, e = o.Repository.UpdateGoalMaterializedVerdict(ctx, goal.ID, swarmrepo.GoalPatch{Verdict: nullablePointer(valuePointer(json.RawMessage(raw)))}); e != nil {
			t.Fatal(e)
		}
		var saved string
		if e = store.Reader.QueryRowContext(ctx, `SELECT verdict_json FROM swarm_goals WHERE id=?`, goal.ID).Scan(&saved); e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(saved, expected) {
			t.Fatal("materialized findings reparsed at SQL write", saved)
		}
	})
	t.Run("board_meta", func(t *testing.T) {
		meta, e := json.Marshal(struct {
			Event   string         `json:"event"`
			GoalID  string         `json:"goal_id"`
			Verdict *swarm.Verdict `json:"verdict"`
		}{"verify", goal.ID, verdict})
		if e != nil {
			t.Fatal(e)
		}
		message, e := o.Repository.CreateMessageMaterializedMeta(ctx, swarmrepo.NewMessage{SwarmID: task.SwarmID, WorkspaceID: task.WorkspaceID, ProjectID: &task.ProjectID, TaskID: &task.ID, Kind: "verify", Meta: meta})
		if e != nil {
			t.Fatal(e)
		}
		var saved string
		if e = store.Reader.QueryRowContext(ctx, `SELECT meta_json FROM swarm_messages WHERE id=?`, message.ID).Scan(&saved); e != nil {
			t.Fatal(e)
		}
		if !strings.Contains(saved, expected) {
			t.Fatal("materialized board findings reparsed at SQL write", saved)
		}
	})
}
