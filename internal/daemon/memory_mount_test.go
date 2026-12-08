package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/memory"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedMemorySourceHTTPMounted(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "mounted-memory-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Memory source fixture", t.TempDir(), owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	base := "/api/v1/workspaces/" + ws.ID + "/memories"
	status(t, call(t, f.app.handler, "GET", base, "", "", nil), 401)
	w := call(t, f.app.handler, "POST", base, `{"scope":"workspace","kind":"fact","title":"mounted","body":"actual shared Memory source","source_kind":"manual"}`, token, nil)
	status(t, w, 200)
	var m memory.Memory
	if e = json.Unmarshal(w.Body.Bytes(), &m); e != nil || m.ID == "" {
		t.Fatal(w.Body.String(), e)
	}
	status(t, call(t, f.app.handler, "GET", base+"/"+m.ID, "", token, nil), 200)
	status(t, call(t, f.app.handler, "POST", "/api/v1/workspaces/"+ws.ID+"/memory/search", `{"text":"shared Memory source"}`, token, nil), 200)
	status(t, call(t, f.app.handler, "DELETE", base+"/"+m.ID, "", token, nil), 204)
}
