package swarm

import (
	"context"
	"encoding/json"
	"log/slog"
	"strings"

	"otto/internal/orderedjson"
	"otto/internal/swarmrepo"
)

// InstantiatePreset performs the source best-effort two-pass expansion. Source
// row failures do not roll back other roster members or turn an unknown slug
// into a new preset; HTTP/runtime own authorization and activation separately.
func InstantiatePreset(ctx context.Context, repo *swarmrepo.Repository, swarm swarmrepo.Swarm, user, slug string, available []string, fallback string) error {
	var preset *presetDefinition
	for _, p := range parsePresets() {
		if p.Slug == slug {
			preset = &p
			break
		}
	}
	if preset == nil {
		slog.Warn("swarm preset not found", "slug", slug)
		return nil
	}
	config := append(json.RawMessage{}, swarm.Config...)
	if value, err := orderedjson.DecodeMaterialized(config); err == nil {
		if object, ok := value.(*orderedjson.Object); ok {
			object.Set("max_parallel_sessions", preset.MaxParallelSessions)
			if _, ok := object.Get("cwd_mode"); !ok {
				object.Set("cwd_mode", "scratch")
			}
			config, _ = orderedjson.Marshal(object)
		}
	}
	_, _ = repo.UpdateSwarmMaterializedConfig(ctx, swarm.ID, swarmrepo.SwarmPatch{Config: &config, MaxTotalRuns: &preset.MaxTotalRuns, MaxRuntimeSecs: &preset.MaxRuntimeSecs, MaxCostUSD: &preset.MaxCostUSD, MaxAttempts: preset.MaxAttempts})
	for i, p := range preset.Projects {
		_, _ = repo.CreateProject(ctx, swarmrepo.NewProject{SwarmID: swarm.ID, WorkspaceID: swarm.WorkspaceID, Name: p.Name, Description: p.Description, GoalMD: p.Goal, OrderIdx: int64(i), CreatedBy: user})
	}
	ids := map[string]string{}
	for i, a := range preset.Agents {
		skills := make([]map[string]any, 0, len(a.Skills))
		for _, s := range a.Skills {
			skills = append(skills, map[string]any{"name": s.Name, "must_use": s.MustUse})
		}
		raw, _ := json.Marshal(skills)
		var soul *string
		if strings.TrimSpace(a.Soul) != "" {
			v := a.Soul
			soul = &v
		}
		var schedule *json.RawMessage
		if a.Schedule != nil {
			v, e := json.Marshal(a.Schedule)
			if e != nil {
				return e
			}
			r := json.RawMessage(v)
			schedule = &r
		}
		created, e := repo.CreateAgent(ctx, swarmrepo.NewAgent{SwarmID: swarm.ID, WorkspaceID: swarm.WorkspaceID, Name: a.Name, Title: a.Title, Provider: mapProvider(a.Provider, available, fallback), SoulMD: soul, Specialization: a.Specialization, ScopeMD: a.Scope, Skills: raw, Schedule: schedule, Avatar: a.Avatar, OrderIdx: int64(i), CreatedBy: user})
		if e != nil {
			slog.Warn("swarm preset agent creation failed", "key", a.Key, "error", e)
			continue
		}
		ids[a.Key] = created.ID
	}
	for _, a := range preset.Agents {
		id, ok := ids[a.Key]
		if !ok || a.ReportsTo == nil {
			continue
		}
		manager, ok := ids[*a.ReportsTo]
		if !ok {
			continue
		}
		p := &manager
		_, _ = repo.UpdateAgent(ctx, id, swarmrepo.AgentPatch{ReportsTo: &p})
	}
	return nil
}
