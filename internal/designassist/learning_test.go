package designassist

import (
	"context"
	"encoding/json"
	"otto/internal/designhall"
	"otto/internal/identity"
	"otto/internal/improve"
	"testing"
)

func TestLearningActualSignalsProposeOnlyAndDeduplicate(t *testing.T) {
	o := privateRuntimeOptions(t)
	seedAssistWorkspace(t, o)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	ctx := context.Background()
	user := identity.User{ID: "u"}
	a := graphArtifact(t, o.Design, "w", "A", "<p>A</p>")
	b := graphArtifact(t, o.Design, "w", "B", "<p>B</p>")
	for _, artifact := range []designhall.DesignArtifact{a.Artifact, b.Artifact, a.Artifact} {
		payload := json.RawMessage(`{"direction":"calm"}`)
		if _, e = o.Design.RecordSignal(ctx, artifact, designhall.SignalInput{Kind: "variant_accepted", Payload: &payload}, designhall.UserAuthor("u")); e != nil {
			t.Fatal(e)
		}
	}
	out, e := r.ExtractLearned(ctx, user, "w")
	if e != nil || out.Mode != "suggest" || out.RunID == nil || len(out.Proposed) != 1 || len(out.Candidates) != 1 || !out.Candidates[0].Ready {
		t.Fatal(out, e)
	}
	view, e := r.GetLearned(ctx, user, "w")
	if e != nil || view.Skill != improve.DesignSkill || len(view.Pending) != 1 || len(view.Active) != 0 || len(view.History) != 0 || view.Pending[0].Status != "pending" || len(view.Pending[0].Evidence) != 3 {
		t.Fatal(view, e)
	}
	again, e := r.ExtractLearned(ctx, user, "w")
	if e != nil || len(again.Proposed) != 0 || again.Skipped != 1 {
		t.Fatal(again, e)
	}
	var n int
	if e = o.Store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); e != nil || n != 0 {
		t.Fatal("learning spawned agent", n, e)
	}
	if _, e = o.Store.Writer.Exec(`UPDATE workspaces SET settings_json='{"design_learning":"off"}' WHERE id='w'`); e != nil {
		t.Fatal(e)
	}
	off, e := r.ExtractLearned(ctx, user, "w")
	if e != nil || off.Mode != "off" || off.RunID != nil || len(off.Proposed) != 0 || len(off.Candidates) != 1 {
		t.Fatal(off, e)
	}
	if _, e = o.Store.Writer.Exec(`UPDATE workspace_members SET role='viewer' WHERE workspace_id='w' AND user_id='u'`); e != nil {
		t.Fatal(e)
	}
	if _, e = r.ExtractLearned(ctx, user, "w"); e == nil {
		t.Fatal("viewer proposed edits")
	}
	if _, e = r.GetLearned(ctx, user, "w"); e != nil {
		t.Fatal(e)
	}
	if _, e = r.GetLearned(ctx, identity.User{ID: "outsider"}, "w"); e == nil {
		t.Fatal("outsider read learning")
	}
}
