//go:build design_assist_runtime

package designassist

import (
	"context"
	"os"
	"otto/internal/events"
	"otto/internal/identity"
	"strings"
	"testing"
	"time"
)

// Root-only actual generic-provider PTYs. Each child uses a separate variant
// directory and fresh managed session. No installed agent/provider is invoked.
func TestDesignAssistActualManagedParallelVariantsAndAcceptance(t *testing.T) {
	r, o, _ := nativeDesignFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := graphArtifact(t, o.Design, "w", "Parallel", "<p>main stays</p>")
	sub := o.Events.Subscribe()
	defer sub.Close()
	run, e := r.StartVariants(ctx, identity.User{ID: "u"}, a.Artifact.ID, VariantsRequest{Prompt: "Three private alternatives", Provider: ptr("fixture")})
	if e != nil || len(run.Turns) != 3 {
		t.Fatal(run, e)
	}
	seen := map[string]bool{}
	for _, turn := range run.Turns {
		final := nativeWaitDesign(t, ctx, r, a.Artifact.ID, turn.TurnID)
		if final.Status != "done" || final.SessionID == nil || final.VersionID == nil || seen[*final.SessionID] {
			t.Fatal(final)
		}
		seen[*final.SessionID] = true
	}
	for {
		event, e := sub.Recv(ctx)
		if e != nil {
			t.Fatal(e)
		}
		if ready, ok := event.(events.DesignVariantsReady); ok {
			if ready.RunID != run.RunID || ready.Failed != 0 || len(ready.VersionIDs) != 3 {
				t.Fatal(ready)
			}
			break
		}
	}
	// The ready event is emitted just before the controller releases its claim.
	for r.registry.busyOf(a.Artifact.ID) != nil {
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-time.After(time.Millisecond):
		}
	}
	fresh, e := o.Design.Store().RequireArtifact(ctx, a.Artifact.ID)
	if e != nil || *fresh.HeadVersionID != a.Version.ID {
		t.Fatal(fresh, e)
	}
	work, e := os.ReadFile(*o.Design.WorkFile(fresh))
	if e != nil || string(work) != "<p>main stays</p>" {
		t.Fatal(string(work), e)
	}
	runs, e := r.ListVariantRuns(ctx, identity.User{ID: "u"}, a.Artifact.ID)
	if e != nil || len(runs) != 1 || len(runs[0].Versions) != 3 || runs[0].Status != "ready" {
		t.Fatal(runs, e)
	}
	for _, version := range runs[0].Versions {
		b, e := o.Design.VersionBytes(ctx, version)
		if e != nil || !strings.Contains(string(b), "native-1") {
			t.Fatal(string(b), e)
		}
	}
	accepted, e := r.AcceptVariant(ctx, identity.User{ID: "u"}, a.Artifact.ID, runs[0].Versions[1].ID, false)
	if e != nil || len(accepted.RejectedVersionIDs) != 2 {
		t.Fatal(accepted, e)
	}
	work, e = os.ReadFile(*o.Design.WorkFile(accepted.Artifact))
	if e != nil || !strings.Contains(string(work), "native-1") {
		t.Fatal(string(work), e)
	}
}
