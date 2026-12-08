package improve

import (
	"context"
	"strings"
	"testing"
)

func TestNarrativePublicEngineUsesManualTriggerAndOwnedAdmission(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{}`)
	calls := 0
	feedback := f.service(t, proposalFunc(func(c context.Context, p, w, v string) (Proposal, error) {
		calls++
		if !strings.Contains(p, "owned learning") || !strings.Contains(p, "story-test-cases") {
			t.Fatal(p)
		}
		return Proposal{RunSummary: "review learned"}, nil
	}))
	e, x := NewEngine(context.Background(), EngineOptions{Feedback: feedback})
	if x != nil {
		t.Fatal(x)
	}
	defer e.Close(context.Background())
	id, x := e.RunForNarrative(context.Background(), f.ws, "test-cases", "owned learning", []string{"story-test-cases"}, TriggerManual)
	if x != nil {
		t.Fatal(x)
	}
	row, x := e.repo.getRun(context.Background(), id)
	if x != nil || row.Trigger != "manual" || row.Status != "done" || calls == 0 {
		t.Fatal(row, calls, x)
	}
	if x = e.Close(context.Background()); x != nil {
		t.Fatal(x)
	}
	if _, x = e.RunForNarrative(context.Background(), f.ws, "test-cases", "", nil, TriggerManual); x == nil {
		t.Fatal("closed engine accepted narrative")
	}
}
