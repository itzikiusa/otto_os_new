package swarm

import (
	"embed"
	"encoding/json"
	"fmt"
	"strings"

	"otto/internal/swarmrepo"
)

//go:embed assets/helpers/*
var helperFiles embed.FS

func HelperNames() []string {
	return []string{"otto-post", "otto-product", "otto-mockup", "otto-discovery-report"}
}
func HelperBody(name string) (string, bool) {
	raw, e := helperFiles.ReadFile("assets/helpers/" + name)
	return string(raw), e == nil
}
func shortID(id string) string {
	if len(id) > 8 {
		return id[len(id)-8:]
	}
	return id
}
func AgentWorktreeNames(swarm, agent, project string) (string, string) {
	return "wt-" + shortID(project), "swarm/" + shortID(swarm) + "/" + shortID(agent) + "-" + shortID(project)
}
func IntegrationBranchName(swarm swarmrepo.Swarm, project swarmrepo.SwarmProject) string {
	if project.IntegrationBranch != nil && strings.TrimSpace(*project.IntegrationBranch) != "" {
		return *project.IntegrationBranch
	}
	return "swarm/" + shortID(swarm.ID) + "/" + shortID(project.ID) + "/int"
}
func CWDMode(swarm swarmrepo.Swarm, agent swarmrepo.SwarmAgent, hasRepo bool) string {
	if agent.CWDMode != nil && strings.TrimSpace(*agent.CWDMode) != "" {
		return *agent.CWDMode
	}
	if hasRepo {
		return "worktree"
	}
	var config map[string]json.RawMessage
	if json.Unmarshal(swarm.Config, &config) == nil {
		var mode string
		if json.Unmarshal(config["cwd_mode"], &mode) == nil && string(config["cwd_mode"]) != "null" {
			return mode
		}
	}
	return "scratch"
}
func ResolveSkills(swarm swarmrepo.Swarm, project *swarmrepo.SwarmProject, agent swarmrepo.SwarmAgent) []string {
	out := []string{}
	seen := map[string]struct{}{}
	add := func(raw json.RawMessage) {
		var entries []json.RawMessage
		if json.Unmarshal(raw, &entries) != nil {
			return
		}
		for _, entry := range entries {
			var name string
			if json.Unmarshal(entry, &name) != nil {
				var fields map[string]json.RawMessage
				if json.Unmarshal(entry, &fields) != nil || json.Unmarshal(fields["name"], &name) != nil {
					continue
				}
			}
			if name == "" {
				continue
			}
			if _, ok := seen[name]; !ok {
				out = append(out, name)
				seen[name] = struct{}{}
			}
		}
	}
	var config map[string]json.RawMessage
	if json.Unmarshal(swarm.Config, &config) == nil {
		add(config["skills"])
	}
	if project != nil {
		add(project.Skills)
	}
	add(agent.Skills)
	return out
}
func RenderIdentity(swarm swarmrepo.Swarm, agent swarmrepo.SwarmAgent, managerTitle *string, reports []string, project *swarmrepo.SwarmProject, task *swarmrepo.SwarmTask) string {
	var s strings.Builder
	fmt.Fprintf(&s, "# You are %s — %s\n\n", agent.Name, agent.Title)
	mission := swarm.Description
	if mission == "" {
		mission = "(not specified)"
	}
	fmt.Fprintf(&s, "You are a member of the **%s** agent swarm. Mission: %s\n\n", swarm.Name, mission)
	if agent.Specialization != "" {
		fmt.Fprintf(&s, "**Specialization:** %s\n\n", agent.Specialization)
	}
	if agent.SoulMD != nil && *agent.SoulMD != "" {
		fmt.Fprintf(&s, "## Who you are\n%s\n\n", *agent.SoulMD)
	}
	if agent.ScopeMD != "" {
		fmt.Fprintf(&s, "## Your scope\n%s\n\n", agent.ScopeMD)
	}
	s.WriteString("## Org\n")
	if managerTitle != nil {
		fmt.Fprintf(&s, "- You report to: %s\n", *managerTitle)
	} else {
		s.WriteString("- You are at the top of the org.\n")
	}
	if len(reports) != 0 {
		fmt.Fprintf(&s, "- Your reports: %s\n", strings.Join(reports, ", "))
	}
	s.WriteByte('\n')
	if project != nil {
		fmt.Fprintf(&s, "## Project: %s\n%s\n", project.Name, project.Description)
		if project.GoalMD != nil && *project.GoalMD != "" {
			fmt.Fprintf(&s, "\nGoal:\n%s\n", *project.GoalMD)
		}
		s.WriteByte('\n')
	}
	if task != nil {
		fmt.Fprintf(&s, "## Your current task: %s\n%s\n\n", task.Title, task.Description)
	}
	s.WriteString(prompt("identity_team_footer"))
	return s.String()
}
func BuildTurnPrompt(agent swarmrepo.SwarmAgent, task *swarmrepo.SwarmTask, isDelegation bool, directive *string, board []string, outFile string) string {
	var p strings.Builder
	fmt.Fprintf(&p, "You are %s (%s). Continue your work for the swarm.\n\n", agent.Name, agent.Title)
	if task != nil {
		fmt.Fprintf(&p, "TASK: %s\n%s\n\n", task.Title, task.Description)
	}
	if directive != nil && *directive != "" {
		fmt.Fprintf(&p, "STANDING DIRECTIVE: %s\n\n", *directive)
	}
	if len(board) > 0 {
		p.WriteString("RECENT TEAM BOARD (for context):\n")
		for _, m := range board {
			fmt.Fprintf(&p, "- %s\n", m)
		}
		p.WriteByte('\n')
	}
	if isDelegation {
		p.WriteString(prompt("turn_delegate"))
	} else {
		p.WriteString(prompt("turn_worker"))
	}
	p.WriteString(renderSourceFormat(prompt("turn_output"), map[string]string{"out_file": outFile, "": prompt("turn_result_schema")}))
	return p.String()
}
