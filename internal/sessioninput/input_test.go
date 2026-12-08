package sessioninput

import (
	"context"
	"otto/internal/sessionmodel"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceInputReloadsIdentityRoleAndOwner(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "input.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, e := s.Writer.ExecContext(ctx, q, args...); e != nil {
			t.Fatal(e)
		}
	}
	for _, id := range []string{"owner", "other", "root"} {
		exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at)VALUES(?,?,'x',?,?,'2026-01-01T00:00:00Z')`, id, id, id, id == "root")
	}
	exec(`INSERT INTO workspaces(id,name,root_path,created_at)VALUES('w','w','/private','2026-01-01T00:00:00Z')`)
	row := sessionmodel.Session{ID: "s", WorkspaceID: "w", CreatedBy: "owner"}
	for _, user := range []string{"owner", "other"} {
		if e := CheckUser(ctx, s, user, row); e == nil || !strings.Contains(e.Error(), "workspace Editor access") {
			t.Fatal(e)
		}
	}
	exec(`INSERT INTO workspace_members(workspace_id,user_id,role)VALUES('w','owner','editor'),('w','other','editor')`)
	if e := CheckUser(ctx, s, "owner", row); e != nil {
		t.Fatal(e)
	}
	if e := CheckUser(ctx, s, "other", row); e == nil || !strings.Contains(e.Error(), "not the session owner") {
		t.Fatal(e)
	}
	exec(`UPDATE workspace_members SET role='admin' WHERE user_id='other'`)
	if e := CheckUser(ctx, s, "other", row); e != nil {
		t.Fatal(e)
	}
	if e := CheckUser(ctx, s, "root", row); e != nil {
		t.Fatal(e)
	}
	exec(`UPDATE users SET disabled=1 WHERE id='owner'`)
	if e := CheckUser(ctx, s, "owner", row); e == nil || !strings.Contains(e.Error(), "account disabled") {
		t.Fatal(e)
	}
}
