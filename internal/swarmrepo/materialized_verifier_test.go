package swarmrepo

import (
	"context"
	"encoding/json"
	"testing"
)

// The scalar is the already materialized output of pinned actual Rust
// orderedjson/testdata/numbers-source.ndjson row0. Verifier capture belongs to
// the caller; these adapters must not interpret that projection as fresh input.
const selectedVerifierProjection = `{"findings":[{"z":1.0,"n":8.016964310355092e-172,"u":18446744073709551615,"negative":-0.0}],"summary":"private"}`

func TestTrustedGoalVerdictPreservesMaterializedValueAndProvenance(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	task := sourceTask(t, r, "s", "todo")
	g := goalInput("s")
	g.TaskID = &task.ID
	goal, e := r.CreateGoal(ctx, g)
	sourceOK(t, e)
	raw := json.RawMessage(selectedVerifierProjection)
	target := 1.25
	goal, e = r.UpdateGoalMaterializedVerdict(ctx, goal.ID, GoalPatch{Verdict: ptr(&raw), Status: ptr("passed"), TargetValue: ptr(&target), UpdatedBy: ptr("editor")})
	sourceOK(t, e)
	var stored string
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT verdict_json FROM swarm_goals WHERE id=?", goal.ID).Scan(&stored))
	sourceEq(t, stored, selectedVerifierProjection)
	sourceEq(t, goal.Status, "passed")
	sourceEq(t, goal.TargetValue, &target)
	editor, e := r.TaskPromptEditor(ctx, task.ID)
	sourceOK(t, e)
	sourceEq(t, editor, ptr("editor"))
	bad := json.RawMessage(`{"n":1e400}`)
	if _, e = r.UpdateGoalMaterializedVerdict(ctx, goal.ID, GoalPatch{Verdict: ptr(&bad), Title: ptr("must not land"), UpdatedBy: ptr("bad editor")}); e == nil {
		t.Fatal("bad trusted verdict accepted")
	}
	after, e := r.GetGoal(ctx, goal.ID)
	sourceOK(t, e)
	sourceEq(t, after.Title, goal.Title)
	editor, e = r.TaskPromptEditor(ctx, task.ID)
	sourceOK(t, e)
	sourceEq(t, editor, ptr("editor"))
	_, e = r.UpdateGoalMaterializedVerdict(ctx, goal.ID, GoalPatch{Verdict: ptr[*json.RawMessage](nil)})
	sourceOK(t, e)
	var nullable *string
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT verdict_json FROM swarm_goals WHERE id=?", goal.ID).Scan(&nullable))
	sourceEq(t, nullable, (*string)(nil))
	null := json.RawMessage(`null`)
	_, e = r.UpdateGoalMaterializedVerdict(ctx, goal.ID, GoalPatch{Verdict: ptr(&null)})
	sourceOK(t, e)
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT verdict_json FROM swarm_goals WHERE id=?", goal.ID).Scan(&nullable))
	sourceEq(t, nullable, ptr("null"))
}
func TestTrustedBoardMetaPreservesMaterializedValueAndOtherFields(t *testing.T) {
	ctx := context.Background()
	r := New(privateStore(t))
	raw := json.RawMessage(selectedVerifierProjection)
	input := NewMessage{SwarmID: "s", WorkspaceID: "ws", ProjectID: ptr("project"), TaskID: ptr("task"), RunID: ptr("run"), AuthorAgentID: ptr("agent"), AuthorUserID: ptr("user"), ToAgentID: ptr("target"), Kind: "goal", Body: "body", Meta: raw}
	m, e := r.CreateMessageMaterializedMeta(ctx, input)
	sourceOK(t, e)
	var stored string
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT meta_json FROM swarm_messages WHERE id=?", m.ID).Scan(&stored))
	sourceEq(t, stored, selectedVerifierProjection)
	sourceEq(t, m.ProjectID, input.ProjectID)
	sourceEq(t, m.TaskID, input.TaskID)
	sourceEq(t, m.RunID, input.RunID)
	sourceEq(t, m.AuthorAgentID, input.AuthorAgentID)
	sourceEq(t, m.AuthorUserID, input.AuthorUserID)
	sourceEq(t, m.ToAgentID, input.ToAgentID)
	sourceEq(t, m.Kind, input.Kind)
	sourceEq(t, m.Body, input.Body)
	input.Meta = json.RawMessage(`{"n":1e400}`)
	if _, e = r.CreateMessageMaterializedMeta(ctx, input); e == nil {
		t.Fatal("bad trusted meta accepted")
	}
	var n int
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM swarm_messages").Scan(&n))
	sourceEq(t, n, 1)
	// Fresh API still materializes caller input once, even when its decimal text
	// happens to equal an existing projection. There is no global byte cache.
	input.Meta = raw
	fresh, e := r.CreateMessage(ctx, input)
	sourceOK(t, e)
	sourceOK(t, r.store.Reader.QueryRowContext(ctx, "SELECT meta_json FROM swarm_messages WHERE id=?", fresh.ID).Scan(&stored))
	sourceEq(t, stored, `{"findings":[{"z":1.0,"n":8.016964310355093e-172,"u":18446744073709551615,"negative":-0.0}],"summary":"private"}`)
}
