package runwithotto

import (
	"context"
	"otto/internal/automation"
	"strings"
	"testing"
)

// Retains source run_goal_outcome's real-row four terminal outcomes. This tests
// the actual polling consumer, not an isolated enum predicate or fake Goal host.
func TestSourceRunGoalLoopOnlyAcceptsSuccessfulTerminalOutcome(t *testing.T) {
	r, _, _ := controlFixture(t)
	ctx := context.Background()
	r.goals = automation.NewGoalLoopsRepo(r.o.Service.o.Store)
	loop, e := r.goals.Create(ctx, automation.NewGoalLoop{WorkspaceID: "ws", Name: "Terminal outcome", RepoPath: t.TempDir(), Definition: automation.GoalLoopDefinition{Title: "Fixture", Objectives: []string{}, AcceptanceCriteria: []automation.AcceptanceCriterion{}, Constraints: []string{}, OutOfScope: []string{}}, Limits: automation.DefaultGoalLoopLimits(), Config: automation.DefaultGoalLoopConfig(), CreatedBy: "root"})
	if e != nil {
		t.Fatal(e)
	}
	for _, status := range []automation.GoalLoopStatus{automation.GoalSucceeded, automation.GoalFailed, automation.GoalStopped, automation.GoalExhausted} {
		if _, e := r.o.Service.o.Store.Writer.Exec(`UPDATE goal_loops SET status=?,branch='preserved-work' WHERE id=?`, status, loop.ID); e != nil {
			t.Fatal(e)
		}
		_, e := r.pollGoalLoop(ctx, loop.ID)
		if (e == nil) != (status == automation.GoalSucceeded) {
			t.Fatal(status, e)
		}
		if e != nil && !strings.Contains(e.Error(), string(status)) {
			t.Fatal(status, e)
		}
	}
}
