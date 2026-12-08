package daemon

import (
	"context"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"testing"
)

func TestSettingsIndependentPersonGatePrecedesShareScope(t *testing.T) {
	f := integrated(t, nil)
	user, _ := seedAccount(t, f, "settings-scope-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private settings scope", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Share source fixture", CWD: ws.RootPath, CreatedBy: user.ID})
	if e != nil {
		t.Fatal(e)
	}
	token, _, e := auth.New(f.store).IssueShareToken(context.Background(), user.ID, row.ID, auth.Viewer, 60, nil)
	if e != nil {
		t.Fatal(e)
	}
	read := call(t, f.app.handler, "GET", "/api/v1/settings", "", token, nil)
	if read.Code != 403 || jsonBody(t, read)["message"] != "forbidden: share token is scoped to a single session" {
		t.Fatalf("source ordinary scoped read refusal: %d %s", read.Code, read.Body.String())
	}
	for _, body := range []string{`{}`, `{`} {
		w := call(t, f.app.handler, "PUT", "/api/v1/settings", body, token, nil)
		want := "forbidden: an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"
		if w.Code != 403 || jsonBody(t, w)["message"] != want {
			t.Fatalf("source admin credential gate precedes share scope/JSON: %d %s", w.Code, w.Body.String())
		}
	}
}
