package daemon

import (
	"encoding/json"
	"otto/internal/access"
	"otto/internal/assistantrepo"
	"testing"
)

// Root executes this staged application test before/after actual mounting. It
// must see real auth/typed handlers, rather than SPA fallback or probe stubs.
func TestIntegratedAssistantAndPersonalAgentsActualMount(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	_, token := seedAccount(t, f, "private-mounted-assistant-root", true)
	for _, path := range []string{"/api/v1/assistant/threads", "/api/v1/workspaces/scratch/personal-agents"} {
		status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
		status(t, call(t, f.app.handler, "GET", path, "", token, nil), 200)
	}
	w := call(t, f.app.handler, "POST", "/api/v1/assistant/threads", `{"title":"private mounted thread"}`, token, nil)
	status(t, w, 200)
	var row assistantrepo.Thread
	if e := json.Unmarshal(w.Body.Bytes(), &row); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/assistant/threads/"+row.ID, "", token, nil), 200)
	viewer, viewToken := seedAccount(t, f, "private-mounted-assistant-viewer", false)
	if e := f.app.grants.SetGrants(t.Context(), viewer.ID, []access.Grant{{Feature: access.Agents, Capability: access.View}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "GET", "/api/v1/assistant/threads", "", viewToken, nil), 200)
	w = call(t, f.app.handler, "HEAD", "/api/v1/assistant/threads", "", viewToken, nil)
	status(t, w, 403)
	if w.Body.Len() != 0 {
		t.Fatal("source HEAD requires Edit, empty body", w.Body.String())
	}
	status(t, call(t, f.app.handler, "POST", "/api/v1/assistant/route/preview", `{"text":"private question"}`, viewToken, nil), 200)
}
