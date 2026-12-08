package automation

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestGoalResearchWorkspaceUsesSourceSafeIDAndRetainsFiles(t *testing.T) {
	data := t.TempDir()
	for _, id := range []string{"01PRIVATE", "../escape", "a/b", "", "."} {
		loop := GoalLoop{ID: id, Config: GoalLoopConfig{Mode: "research"}}
		got, e := ProvisionGoalWorktree(context.Background(), data, loop)
		must(t, e)
		want := filepath.Join(data, "goal-loops", component(id), "work")
		if got.Path != want || got.Branch != "" || got.Base != "" {
			t.Fatal(got, want)
		}
		file := filepath.Join(got.Path, "private-note.md")
		must(t, os.WriteFile(file, []byte("retain research"), 0600))
		again, e := ProvisionGoalWorktree(context.Background(), data, loop)
		must(t, e)
		b, e := os.ReadFile(file)
		must(t, e)
		if again != got || string(b) != "retain research" {
			t.Fatal(again, string(b))
		}
	}
}
