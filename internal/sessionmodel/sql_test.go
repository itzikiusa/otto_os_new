package sessionmodel_test

import (
	"context"
	"otto/internal/identity"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestNeutralCanonicalSessionSQLMatchesExistingRepository(t *testing.T) {
	ctx := context.Background()
	s, e := state.Open(ctx, filepath.Join(t.TempDir(), "session-codec.sqlite"))
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	u, e := identity.New(s).Create(ctx, "codec-owner", "unused", "Private", true)
	if e != nil {
		t.Fatal(e)
	}
	ws, e := workspaces.New(s).Create(ctx, "Private", t.TempDir(), u.ID)
	if e != nil {
		t.Fatal(e)
	}
	repo := sessionsrepo.New(s)
	row, e := repo.Create(ctx, sessionsrepo.NewSession{WorkspaceID: ws.ID, Kind: sessionmodel.Agent, Provider: "private-unlaunched", Title: "codec", CWD: ws.RootPath, CreatedBy: u.ID, Meta: []byte(`{"source":"private"}`)})
	if e != nil {
		t.Fatal(e)
	}
	if sessionmodel.Columns() != sessionsrepo.Columns() {
		t.Fatal("canonical projections differ")
	}
	for _, stamp := range []string{"2026-01-01T00:00:00Z", "2016-12-31T23:59:60.123456789+00:00"} {
		if _, e = s.Writer.Exec(`UPDATE sessions SET created_at=?,last_active_at=? WHERE id=?`, stamp, stamp, row.ID); e != nil {
			t.Fatal(e)
		}
		expected, e := repo.Get(ctx, row.ID)
		if e != nil {
			t.Fatal(e)
		}
		actual, e := sessionmodel.ScanRow(s.Reader.QueryRowContext(ctx, "SELECT "+sessionmodel.Columns()+" FROM sessions WHERE id=?", row.ID))
		if e != nil || !reflect.DeepEqual(actual, expected) {
			t.Fatal(actual, expected, e)
		}
	}
	// Malformed-row controls intentionally bypass CHECKs only in this owned
	// fixture DB; production schema and decoder acceptance remain unchanged.
	if _, e = s.Writer.Exec(`PRAGMA ignore_check_constraints=ON`); e != nil {
		t.Fatal(e)
	}
	defer s.Writer.Exec(`PRAGMA ignore_check_constraints=OFF`)
	for _, assignment := range []string{`kind='bad'`, `status='bad'`} {
		if _, e = s.Writer.Exec("UPDATE sessions SET "+assignment+" WHERE id=?", row.ID); e != nil {
			t.Fatal(e)
		}
		_, first := repo.Get(ctx, row.ID)
		_, second := sessionmodel.ScanRow(s.Reader.QueryRowContext(ctx, "SELECT "+sessionmodel.Columns()+" FROM sessions WHERE id=?", row.ID))
		if first == nil || second == nil || first.Error() != second.Error() {
			t.Fatal("decoder changed", assignment, first, second)
		}
		if _, e = s.Writer.Exec(`UPDATE sessions SET kind='agent',status='running',meta_json='{}' WHERE id=?`, row.ID); e != nil {
			t.Fatal(e)
		}
	}
	// The real project-membership expression index forbids persisting malformed
	// JSON even with CHECKs disabled. Project it as a SQL row value instead;
	// retain the exact codec rejection/equality assertion without removing indexes.
	projection := strings.Replace(sessionmodel.Columns(), "meta_json", "'{' AS meta_json", 1)
	_, first := sessionsrepo.ScanRow(s.Reader.QueryRowContext(ctx, "SELECT "+projection+" FROM sessions WHERE id=?", row.ID))
	_, second := sessionmodel.ScanRow(s.Reader.QueryRowContext(ctx, "SELECT "+projection+" FROM sessions WHERE id=?", row.ID))
	if first == nil || second == nil || first.Error() != second.Error() {
		t.Fatal("metadata codec changed", first, second)
	}

}
