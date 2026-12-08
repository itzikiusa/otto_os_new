package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/access"
	"otto/internal/auth"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"strings"
	"testing"
)

func TestSettingsMethodFallbackProtectedRouter(t *testing.T) {
	f := integrated(t, nil)
	user, token := seedAccount(t, f, "method-root", true)
	_, ordinary := seedAccount(t, f, "method-ordinary", false)
	ws, e := workspaces.New(f.store).Create(context.Background(), "Method control", t.TempDir(), user.ID)
	if e != nil {
		t.Fatal(e)
	}
	row, e := sessionsrepo.New(f.store).Create(context.Background(), sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "claude", Title: "No process", CWD: ws.RootPath, CreatedBy: user.ID, Meta: json.RawMessage(`{"read_only":true}`)})
	if e != nil {
		t.Fatal(e)
	}
	managed, _, e := auth.New(f.store).IssueSessionAPIToken(context.Background(), user.ID, row.ID)
	if e != nil {
		t.Fatal(e)
	}
	for _, method := range []string{"PURGE", "POST", "DELETE"} {
		t.Run(method, func(t *testing.T) {
			for _, tc := range []struct {
				token   string
				code    int
				message string
			}{{"", 401, ""}, {ordinary, 403, "requires settings:admin"}, {managed, 403, "cannot administer Otto"}, {token, 405, ""}} {
				w := call(t, f.app.handler, method, "/api/v1/settings", "{", tc.token, nil)
				if w.Code != tc.code || !strings.Contains(w.Body.String(), tc.message) {
					t.Errorf("status=%d want=%d message=%q body=%s", w.Code, tc.code, tc.message, w.Body.String())
				}
				if tc.code == 405 && w.Header().Get("Allow") != "GET,HEAD,PUT" {
					t.Errorf("Allow %q", w.Header().Get("Allow"))
				}
			}
		})
	}
	// A granted non-root reaches method fallback: handler-only RootAuthority is not run.
	ordinaryUser, granted := seedAccount(t, f, "method-granted", false)
	if e := access.NewGrantsRepo(f.store).SetGrants(context.Background(), ordinaryUser.ID, []access.Grant{{Feature: access.Settings, Capability: access.Admin}}); e != nil {
		t.Fatal(e)
	}
	status(t, call(t, f.app.handler, "PURGE", "/api/v1/settings", "", granted, nil), 405)
	// Outer source CorsLayer handles OPTIONS as an unauthenticated200 before routing.
	status(t, call(t, f.app.handler, "OPTIONS", "/api/v1/settings", "", "", nil), 200)
	status(t, call(t, f.app.handler, "PURGE", "/api/v1/health", "", "", nil), 405)
}
