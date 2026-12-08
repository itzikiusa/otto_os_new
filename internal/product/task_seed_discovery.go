package product

import (
	"context"
	"log/slog"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"time"
)

// SeedDiscoveryTasks uses the host's existing planner and persistence path. The
// source discovery fallback is intentionally different from implementation
// planning: investigation always has its four fixed tasks after planner failure.
func (s *TaskSeeder) SeedDiscoveryTasks(ctx context.Context, project swarmrepo.SwarmProject, user, brief string) []swarmrepo.SwarmTask {
	agents, _ := s.options.Swarms.ListAgents(ctx, project.SwarmID)
	presets := []swarm.PresetAgent{}
	for _, a := range agents {
		presets = append(presets, swarm.PresetAgent{Key: a.ID, Name: a.Name, Title: a.Title, Provider: a.Provider, Specialization: a.Specialization})
	}
	prompt := swarm.DiscoveryPlannerPrompt(project.Name, brief, presets, "")
	cwd := s.PlannerCWD(project)
	model := "haiku"
	reply, e := s.options.Orchestrator.RunAgent(ctx, prompt, cwd, &model, 150*time.Second)
	parsed := []ParsedTask{}
	if e != nil {
		slog.Warn("product_swarm: discovery planner run_agent failed", "error", e)
	} else {
		parsed = ParseDiscoveryTasks(reply)
	}
	if len(parsed) == 0 {
		parsed = []ParsedTask{
			{"Map affected services & data flow", "Identify the services, modules and files this story touches and how data flows between them."},
			{"Identify integration & contract risks", "Surface the APIs, schemas and contracts involved and the risks of changing them."},
			{"Review prior art & similar work", "Find similar features/changes already in the codebase that inform the approach."},
			{"Compile open questions for stakeholders", "List the unknowns and decisions a stakeholder must resolve before implementation."},
		}
	}
	return s.createTasks(ctx, project, user, parsed)
}
