package product

import (
	"context"
	"otto/internal/swarmrepo"
	"testing"
)

func TestDiscoverySeederActualClosedPlannerFallsBackFourSourceTasks(t *testing.T) {
	_, _, seeder, _ := taskSeederFixture(t)
	project := swarmrepo.SwarmProject{ID: "discovery-project", SwarmID: "swarm", WorkspaceID: "ws", Name: "Investigate"}
	tasks := seeder.SeedDiscoveryTasks(context.Background(), project, "user", "source discovery brief")
	titles := []string{"Map affected services & data flow", "Identify integration & contract risks", "Review prior art & similar work", "Compile open questions for stakeholders"}
	if len(tasks) != 4 {
		t.Fatal(tasks)
	}
	for i, task := range tasks {
		if task.Title != titles[i] || task.Status != "todo" || task.Priority != "medium" || task.OrderIdx != int64(i) || string(task.Labels) != `["product"]` || task.CreatedBy != "user" {
			t.Fatal(task)
		}
		row, e := seeder.options.Swarms.GetTask(context.Background(), task.ID)
		if e != nil || row.Description != task.Description {
			t.Fatal(row, e)
		}
	}
}
