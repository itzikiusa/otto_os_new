package identity

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

func testRepo(t *testing.T) (*Repo, *state.Store) {
	t.Helper()
	s, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "identity.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	return New(s), s
}

func requireKind(t *testing.T, err error, kind core.Kind, detail string) {
	t.Helper()
	var problem core.Error
	if !errors.As(err, &problem) || problem.Kind != kind || (detail != "" && problem.Detail != detail) {
		t.Fatalf("error = %#v; want kind %v detail %q", err, kind, detail)
	}
}

func TestFirstRootInsertIsConditionalOnAnEmptyTable(t *testing.T) {
	r, _ := testRepo(t)
	ctx := context.Background()
	u, err := r.CreateFirstRoot(ctx, "root", "hash", "Root")
	if err != nil {
		t.Fatal(err)
	}
	if !u.IsRoot || u.Disabled {
		t.Fatalf("root flags: %+v", u)
	}
	_, err = r.CreateFirstRoot(ctx, "root2", "hash", "Mallory")
	requireKind(t, err, core.Conflict, "already onboarded")
	if n, err := r.Count(ctx); err != nil || n != 1 {
		t.Fatalf("count=%d err=%v", n, err)
	}
}

func TestFirstRootRefusedOnceAnyUserExists(t *testing.T) {
	r, _ := testRepo(t)
	ctx := context.Background()
	if _, err := r.Create(ctx, "alice", "hash", "Alice", false); err != nil {
		t.Fatal(err)
	}
	_, err := r.CreateFirstRoot(ctx, "root", "hash", "Root")
	requireKind(t, err, core.Conflict, "already onboarded")
}

func TestConcurrentOnboardingHasExactlyOneWinner(t *testing.T) {
	r, _ := testRepo(t)
	ctx := context.Background()
	const attempts = 12
	start := make(chan struct{})
	results := make(chan error, attempts)
	var wg sync.WaitGroup
	for i := 0; i < attempts; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			_, err := r.CreateFirstRoot(ctx, "root", "hash", "Root")
			results <- err
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	winners := 0
	for err := range results {
		if err == nil {
			winners++
			continue
		}
		requireKind(t, err, core.Conflict, "already onboarded")
	}
	if winners != 1 {
		t.Fatalf("winners=%d", winners)
	}
	if n, err := r.Count(ctx); err != nil || n != 1 {
		t.Fatalf("count=%d err=%v", n, err)
	}
}

func TestCreateLookupJSONAndCaseSensitiveUsernames(t *testing.T) {
	r, _ := testRepo(t)
	ctx := context.Background()
	before := chronotime.Now()
	u, err := r.Create(ctx, "Alice", "secret-hash", "Alice Example", false)
	if err != nil {
		t.Fatal(err)
	}
	if len(u.ID) != 26 || u.Username != "Alice" || u.DisplayName != "Alice Example" || u.IsRoot || u.Disabled || u.CreatedAt.Before(before) || u.CreatedAt.After(chronotime.Now()) {
		t.Fatalf("created user: %+v", u)
	}
	got, err := r.Get(ctx, u.ID)
	if err != nil || got != u {
		t.Fatalf("get=%+v err=%v", got, err)
	}
	record, err := r.GetByUsername(ctx, "Alice")
	if err != nil || record.User != u || record.PasswordHash != "secret-hash" {
		t.Fatalf("record=%+v err=%v", record.User, err)
	}
	for _, value := range []any{u, record, &record} {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(string(encoded), "hash") || strings.Contains(string(encoded), "password") || strings.Contains(string(encoded), "secret") {
			t.Fatalf("credential leaked: %s", encoded)
		}
	}
	encoded, err := json.Marshal(u)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if len(fields) != 6 {
		t.Fatalf("user fields=%s", encoded)
	}
	for _, key := range []string{"id", "username", "display_name", "is_root", "disabled", "created_at"} {
		if _, ok := fields[key]; !ok {
			t.Fatalf("missing %s: %s", key, encoded)
		}
	}
	_, err = r.Create(ctx, "Alice", "other", "Other", false)
	requireKind(t, err, core.Conflict, "username 'Alice' already exists")
	if _, err := r.Create(ctx, "alice", "hash", "Lowercase", false); err != nil {
		t.Fatal("SQLite username comparison must remain case sensitive", err)
	}
	if _, err := r.GetByUsername(ctx, "ALICE"); err == nil {
		t.Fatal("case-insensitive lookup")
	}
}

func TestEmptyListAndCreatedAtOrdering(t *testing.T) {
	r, s := testRepo(t)
	ctx := context.Background()
	users, err := r.List(ctx)
	if err != nil || users == nil || len(users) != 0 {
		t.Fatalf("empty list=%v err=%v", users, err)
	}
	late, err := r.Create(ctx, "a", "hash", "Late", true)
	if err != nil {
		t.Fatal(err)
	}
	early, err := r.Create(ctx, "z", "hash", "Early", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Writer.ExecContext(ctx, "UPDATE users SET created_at = CASE id WHEN ? THEN ? ELSE ? END", early.ID, "2020-01-01T00:00:00Z", "2021-01-01T00:00:00Z"); err != nil {
		t.Fatal(err)
	}
	users, err = r.List(ctx)
	if err != nil || len(users) != 2 || users[0].ID != early.ID || users[1].ID != late.ID {
		t.Fatalf("list=%+v err=%v", users, err)
	}
}

func TestUpdateOmittedEmptyFalseAndAtomicFailure(t *testing.T) {
	r, s := testRepo(t)
	ctx := context.Background()
	u, err := r.Create(ctx, "alice", "original-hash", "Alice", true)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := r.Update(ctx, u.ID, nil, nil, nil); err != nil || got != u {
		t.Fatalf("omitted update=%+v err=%v", got, err)
	}
	empty, disabled := "", true
	got, err := r.Update(ctx, u.ID, &empty, &empty, &disabled)
	if err != nil || got.DisplayName != "" || !got.Disabled || !got.IsRoot || got.Username != "alice" || got.CreatedAt != u.CreatedAt {
		t.Fatalf("update=%+v err=%v", got, err)
	}
	record, err := r.GetByUsername(ctx, "alice")
	if err != nil || record.PasswordHash != "" {
		t.Fatalf("empty hash not applied err=%v", err)
	}
	disabled = false
	if got, err := r.Update(ctx, u.ID, nil, nil, &disabled); err != nil || got.Disabled {
		t.Fatalf("explicit false=%+v err=%v", got, err)
	}
	if _, err := s.Writer.ExecContext(ctx, "CREATE TRIGGER reject_disable BEFORE UPDATE ON users WHEN NEW.disabled = 1 BEGIN SELECT RAISE(ABORT, 'blocked disable'); END"); err != nil {
		t.Fatal(err)
	}
	name, hash, disabled := "Changed", "changed-hash", true
	_, err = r.Update(ctx, u.ID, &name, &hash, &disabled)
	requireKind(t, err, core.Internal, "")
	record, err = r.GetByUsername(ctx, "alice")
	if err != nil || record.User.DisplayName != "" || record.PasswordHash != "" || record.User.Disabled {
		t.Fatalf("partial update=%+v err=%v", record.User, err)
	}
}

func TestMissingUsersAndMalformedTimestamp(t *testing.T) {
	r, s := testRepo(t)
	ctx := context.Background()
	_, err := r.Get(ctx, "missing")
	requireKind(t, err, core.NotFound, "user")
	_, err = r.GetByUsername(ctx, "missing")
	requireKind(t, err, core.NotFound, "user")
	_, err = r.Update(ctx, "missing", nil, nil, nil)
	requireKind(t, err, core.NotFound, "user")
	u, err := r.Create(ctx, "alice", "hash", "Alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Writer.ExecContext(ctx, "UPDATE users SET created_at = 'bad-date' WHERE id = ?", u.ID); err != nil {
		t.Fatal(err)
	}
	for _, lookup := range []func() error{
		func() error { _, err := r.Get(ctx, u.ID); return err },
		func() error { _, err := r.GetByUsername(ctx, "alice"); return err },
		func() error { _, err := r.List(ctx); return err },
	} {
		err := lookup()
		requireKind(t, err, core.Internal, "")
		if !strings.Contains(err.Error(), "bad timestamp 'bad-date'") {
			t.Fatalf("timestamp error: %v", err)
		}
	}
}

func TestTimestampOffsetsAndIntegerFlagsMatchSource(t *testing.T) {
	r, s := testRepo(t)
	ctx := context.Background()
	u, err := r.Create(ctx, "alice", "hash", "Alice", false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Writer.ExecContext(ctx, "UPDATE users SET created_at = '2026-01-02T03:04:05.123456789+03:00', is_root = 2, disabled = -1 WHERE id = ?", u.ID); err != nil {
		t.Fatal(err)
	}
	got, err := r.Get(ctx, u.ID)
	if err != nil {
		t.Fatal(err)
	}
	want, err := chronotime.FromTime(time.Date(2026, 1, 2, 0, 4, 5, 123456789, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if !got.CreatedAt.Equal(want) || identityGoTime(t, got.CreatedAt).Location() != time.UTC || !got.IsRoot || !got.Disabled {
		t.Fatalf("row conversion=%+v", got)
	}
}

func TestCreateDoesNotInventValidationOrRevokeTokens(t *testing.T) {
	r, s := testRepo(t)
	ctx := context.Background()
	u, err := r.Create(ctx, "", "", "", false)
	if err != nil || u.Username != "" || u.DisplayName != "" {
		t.Fatalf("repository validation changed: %+v %v", u, err)
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	if _, err := s.Writer.ExecContext(ctx, "INSERT INTO auth_sessions(id,user_id,token_hash,created_at,expires_at,last_seen_at) VALUES ('session',?,'stored-hash',?,?,?)", u.ID, now, now, now); err != nil {
		t.Fatal(err)
	}
	hash, disabled := "changed-hash", true
	if _, err := r.Update(ctx, u.ID, nil, &hash, &disabled); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := s.Reader.QueryRowContext(ctx, "SELECT COUNT(*) FROM auth_sessions WHERE user_id = ?", u.ID).Scan(&count); err != nil || count != 1 {
		t.Fatalf("UsersRepo must not invent revocation: count=%d err=%v", count, err)
	}
}

func TestDatabaseFailuresRemainInternal(t *testing.T) {
	r, s := testRepo(t)
	ctx := context.Background()
	if _, err := s.Writer.ExecContext(ctx, "DROP TABLE users"); err != nil {
		t.Fatal(err)
	}
	for _, operation := range []func() error{
		func() error { _, err := r.Count(ctx); return err },
		func() error { _, err := r.Create(ctx, "alice", "hash", "Alice", false); return err },
		func() error { _, err := r.CreateFirstRoot(ctx, "root", "hash", "Root"); return err },
		func() error { _, err := r.Get(ctx, "missing"); return err },
		func() error { _, err := r.GetByUsername(ctx, "missing"); return err },
		func() error { _, err := r.List(ctx); return err },
		func() error { _, err := r.Update(ctx, "missing", nil, nil, nil); return err },
	} {
		requireKind(t, operation(), core.Internal, "")
	}
}

func identityGoTime(t *testing.T, v chronotime.Time) time.Time {
	t.Helper()
	out, e := v.ToTime()
	if e != nil {
		t.Fatal(e)
	}
	return out
}
