package designassist

import (
	"context"
	"encoding/json"
	"otto/internal/designhall"
	"otto/internal/events"
	"otto/internal/identity"
	"testing"
)

func TestVariantsClosedActualRunnerAllChildrenJoinedAndReadyEvent(t *testing.T) {
	o := privateRuntimeOptions(t)
	seedAssistWorkspace(t, o)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	o.Runs.Close(context.Background())
	a := graphArtifact(t, o.Design, "w", "Variants", "<p>base</p>")
	ctx := context.Background()
	sub := o.Events.Subscribe()
	defer sub.Close()
	out, e := r.StartVariants(ctx, identity.User{ID: "u"}, a.Artifact.ID, VariantsRequest{Prompt: "Try calm", N: ptr(uint64(3)), Directions: []string{"???", "Calm"}, Providers: []string{"claude", "codex"}})
	if e != nil || len(out.Turns) != 3 || out.Status != "running" || *out.Turns[0].Direction != "direction-1" || *out.Turns[1].Direction != "calm" || out.Turns[2].Provider != "claude" {
		t.Fatal(out, e)
	}
	if e = r.Close(ctx); e != nil {
		t.Fatal(e)
	}
	if r.registry.busyOf(a.Artifact.ID) != nil {
		t.Fatal("shared claim retained")
	}
	turns := r.registry.turnsFor(a.Artifact.ID)
	if len(turns) != 3 {
		t.Fatal(turns)
	}
	for _, turn := range turns {
		if turn.FinishedAt == nil || turn.Status != "failed" || turn.VersionID != nil {
			t.Fatal(turn)
		}
	}
	var n int
	if e = o.Store.Reader.QueryRow(`SELECT count(*) FROM sessions`).Scan(&n); e != nil || n != 0 {
		t.Fatal(n, e)
	}
	fresh, e := o.Design.Store().RequireArtifact(ctx, a.Artifact.ID)
	if e != nil || *fresh.HeadVersionID != a.Version.ID {
		t.Fatal(fresh, e)
	}
	found := false
	for {
		event, err := sub.TryRecv()
		if err != nil {
			break
		}
		if ready, ok := event.(events.DesignVariantsReady); ok {
			if found || ready.RunID != out.RunID || ready.Failed != 3 || len(ready.VersionIDs) != 0 {
				t.Fatal(ready)
			}
			found = true
		}
	}
	if !found {
		t.Fatal("missing actual ready event")
	}
}
func TestVariantRunsPersistedAcceptAndBusyPolicy(t *testing.T) {
	o := privateRuntimeOptions(t)
	seedAssistWorkspace(t, o)
	r, e := New(context.Background(), o)
	if e != nil {
		t.Fatal(e)
	}
	defer r.Close(context.Background())
	ctx := context.Background()
	u := identity.User{ID: "u"}
	a := graphArtifact(t, o.Design, "w", "Variants", "<p>base</p>")
	one, e := o.Design.CommitVariant(ctx, a.Artifact, []byte("<p>one</p>"), "run", 1, a.Artifact.HeadVersionID, designhall.UserAuthor("u"), "one", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	two, e := o.Design.CommitVariant(ctx, a.Artifact, []byte("<p>two</p>"), "run", 2, a.Artifact.HeadVersionID, designhall.UserAuthor("u"), "two", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	runs, e := r.ListVariantRuns(ctx, u, a.Artifact.ID)
	if e != nil || len(runs) != 1 || runs[0].Status != "ready" || len(runs[0].Versions) != 2 || runs[0].Versions[0].ID != one.ID {
		t.Fatal(runs, e)
	}
	g, e := r.registry.tryBusy(a.Artifact.ID, "variants:active")
	if e != nil {
		t.Fatal(e)
	}
	runs, e = r.ListVariantRuns(ctx, u, a.Artifact.ID)
	if e != nil || len(runs) != 2 || runs[0].Status != "running" || runs[0].RunID != "active" {
		t.Fatal(runs, e)
	}
	if _, e = r.AcceptVariant(ctx, u, a.Artifact.ID, two.ID, false); e == nil {
		t.Fatal("accepted while busy")
	}
	g.Close()
	accepted, e := r.AcceptVariant(ctx, u, a.Artifact.ID, two.ID, false)
	if e != nil || accepted.AcceptedVersionID != two.ID || len(accepted.RejectedVersionIDs) != 1 || accepted.RejectedVersionIDs[0] != one.ID {
		t.Fatal(accepted, e)
	}
	runs, e = r.ListVariantRuns(ctx, u, a.Artifact.ID)
	if e != nil || runs[0].Status != "accepted" || *runs[0].AcceptedVersionID != two.ID {
		t.Fatal(runs, e)
	}
}
