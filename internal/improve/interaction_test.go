package improve

import (
	"context"
	"errors"
	"testing"
)

var _ interface {
	EvolveInteraction(context.Context, string) *string
} = (*Engine)(nil)

func TestSourceChannelNothingChangedIsSilent(t *testing.T) {
	t.Parallel()
	for _, edits := range [][]Edit{nil, {{TargetRef: "x", Status: EditRejected}}} {
		if got := SummarizeInteractionEdits(edits); got != nil {
			t.Fatal(*got)
		}
	}
}
func TestSourceChannelAppliedEditsCollapseDuplicateTargets(t *testing.T) {
	t.Parallel()
	got := SummarizeInteractionEdits([]Edit{{TargetRef: "frb-grant-failure", Status: EditApplied}, {TargetRef: "frb-grant-failure", Status: EditApplied}, {TargetRef: "MEMORY.md", Status: EditApplied}})
	if got == nil || *got != "🛠️ Self-improvement: updated skill `frb-grant-failure`, memory `MEMORY.md`" {
		t.Fatal(got)
	}
}
func TestSourceChannelPendingOnlySaysAwaitingApproval(t *testing.T) {
	t.Parallel()
	got := SummarizeInteractionEdits([]Edit{{TargetRef: "a", Status: EditPending}, {TargetRef: "b", Status: EditPending}})
	if got == nil || *got != "🛠️ Self-improvement: 2 changes proposed, awaiting approval" {
		t.Fatal(got)
	}
	got = SummarizeInteractionEdits([]Edit{{TargetRef: "a", Status: EditPending}})
	if got == nil || *got != "🛠️ Self-improvement: 1 change proposed, awaiting approval" {
		t.Fatal(got)
	}
}
func TestSourceChannelAppliedPlusPendingNotesBoth(t *testing.T) {
	t.Parallel()
	got := SummarizeInteractionEdits([]Edit{{TargetRef: "router", Status: EditApplied}, {TargetRef: "risky", Status: EditPending}})
	if got == nil || *got != "🛠️ Self-improvement: updated skill `router` · 1 more awaiting approval" {
		t.Fatal(got)
	}
}
func TestChannelInteractionActualEnabledGateQuietFailuresAndDurableDedup(t *testing.T) {
	t.Parallel()
	calls := 0
	e, f := evolveEngine(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		calls++
		if calls == 1 {
			return Proposal{}, errors.New("private provider failure")
		}
		return Proposal{RunSummary: "learned", Edits: []ProposedEdit{{TargetType: Skill, TargetRef: "router", Kind: Add, Risk: Low, Patch: EditPatch{After: "Source useful rule"}}}}, nil
	}))
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "prompt", "intentional correction")
	if got := e.EvolveInteraction(context.Background(), s.ID); got != nil || calls != 0 {
		t.Fatal(got, calls)
	}
	if _, err := f.s.Writer.Exec(`UPDATE workspaces SET settings_json='{"self_improvement":{"enabled":true}}' WHERE id=?`, f.ws); err != nil {
		t.Fatal(err)
	}
	if got := e.EvolveInteraction(context.Background(), s.ID); got != nil || calls != 1 {
		t.Fatal(got, calls)
	}
	got := e.EvolveInteraction(context.Background(), s.ID)
	if got == nil || *got != "🛠️ Self-improvement: 1 change proposed, awaiting approval" || calls != 2 {
		t.Fatal(got, calls)
	}
	if got := e.EvolveInteraction(context.Background(), s.ID); got != nil || calls != 2 {
		t.Fatal(got, calls)
	}
	if got := e.EvolveInteraction(context.Background(), "missing"); got != nil {
		t.Fatal(got)
	}
	if err := e.Close(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := e.EvolveInteraction(context.Background(), s.ID); got != nil {
		t.Fatal(got)
	}
}
