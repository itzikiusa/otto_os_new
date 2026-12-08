package swarm

import (
	"encoding/json"
	"otto/internal/swarmrepo"
	"reflect"
	"strings"
	"testing"
)

func TestSourceWorkspaceNamesModesSkillsAndExactHelpers(t *testing.T) {
	p1, b1 := AgentWorktreeNames("swarm0000000001", "agent000000001", "proj000000000A")
	p2, b2 := AgentWorktreeNames("swarm0000000001", "agent000000001", "proj000000000B")
	if p1 == p2 || b1 == b2 || p1 == "wt" || !strings.HasPrefix(b1, "swarm/") || strings.HasPrefix(b1, "swarm/00000001/00000001/") {
		t.Fatal(p1, b1, p2, b2)
	}
	sw := swarmrepo.Swarm{ID: "s", Config: json.RawMessage(`{"skills":["team-a","shared"],"cwd_mode":"repo"}`)}
	ag := swarmrepo.SwarmAgent{ID: "a", Skills: json.RawMessage(`[{"name":"agent-c","must_use":true},{"name":"team-a"}]`)}
	pr := swarmrepo.SwarmProject{ID: "p", Skills: json.RawMessage(`[{"name":"proj-b"},{"name":"shared"}]`)}
	if got := ResolveSkills(sw, &pr, ag); !reflect.DeepEqual(got, []string{"team-a", "shared", "proj-b", "agent-c"}) {
		t.Fatal(got)
	}
	if CWDMode(sw, ag, true) != "worktree" || CWDMode(sw, ag, false) != "repo" {
		t.Fatal("global repo mode defeated code isolation")
	}
	ag.CWDMode = ptr("repo")
	if CWDMode(sw, ag, true) != "repo" {
		t.Fatal("per-agent opt out")
	}
	ag.CWDMode = ptr(" repo ")
	if CWDMode(sw, ag, true) != " repo " {
		t.Fatal("source returned mode must not trim")
	}
	for _, name := range HelperNames() {
		body, ok := HelperBody(name)
		if !ok || !strings.HasPrefix(body, "#!/bin/sh\n") {
			t.Fatal(name)
		}
	}
	for name, flags := range map[string][]string{"otto-product": {"--title", "--folder", "--kind"}, "otto-mockup": {"--title", "--format", "--folder"}} {
		body, _ := HelperBody(name)
		for _, flag := range flags {
			if !strings.Contains(body, "    "+flag+") ") {
				t.Fatal(name, flag)
			}
		}
		for _, piece := range []string{"--*) #", "exit 2", "-w '%{http_code}'", "exit 1 ;;"} {
			if !strings.Contains(body, piece) {
				t.Fatal(name, piece)
			}
		}
		if strings.Contains(body, ">/dev/null 2>&1") {
			t.Fatal("swallowed helper failure", name)
		}
	}
}
func TestSourceIdentityAndTurnPromptPreserveRolesAndOnePassData(t *testing.T) {
	sw := swarmrepo.Swarm{Name: "Team", Description: "mission"}
	agent := swarmrepo.SwarmAgent{Name: "Dev", Title: "Backend", Specialization: "Go", SoulMD: ptr("soul"), ScopeMD: "scope"}
	project := swarmrepo.SwarmProject{Name: "Project", Description: "description", GoalMD: ptr("goal")}
	task := swarmrepo.SwarmTask{Title: "Task", Description: "details"}
	identity := RenderIdentity(sw, agent, ptr("Lead"), []string{"QA"}, &project, &task)
	for _, piece := range []string{"# You are Dev — Backend", "**Team** agent swarm. Mission: mission", "## Who you are\nsoul", "## Your scope\nscope", "- You report to: Lead", "- Your reports: QA", "## Project: Project", "Goal:\ngoal", "## Your current task: Task", "./otto-post --kind idea"} {
		if !strings.Contains(identity, piece) {
			t.Fatal(piece, identity)
		}
	}
	output := "/private/{result_schema}.out"
	prompt := BuildTurnPrompt(agent, &task, true, ptr("standing"), []string{"board"}, output)
	for _, piece := range []string{"TASK: Task\ndetails", "STANDING DIRECTIVE: standing", "- board\n", "You are a LEADER.", output, "Writing that file is the last thing you do."} {
		if !strings.Contains(prompt, piece) {
			t.Fatal(piece, prompt)
		}
	}
	worker := BuildTurnPrompt(agent, nil, false, nil, nil, output)
	if !strings.Contains(worker, "./otto-product") || !strings.Contains(worker, "at most ONE handoff") || strings.Contains(worker, "You are a LEADER.") {
		t.Fatal(worker)
	}
}
