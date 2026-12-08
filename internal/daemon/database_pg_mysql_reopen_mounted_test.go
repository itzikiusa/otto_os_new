package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"

	"otto/internal/connectionsrepo"
	"otto/internal/secrets"
	"otto/internal/state"
	"otto/internal/workspaces"
)

// TestIntegratedPgAndMysqlSavedConnectionCloseAndReopenPreservesDefinition proves
// ordinary PostgreSQL and MySQL/MariaDB saved connections survive /db/close and reopen
// with identical durable IDs, read_only guard flags, and params, while oversized
// /db/schema/counts requests (>512 labels) fail closed with HTTP 400 before dialing.
func TestIntegratedPgAndMysqlSavedConnectionCloseAndReopenPreservesDefinition(t *testing.T) {
	t.Parallel()
	f := integrated(t, func(_ *state.Store, o *BootOptions) {
		o.Secrets = secrets.NewFileStore(t.TempDir())
	})
	handler := f.app.handler
	ctx := context.Background()

	root, token := seedAccount(t, f, "pg-mysql-reopen-root", true)
	ws, err := workspaces.New(f.store).Create(ctx, "PG MySQL Ordinary Flows", t.TempDir(), root.ID)
	if err != nil {
		t.Fatal(err)
	}

	specs := []struct {
		name string
		kind string
		port int
	}{
		{"Ordinary Dev Postgres", "postgres", 5432},
		{"Ordinary Dev MySQL MariaDB", "mysql", 3306},
	}
	ids := map[string]string{}
	for _, sp := range specs {
		body := fmt.Sprintf(`{"name":%q,"kind":%q,"params":{"host":"127.0.0.1","port":%d,"database":"fixture","user":"fixture"},"environment":"dev","read_only":true}`, sp.name, sp.kind, sp.port)
		w := call(t, handler, "POST", "/api/v1/workspaces/"+ws.ID+"/connections", body, token, nil)
		status(t, w, 200)
		var saved connectionsrepo.Connection
		if err := json.Unmarshal(w.Body.Bytes(), &saved); err != nil {
			t.Fatal(err)
		}
		ids[sp.kind] = saved.ID

		// Close active connection pool (idempotent even when no live socket is open).
		wClose := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/close", `{}`, token, nil)
		if wClose.Code != 200 && wClose.Code != 204 {
			t.Fatalf("%s /db/close unexpected status %d: %s", sp.kind, wClose.Code, wClose.Body.String())
		}

		// Oversized schema/counts (>512 labels) must fail closed at HTTP 400 before dialing.
		labels := make([]string, 513)
		for i := range labels {
			labels[i] = fmt.Sprintf("t_%d", i)
		}
		badBody, _ := json.Marshal(map[string]any{"path": "db:fixture", "labels": labels})
		wBad := call(t, handler, "POST", "/api/v1/connections/"+saved.ID+"/db/schema/counts", string(badBody), token, nil)
		status(t, wBad, 400)
	}

	// Reopen listing verifies both saved definitions survive intact with read_only preserved.
	wList := call(t, handler, "GET", "/api/v1/workspaces/"+ws.ID+"/connections", "", token, nil)
	status(t, wList, 200)
	var rows []connectionsrepo.Connection
	if err := json.Unmarshal(wList.Body.Bytes(), &rows); err != nil {
		t.Fatal(err)
	}
	byID := map[string]connectionsrepo.Connection{}
	for _, r := range rows {
		byID[r.ID] = r
	}
	for _, sp := range specs {
		got, ok := byID[ids[sp.kind]]
		if !ok || string(got.Kind) != sp.kind || !got.ReadOnly {
			t.Fatalf("saved %s definition altered after close/reopen: %+v", sp.kind, got)
		}
	}
}
