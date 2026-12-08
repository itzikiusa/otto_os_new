package mcphttp

import (
	"context"
	"net/http"
	"otto/internal/auth"
	"otto/internal/mcprepo"
	"strings"
	"testing"
)

func TestToolCallLedgerActualSessionBindingRedactionAndByteLimit(t *testing.T) {
	t.Parallel()
	f := newOutwardFixture(t)
	ctx := context.Background()
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('ledger','ws','agent','shell','synthetic','idle','/outside','editor','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	managed, _, err := f.authority.IssueSessionAPIToken(ctx, "editor", "ledger")
	if err != nil {
		t.Fatal(err)
	}
	body := `{"tool":"  fixture  ","arguments":{"z":"first","token":"synthetic-secret","a":2},"ok":true,"rows":7,"session_id":"spoof","workspace_id":"spoof"}`
	w := f.send(t, f.tokens["root"], "POST", "/api/v1/mcp/tool-calls", body, "application/json")
	if w.Code != 403 {
		t.Fatal(w.Code, w.Body.String())
	}
	w = f.send(t, managed, "POST", "/api/v1/mcp/tool-calls", body, "application/json")
	if w.Code != 204 || w.Body.Len() != 0 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, err := mcprepo.NewAudit(f.store).RecentForSession(ctx, "ledger", 10)
	if err != nil || len(rows) != 1 {
		t.Fatal(rows, err)
	}
	row := rows[0]
	if row.SessionID == nil || *row.SessionID != "ledger" || row.WorkspaceID == nil || *row.WorkspaceID != "ws" || row.Tool != "fixture" || row.Rows == nil || *row.Rows != 7 || !row.OK || strings.Contains(row.ArgsJSON, "synthetic-secret") || !strings.HasPrefix(row.ArgsJSON, `{"z":"first",`) {
		t.Fatal("source ledger binding/redaction/order changed", row)
	}

	longBody := `{"tool":"long","arguments":{"z_first":"` + strings.Repeat("界", 2000) + `","a_tail":"tail"},"ok":false}`
	w = f.send(t, managed, "POST", "/api/v1/mcp/tool-calls", longBody, "application/json")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	longer, err := mcprepo.NewAudit(f.store).RecentForSession(ctx, "ledger", 10)
	if err != nil {
		t.Fatal(err)
	}
	foundLong := false
	for _, entry := range longer {
		if entry.Tool == "long" {
			foundLong = true
			if len(entry.ArgsJSON) > mcprepo.ArgsJSONMaxBytes || !strings.HasPrefix(entry.ArgsJSON, `{"z_first":`) || !strings.Contains(entry.ArgsJSON, "sha256") || !strings.HasSuffix(entry.ArgsJSON, `,"a_tail":"tail"}`) {
				t.Fatal("raw HTTP audit shaping/order changed")
			}
		}
	}
	if !foundLong {
		t.Fatal("long ledger row missing")
	}
	for _, body := range []string{`{"tool":" ","ok":true}`, `{"tool":"` + strings.Repeat("界", 67) + `","ok":true}`, `{"tool":"x","ok":true,"rows":1.0}`} {
		w = f.send(t, managed, "POST", "/api/v1/mcp/tool-calls", body, "application/json")
		if w.Code != 400 && w.Code != 422 {
			t.Fatal("source invalid ledger accepted", w.Code, w.Body.String())
		}
	}
	// Source allows a missing bound session lookup: workspace NULL, real bound ID.
	if _, err := f.store.Writer.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at) VALUES('gone','ws','agent','shell','synthetic','idle','/outside','editor','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	gone, _, err := f.authority.IssueSessionAPIToken(ctx, "editor", "gone")
	if err != nil {
		t.Fatal(err)
	}
	previousGuard := f.handler.options.Guard
	f.handler.options.Guard = func(r *http.Request, a auth.Context, p string) error {
		if a.ManagedSessionID != nil && *a.ManagedSessionID == "gone" {
			if _, err := f.store.Writer.Exec(`DELETE FROM sessions WHERE id='gone'`); err != nil {
				return err
			}
		}
		return previousGuard(r, a, p)
	}
	w = f.send(t, gone, "POST", "/api/v1/mcp/tool-calls", `{"tool":"missing","ok":false}`, "application/json")
	if w.Code != 204 {
		t.Fatal(w.Code, w.Body.String())
	}
	rows, err = mcprepo.NewAudit(f.store).RecentForSession(ctx, "gone", 10)
	if err != nil || len(rows) != 1 || rows[0].WorkspaceID != nil {
		t.Fatal(rows, err)
	}
}
