package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/automation"
	"otto/internal/workspaces"
	"testing"
)

// No due task or enabled agent is created; activation is a distinct boot gate.
func TestIntegratedAutomationSourceMounted(t *testing.T) {
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "mounted-automation-owner", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Mounted automation", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	scheduled := "/api/v1/workspaces/" + ws.ID + "/scheduled-tasks"
	status(t, call(t, f.app.handler, "GET", scheduled, "", "", nil), 401)
	w := call(t, f.app.handler, "POST", scheduled, `{"name":"private disabled scheduled","provider":"shell","prompt":"never run","enabled":false,"schedule":{"cadence":"interval","every_min":60},"destination":{"type":"none"}}`, token, nil)
	status(t, w, 200)
	var task automation.ScheduledTask
	if e = json.Unmarshal(w.Body.Bytes(), &task); e != nil || task.ID == "" {
		t.Fatal(w.Body.String(), e)
	}
	status(t, call(t, f.app.handler, "GET", scheduled, "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", "/api/v1/workspaces/"+ws.ID+"/goal-loops", "", token, nil), 200)
	status(t, call(t, f.app.handler, "DELETE", "/api/v1/scheduled-tasks/"+task.ID, "", token, nil), 200)
}
