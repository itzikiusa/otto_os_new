package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"testing"
)

func TestSettingsIndependentPersonGatePrecedesReadOnlyAndJSON(t *testing.T) {
	f := integrated(t, nil)
	user, _ := seedAccount(t, f, "settings-gate-root", true)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Private settings", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Readonly source fixture", CWD: ws.RootPath, CreatedBy: user.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	token, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), user.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	read := call(t, f.app.handler, "GET", "/api/v1/settings", "", token, nil)
	if read.Code != 200 {
		t.Fatalf("source root agent retains ordinary read: %d %s", read.Code, read.Body.String())
	}
	for _, body := range []string{`{}`, `{`} {
		w := call(t, f.app.handler, "PUT", "/api/v1/settings", body, token, nil)
		want := "forbidden: an agent session's credential cannot administer Otto or decide a human approval — a person signed in to Otto must do this"
		if w.Code != 403 || jsonBody(t, w)["message"] != want {
			t.Fatalf("source human credential class must precede readonly/JSON: %d %s", w.Code, w.Body.String())
		}
	}
}
