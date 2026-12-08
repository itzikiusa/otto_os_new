package workflows

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestWorkflowSwarmNilHostRemainsExplicitlyUnsupported(t *testing.T) {
	s, store, _, _ := workflowService(t)
	if s.o.Swarm != nil {
		t.Fatal("nil host fixture accidentally bound Swarm")
	}
	_, _, e := s.executeSwarmTask(context.Background(), Node{Kind: "swarm_task", Params: json.RawMessage(`{"swarm_id":"unused","project_id":"unused"}`)}, nil)
	if e == nil || !strings.Contains(e.Error(), "unsupported workflow node kind in pure driver: swarm_task (actual Swarm repository unavailable)") {
		t.Fatal(e)
	}
	var tasks int
	if e = store.db.Reader.QueryRow(`SELECT COUNT(*) FROM swarm_tasks`).Scan(&tasks); e != nil || tasks != 0 {
		t.Fatal(tasks, e)
	}
}
