package sessionhttp

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"testing"
	"time"
)

func TestOwnerHTTPRejectsAllSourceCredentialKindsAndManagedROBeforeJSON(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	workspace, e := workspaces.New(f.store).Create(ctx, "Private owner auth", t.TempDir(), f.owner)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: workspace.ID, CreatedBy: f.owner, Kind: sessionmodel.Agent, Provider: "shell", Title: "Private", CWD: workspace.RootPath, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	mcp, e := f.auth.IssueMCPToken(ctx, f.owner, nil)
	if e != nil {
		t.Fatal(e)
	}
	share, _, e := f.auth.IssueShareToken(ctx, f.owner, row.ID, auth.Editor, 600, nil)
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := f.auth.IssueSessionAPIToken(ctx, f.owner, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	impersonation, e := f.auth.IssueImpersonationToken(ctx, f.other, f.owner, 5*time.Minute)
	if e != nil {
		t.Fatal(e)
	}
	path := "/api/v1/sessions/" + row.ID + "/room"
	request(t, f, "POST", path, "", `{"name":"Host"}`, 401)
	for _, token := range []string{f.otherToken, mcp, share, managed, impersonation} {
		request(t, f, "POST", path, token, `{"name":"Host"}`, 403)
	}
	request(t, f, "POST", path, managed, `{`, 403)
}
