package daemon

import (
	"context"
	"otto/internal/workspaces"
	"testing"
)

func TestIntegratedImproveSourceMounted(t *testing.T) {
	f := integrated(t, nil)
	owner, token := seedAccount(t, f, "mounted-improve-owner", true)
	ws, err := workspaces.New(f.store).Create(context.Background(), "Mounted Improve", t.TempDir(), owner.ID)
	if err != nil {
		t.Fatal(err)
	}
	base := "/api/v1/workspaces/" + ws.ID
	status(t, call(t, f.app.handler, "GET", base+"/self-improvement", "", "", nil), 401)
	status(t, call(t, f.app.handler, "GET", base+"/self-improvement", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", base+"/improvement/runs", "", token, nil), 200)
	status(t, call(t, f.app.handler, "GET", base+"/improvement/edits", "", token, nil), 200)
}
