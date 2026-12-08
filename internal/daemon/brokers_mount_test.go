package daemon

import (
	"context"
	"otto/internal/workspaces"
	"testing"
)

func TestApplicationMountsConcreteBrokers(t *testing.T) {
	t.Parallel()
	f := integrated(t, nil)
	root, token := seedAccount(t, f, "broker-mount-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Broker fixture", t.TempDir(), root.ID)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/workspaces/" + ws.ID + "/brokers/clusters"
	status(t, call(t, f.app.handler, "GET", path, "", "", nil), 401)
	response := call(t, f.app.handler, "GET", path, "", token, nil)
	status(t, response, 200)
	if response.Body.String() != "[]" {
		t.Fatal("fresh concrete broker repository", response.Body.String())
	}
}
