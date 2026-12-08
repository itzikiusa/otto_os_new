package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/auth"
	"otto/internal/retention"
	"otto/internal/settings"
	"otto/internal/state"
	"testing"
	"time"
)

// This uses the complete application and its selected SQLite/auth cache. No
// maintenance method is invoked directly: only real application activation may
// satisfy the immediate retention and expired-token purge predicates.
func TestApplicationMaintenanceConstructorInertThenImmediateRealRetention(t *testing.T) {
	ctx := context.Background()
	f := integrated(t, func(s *state.Store, _ *BootOptions) {
		if e := settings.New(s).Put(ctx, retention.SettingKey, json.RawMessage(`{"enabled":true,"audit_log_days":30}`)); e != nil {
			t.Fatal(e)
		}
		if _, e := s.Writer.Exec(`INSERT INTO audit_log(id,ts,action)VALUES('private-app-maintenance-old','2000-01-01T00:00:00Z','private'),('private-app-maintenance-fresh',strftime('%Y-%m-%dT%H:%M:%fZ','now'),'private')`); e != nil {
			t.Fatal(e)
		}
	})
	count := func(table, id string) int {
		t.Helper()
		var n int
		// table is a test literal, never external input.
		if e := f.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM "+table+" WHERE id=?", id).Scan(&n); e != nil {
			t.Fatal(e)
		}
		return n
	}
	if count("audit_log", "private-app-maintenance-old") != 1 || count("audit_log", "private-app-maintenance-fresh") != 1 {
		t.Fatal("application constructor activated retention")
	}
	user, _ := seedAccount(t, f, "private-maintenance-cache-owner", true)
	tokens := auth.WithCache(f.store, f.app.cache)
	token, info, e := tokens.IssueAPIToken(ctx, user.ID, nil)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = tokens.Authenticate(ctx, token); e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.ExecContext(ctx, `UPDATE auth_sessions SET expires_at='2000-01-01T00:00:00Z' WHERE id=?`, info.ID); e != nil {
		t.Fatal(e)
	}
	if _, e = tokens.Authenticate(ctx, token); e != nil {
		t.Fatal("private precondition did not retain real cached credential", e)
	}
	if e = f.app.startBackground(ctx); e != nil {
		t.Fatal(e)
	}
	until := time.Now().Add(3 * time.Second)
	for count("audit_log", "private-app-maintenance-old") != 0 || count("auth_sessions", info.ID) != 0 {
		if time.Now().After(until) {
			t.Fatalf("application activation omitted immediate maintenance: old_audit=%d expired_auth=%d", count("audit_log", "private-app-maintenance-old"), count("auth_sessions", info.ID))
		}
		time.Sleep(5 * time.Millisecond)
	}
	if count("audit_log", "private-app-maintenance-fresh") != 1 {
		t.Fatal("retention removed fresh user audit row")
	}
	if _, e = tokens.Authenticate(ctx, token); e == nil {
		t.Fatal("real expired-auth purge did not invalidate application's shared credential cache")
	}
	f.app.Close()
	if e = f.store.Reader.PingContext(ctx); e != nil {
		t.Fatal("application closed borrowed Store", e)
	}
	if e = f.app.startBackground(ctx); e == nil {
		t.Fatal("closed application reactivated maintenance/producers")
	}
}
