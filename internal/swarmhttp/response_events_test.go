package swarmhttp

import (
	"otto/internal/events"
	"otto/internal/swarm"
	"otto/internal/swarmrepo"
	"strings"
	"testing"
)

func TestSwarmGoalEventRetainsSourceTypedFloatKind(t *testing.T) {
	w := httpFixture(t)
	team := decodeResponse[swarm.SwarmDetail](t, w.request(t, "POST", "/api/v1/workspaces/"+w.workspace.ID+"/swarm/swarms", `{"name":"Event source"}`, w.root), 200)
	project := decodeResponse[swarmrepo.SwarmProject](t, w.request(t, "POST", "/api/v1/swarm/swarms/"+team.ID+"/projects", `{"name":"Event project"}`, w.root), 200)
	sub := w.options.Runtime.Bindings().Events.Subscribe()
	defer sub.Close()
	decodeResponse[swarmrepo.SwarmGoal](t, w.request(t, "POST", "/api/v1/swarm/projects/"+project.ID+"/goals", `{"title":"Typed goal","target_value":1.0}`, w.root), 200)
	event, e := sub.TryRecv()
	if e != nil {
		t.Fatal(e)
	}
	goal, ok := event.(events.SwarmGoalUpdated)
	if !ok || !strings.Contains(string(goal.Goal), `"target_value":1.0`) {
		t.Fatal("source to_value preserves f64 kind", event)
	}
}
