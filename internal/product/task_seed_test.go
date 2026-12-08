package product

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"path/filepath"
	"testing"
)

func taskSeederFixture(t *testing.T) (*state.Store, *productrepo.Repository, *TaskSeeder, *events.Bus) {
	t.Helper()
	ctx := context.Background()
	db, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { db.Close() })
	repo := productrepo.New(db)
	bus, e := events.NewBus(32)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(bus.Close)
	home := t.TempDir()
	runner, e := orchestrator.NewRunner(orchestrator.RunnerOptions{Binary: filepath.Join(home, "never-launched"), Home: home, Lifecycle: ctx})
	if e != nil {
		t.Fatal(e)
	}
	// A closed, real runner prevents native execution even if the stored-plan
	// route is accidentally bypassed. Positive task writes prove no fallback.
	runner.Close()
	seeder, e := NewTaskSeeder(TaskSeederOptions{Store: db, Repository: repo, Swarms: swarmrepo.New(db), Orchestrator: orchestrator.NewOrchestrator(runner), Events: bus, Home: home, TempDir: t.TempDir()})
	if e != nil {
		t.Fatal(e)
	}
	return db, repo, seeder, bus
}
func TestTaskSeederUsesActualSavedPlanWritesSourceFieldsAndEvents(t *testing.T) {
	_, repo, seeder, bus := taskSeederFixture(t)
	ctx := context.Background()
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", SourceKind: "draft", Stage: "draft", TreeKind: "story", CreatedBy: "user"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "plan", BodyMD: "### Task 1: First\nFirst body\n### Task 2: Second\nSecond body", CreatedBy: "user"}); e != nil {
		t.Fatal(e)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	project := swarmrepo.SwarmProject{ID: "project", SwarmID: "swarm", WorkspaceID: "ws", Name: "Project", StoryID: &story.ID}
	tasks := seeder.SeedTasks(ctx, project, "user", "goal")
	if len(tasks) != 2 {
		t.Fatal(tasks)
	}
	for i, task := range tasks {
		if task.ProjectID != "project" || task.SwarmID != "swarm" || task.WorkspaceID != "ws" || task.Status != "todo" || task.Priority != "medium" || task.OrderIdx != int64(i) || task.CreatedBy != "user" || task.AssigneeAgentID != nil || task.ParentTaskID != nil || string(task.DependsOn) != "[]" || string(task.Labels) != `["product"]` {
			t.Fatal(task)
		}
		stored, e := seeder.options.Swarms.GetTask(ctx, task.ID)
		if e != nil || stored.Title != task.Title {
			t.Fatal(stored, e)
		}
		event, e := sub.TryRecv()
		if e != nil {
			t.Fatal(e)
		}
		v, ok := event.(events.SwarmTaskUpdated)
		if !ok || v.WorkspaceID != "ws" || v.ProjectID != "project" || v.SwarmID != "swarm" {
			t.Fatal(event)
		}
		var body map[string]any
		if json.Unmarshal(v.Task, &body) != nil || body["id"] != task.ID {
			t.Fatal(string(v.Task))
		}
	}
	if tasks[0].Title != "First" || tasks[0].Description != "First body" || tasks[1].Title != "Second" {
		t.Fatal(tasks)
	}
}
func TestTaskSeederContinuesAfterOneActualInsertFailure(t *testing.T) {
	db, repo, seeder, _ := taskSeederFixture(t)
	ctx := context.Background()
	story, e := repo.CreateStory(ctx, productrepo.NewStory{WorkspaceID: "ws", TreeKind: "story"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = repo.AddVersion(ctx, productrepo.NewVersion{StoryID: story.ID, Kind: "plan", BodyMD: "## First\na\n## Blocked\nb\n## Last\nc"}); e != nil {
		t.Fatal(e)
	}
	if _, e = db.Writer.Exec(`CREATE TRIGGER block_task BEFORE INSERT ON swarm_tasks WHEN NEW.title='Blocked' BEGIN SELECT RAISE(ABORT,'owned blocked insert'); END`); e != nil {
		t.Fatal(e)
	}
	tasks := seeder.SeedTasks(ctx, swarmrepo.SwarmProject{ID: "project", SwarmID: "swarm", WorkspaceID: "ws", StoryID: &story.ID}, "user", "goal")
	if len(tasks) != 2 || tasks[0].Title != "First" || tasks[1].Title != "Last" || tasks[1].OrderIdx != 2 {
		t.Fatal(tasks)
	}
}
func TestTaskSeederPlannerFailureReturnsNoInventedTasksAndBorrowedOwner(t *testing.T) {
	db, repo, seeder, _ := taskSeederFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if tasks := seeder.SeedTasks(ctx, swarmrepo.SwarmProject{ID: "p", SwarmID: "s"}, "u", "goal"); len(tasks) != 0 {
		t.Fatal(tasks)
	}
	// A real closed runner rejects admission before any process attempt.
	if tasks := seeder.SeedTasks(context.Background(), swarmrepo.SwarmProject{ID: "p", SwarmID: "s"}, "u", "goal"); len(tasks) != 0 {
		t.Fatal(tasks)
	}
	if !repo.UsesStore(db) {
		t.Fatal("foreign product authority")
	}
	other, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "other.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	opts := seeder.options
	opts.Swarms = swarmrepo.New(other)
	if _, e = NewTaskSeeder(opts); e == nil {
		t.Fatal("mixed authority accepted")
	}
}
