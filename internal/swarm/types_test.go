package swarm

import (
	"encoding/json"
	"testing"
)

func TestRequestSourceNullableDefaultAndSequenceSemantics(t *testing.T) {
	var create CreateSwarmReq
	if e := json.Unmarshal([]byte(`["mission"]`), &create); e != nil || create.Name != "mission" || create.MaxTotalRuns != nil {
		t.Fatal(create, e)
	}
	var update UpdateSwarmReq
	if e := json.Unmarshal([]byte(`{"max_total_runs":null,"max_cost_usd":0,"config":null}`), &update); e != nil || update.MaxTotalRuns == nil || *update.MaxTotalRuns != nil || update.MaxRuntimeSecs != nil || update.Config != nil || update.MaxCostUSD == nil || **update.MaxCostUSD != 0 {
		t.Fatal(update, e)
	}
	for _, raw := range []string{`{}`, `{"name":null}`, `{"name":"one","name":"two"}`, `{"name":"one","max_total_runs":1.0}`, `{"name":"\ud800"}`} {
		if e := json.Unmarshal([]byte(raw), &create); e == nil {
			t.Fatal("accepted", raw)
		}
	}
	if e := json.Unmarshal([]byte(`{"name":"one","unknown":"\ud800"}`), &create); e != nil {
		t.Fatal("unknown field must use IgnoredAny", e)
	}
	var task UpdateTaskReq
	if e := json.Unmarshal([]byte(`{"assignee_agent_id":null}`), &task); e != nil || task.AssigneeAgentID == nil || *task.AssigneeAgentID != nil {
		t.Fatal(task, e)
	}
	var agent UpdateAgentReq
	if e := json.Unmarshal([]byte(`{"schedule":null,"model":null}`), &agent); e != nil || agent.Schedule == nil || *agent.Schedule != nil || agent.Model != nil {
		t.Fatal(agent, e)
	}
	var project UpdateProjectReq
	if e := json.Unmarshal([]byte(`{"repo_path":null,"goal_md":null}`), &project); e != nil || project.RepoPath == nil || *project.RepoPath != nil || project.GoalMD != nil {
		t.Fatal(project, e)
	}
	var post PostMessageReq
	if e := json.Unmarshal([]byte(`[null,null,null,null,"human"]`), &post); e != nil || post.Body != "human" {
		t.Fatal(post, e)
	}
}
