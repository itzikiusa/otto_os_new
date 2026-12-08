package swarmhttp

import (
	"encoding/json"
	"strings"

	"otto/internal/swarm"
	"otto/internal/swarmrepo"
)

func norm(value *string) string {
	if value == nil {
		return ""
	}
	return strings.TrimSpace(*value)
}
func stringField(raw json.RawMessage, key string) *string {
	var fields map[string]json.RawMessage
	if json.Unmarshal(raw, &fields) != nil {
		return nil
	}
	var value string
	if string(fields[key]) == "null" || json.Unmarshal(fields[key], &value) != nil {
		return nil
	}
	return &value
}
func scheduleDirective(raw *json.RawMessage) string {
	if raw == nil {
		return ""
	}
	return norm(stringField(*raw, "directive"))
}

// PC-2 is separate from workspace Editor: authoring an agent's identity needs
// its swarm creator or workspace Admin. A library soul pick on hire is source
// catalogue selection; changing a hired agent's soul_name is an identity edit.
func hireIdentityFields(row swarmrepo.Swarm, req swarm.CreateAgentReq) []string {
	out := []string{}
	if norm(req.ScopeMD) != "" || norm(req.Specialization) != "" {
		out = append(out, "prompt")
	}
	if norm(req.SoulMD) != "" {
		out = append(out, "soul")
	}
	if configured := norm(stringField(row.Config, "provider")); configured != "" && norm(&req.Provider) != configured {
		out = append(out, "provider")
	}
	if model := norm(req.Model); model != "" && model != norm(stringField(row.Config, "model")) {
		out = append(out, "model")
	}
	if cwd := norm(req.CWDMode); cwd != "" && cwd != norm(stringField(row.Config, "cwd_mode")) {
		out = append(out, "cwd")
	}
	if scheduleDirective(req.Schedule) != "" {
		out = append(out, "schedule directive")
	}
	return out
}
func identityChanges(agent swarmrepo.SwarmAgent, req swarm.UpdateAgentReq) []string {
	differs := func(next, current *string) bool { return next != nil && norm(next) != norm(current) }
	out := []string{}
	if differs(req.ScopeMD, &agent.ScopeMD) || differs(req.Specialization, &agent.Specialization) {
		out = append(out, "prompt")
	}
	if differs(req.SoulMD, agent.SoulMD) || differs(req.SoulName, agent.SoulName) {
		out = append(out, "soul")
	}
	if differs(req.Provider, &agent.Provider) {
		out = append(out, "provider")
	}
	if differs(req.Model, agent.Model) {
		out = append(out, "model")
	}
	if differs(req.CWDMode, agent.CWDMode) {
		out = append(out, "cwd")
	}
	if req.Schedule != nil {
		next := scheduleDirective(*req.Schedule)
		if next != "" && next != scheduleDirective(agent.Schedule) {
			out = append(out, "schedule directive")
		}
	}
	return out
}
