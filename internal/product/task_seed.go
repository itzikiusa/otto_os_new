package product

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"otto/internal/events"
	"otto/internal/orchestrator"
	"otto/internal/productrepo"
	"otto/internal/state"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"path/filepath"
	"time"
)

type TaskSeederOptions struct {
	PlannerPaths  *PlannerPaths
	Store         *state.Store
	Repository    *productrepo.Repository
	Swarms        *swarmrepo.Repository
	Orchestrator  *orchestrator.Orchestrator
	Events        *events.Bus
	Home, TempDir string
}

// TaskSeeder is synchronous and borrows all host owners; the caller admits and
// joins its operation before closing the actual orchestrator or database.
type TaskSeeder struct{ options TaskSeederOptions }

func NewTaskSeeder(options TaskSeederOptions) (*TaskSeeder, error) {
	if options.Store == nil || options.Repository == nil || !options.Repository.UsesStore(options.Store) || options.Swarms == nil || !options.Swarms.UsesStore(options.Store) || options.Orchestrator == nil || options.Events == nil {
		return nil, errors.New("product task seeder requires actual shared store, repositories, orchestrator and events")
	}
	if !filepath.IsAbs(options.Home) || !filepath.IsAbs(options.TempDir) {
		return nil, errors.New("product task seeder requires host-resolved absolute home and temp directory")
	}
	options.PlannerPaths = clonePlannerPaths(options.PlannerPaths)
	return &TaskSeeder{options: options}, nil
}
func (s *TaskSeeder) SeedTasks(ctx context.Context, project swarmrepo.SwarmProject, user, goal string) []swarmrepo.SwarmTask {
	if project.StoryID != nil {
		plan, e := s.options.Repository.LatestPlanVersion(ctx, *project.StoryID)
		if e == nil && plan != nil {
			parsed := ParsePlanTasks(plan.BodyMD)
			if len(parsed) > 0 {
				return s.createTasks(ctx, project, user, parsed)
			}
		}
	}
	agents, e := s.options.Swarms.ListAgents(ctx, project.SwarmID)
	if e != nil {
		agents = nil
	}
	presets := []swarm.PresetAgent{}
	for _, a := range agents {
		presets = append(presets, swarm.PresetAgent{Key: a.ID, Name: a.Name, Title: a.Title, Provider: a.Provider, Specialization: a.Specialization})
	}
	prompt := swarm.PlannerPrompt(project.Name, goal, presets, "")
	cwd := s.PlannerCWD(project)
	model := "haiku"
	reply, e := s.options.Orchestrator.RunAgent(ctx, prompt, cwd, &model, 150*time.Second)
	if e != nil {
		slog.Warn("product_swarm: planner run_agent failed", "error", e)
		return []swarmrepo.SwarmTask{}
	}
	return s.createTasks(ctx, project, user, ParsePlannerTasks(reply))
}
func (s *TaskSeeder) createTasks(ctx context.Context, project swarmrepo.SwarmProject, user string, parsed []ParsedTask) []swarmrepo.SwarmTask {
	created := []swarmrepo.SwarmTask{}
	for i, t := range parsed {
		task, e := s.options.Swarms.CreateTask(ctx, swarmrepo.NewTask{ProjectID: project.ID, SwarmID: project.SwarmID, WorkspaceID: project.WorkspaceID, Title: t.Title, Description: t.Description, Status: "todo", Priority: "medium", DependsOn: json.RawMessage(`[]`), Labels: json.RawMessage(`["product"]`), OrderIdx: int64(i), CreatedBy: user})
		if e != nil {
			slog.Warn("product_swarm: create_task", "error", e)
			continue
		}
		raw, e := json.Marshal(task)
		if e != nil {
			raw = []byte(`{}`)
		}
		_, _ = s.options.Events.Publish(events.SwarmTaskUpdated{WorkspaceID: project.WorkspaceID, SwarmID: project.SwarmID, ProjectID: project.ID, Task: raw})
		created = append(created, task)
	}
	return created
}
