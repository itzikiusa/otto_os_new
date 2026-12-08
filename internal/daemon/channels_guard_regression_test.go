package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"strings"
	"testing"
)

func TestDaemonChannelsSourceDynamicTestChannelAdmin(t *testing.T) {
	f := newChannelsHostFixture(t, true)
	s, e := sessionsrepo.New(f.boot.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: f.workspace, Kind: sessionmodel.Agent, Provider: "claude", CreatedBy: f.root.ID, CWD: t.TempDir(), Meta: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	token, _, e := auth.New(f.boot.store).IssueShareToken(context.Background(), f.root.ID, s.ID, auth.Viewer, 3600, nil)
	if e != nil {
		t.Fatal(e)
	}
	// Source route_class sees the independently matched /{channel} template:
	// literal channel text "test" does not turn PUT/DELETE into /{channel}/test.
	for _, method := range []string{"PUT", "DELETE"} {
		w := call(t, f.handler, method, "/api/v1/workspaces/"+f.workspace+"/integrations/test", "{", token, nil)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "cannot administer Otto") {
			t.Fatalf("%s source Admin credential gate=%d %s", method, w.Code, w.Body.String())
		}
	}
}
