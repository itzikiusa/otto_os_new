package swarm

import (
	"context"
	"encoding/json"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"path/filepath"
	"testing"
)

func presetRepository(t *testing.T) (*state.Store, *swarmrepo.Repository, swarmrepo.Swarm) {
	t.Helper()
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	r := swarmrepo.New(s)
	row, e := r.CreateSwarm(ctx, swarmrepo.NewSwarm{WorkspaceID: "w", Name: "private", Config: json.RawMessage(`{"retained":true,"cwd_mode":"shared"}`), CreatedBy: "u"})
	if e != nil {
		t.Fatal(e)
	}
	return s, r, row
}
func TestInstantiateSourcePresetWritesRealRosterAndManagerLinks(t *testing.T) {
	_, r, row := presetRepository(t)
	ctx := context.Background()
	if e := InstantiatePreset(ctx, r, row, "u", "engineering-squad", []string{"codex"}, "private-default"); e != nil {
		t.Fatal(e)
	}
	stored, e := r.GetSwarm(ctx, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	var config map[string]any
	if e = json.Unmarshal(stored.Config, &config); e != nil {
		t.Fatal(e)
	}
	if config["retained"] != true || config["cwd_mode"] != "shared" || config["max_parallel_sessions"] != float64(4) || stored.MaxTotalRuns == nil || *stored.MaxTotalRuns != 3000 || stored.MaxRuntimeSecs == nil || *stored.MaxRuntimeSecs != 14400 || stored.MaxAttempts != 3 {
		t.Fatal(stored, config)
	}
	projects, e := r.ListProjects(ctx, row.ID)
	if e != nil || len(projects) != 1 || projects[0].Name != "Delivery" || projects[0].RepoPath != nil {
		t.Fatal(projects, e)
	}
	agents, e := r.ListAgents(ctx, row.ID)
	if e != nil || len(agents) != 8 {
		t.Fatal(agents, e)
	}
	byID := map[string]swarmrepo.SwarmAgent{}
	for _, a := range agents {
		byID[a.ID] = a
		if a.CreatedBy != "u" || a.SoulName != nil || a.Model != nil || a.CWDMode != nil {
			t.Fatal(a)
		}
	}
	definitions := parsePresets()
	var p presetDefinition
	for _, v := range definitions {
		if v.Slug == "engineering-squad" {
			p = v
		}
	}
	for i, a := range agents {
		def := p.Agents[i]
		if a.Name != def.Name || a.OrderIdx != int64(i) || a.Provider != mapProvider(def.Provider, []string{"codex"}, "private-default") {
			t.Fatal(a, def)
		}
		if def.ReportsTo != nil {
			manager := byID[*a.ReportsTo]
			found := ""
			for _, v := range p.Agents {
				if v.Key == *def.ReportsTo {
					found = v.Name
				}
			}
			if manager.Name != found {
				t.Fatal("reporting link", a)
			}
		}
	}
	before := string(stored.Config)
	if e = InstantiatePreset(ctx, r, stored, "u", "missing", nil, ""); e != nil {
		t.Fatal(e)
	}
	after, e := r.GetSwarm(ctx, row.ID)
	if e != nil || string(after.Config) != before {
		t.Fatal("unknown preset mutated", e)
	}
}
func TestPresetContinuesActualFailedRowsAndRetainsNonObjectConfig(t *testing.T) {
	s, r, row := presetRepository(t)
	ctx := context.Background()
	if _, e := s.Writer.Exec(`CREATE TRIGGER reject_first_preset_agent BEFORE INSERT ON swarm_agents WHEN NEW.order_idx=0 BEGIN SELECT RAISE(ABORT,'private fixture rejection'); END`); e != nil {
		t.Fatal(e)
	}
	raw := json.RawMessage(`[]`)
	var e error
	row, e = r.UpdateSwarm(ctx, row.ID, swarmrepo.SwarmPatch{Config: &raw})
	if e != nil {
		t.Fatal(e)
	}
	if e = InstantiatePreset(ctx, r, row, "u", "engineering-squad", nil, "fallback"); e != nil {
		t.Fatal(e)
	}
	agents, e := r.ListAgents(ctx, row.ID)
	if e != nil || len(agents) != 7 {
		t.Fatal(len(agents), e)
	}
	stored, e := r.GetSwarm(ctx, row.ID)
	if e != nil || string(stored.Config) != "[]" {
		t.Fatal(stored, e)
	}
	for _, a := range agents {
		if a.ReportsTo != nil {
			var found bool
			for _, b := range agents {
				found = found || b.ID == *a.ReportsTo
			}
			if !found {
				t.Fatal("dangling failed manager link")
			}
		}
	}
}
