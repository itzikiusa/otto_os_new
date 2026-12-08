package audit

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func ptr[T any](v T) *T { return &v }
func fixture(t *testing.T) (*AuditRepo, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "audit.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	return New(s), s
}
func insert(t *testing.T, r *AuditRepo, n NewAuditEntry) AuditEntry {
	t.Helper()
	v, e := r.Insert(context.Background(), n)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func TestAppendGetNullableAndPreciseDetail(t *testing.T) {
	r, s := fixture(t)
	raw := json.RawMessage(`{"counter":9007199254740993,"ok":true}`)
	v := insert(t, r, NewAuditEntry{UserID: ptr("deleted-user-not-a-foreign-key"), Action: "token.mint", Target: ptr("token-fixture"), Detail: &raw, IP: ptr("127.0.0.1")})
	got, e := r.Get(context.Background(), v.ID)
	if e != nil || len(got.ID) != 26 || got.TS.Unix() == 0 || *got.UserID != "deleted-user-not-a-foreign-key" || *got.Target != "token-fixture" || string(*got.Detail) != string(raw) || *got.IP != "127.0.0.1" {
		t.Fatal(got, e)
	}
	absent := insert(t, r, NewAuditEntry{Action: "login.failure"})
	null := json.RawMessage(`null`)
	explicit := insert(t, r, NewAuditEntry{Action: "internal", Detail: &null})
	if absent.Detail != nil || explicit.Detail == nil || string(*explicit.Detail) != "null" {
		t.Fatal("detail nullability")
	}
	var n int
	if e = s.Reader.QueryRow(`SELECT count(*) FROM audit_log WHERE detail IS NULL`).Scan(&n); e != nil || n != 1 {
		t.Fatal(n, e)
	}
	data, e := json.Marshal(absent)
	if e != nil {
		t.Fatal(e)
	}
	var wire map[string]any
	if e = json.Unmarshal(data, &wire); e != nil {
		t.Fatal(e)
	}
	for _, k := range []string{"id", "ts", "user_id", "action", "target", "detail", "ip"} {
		if _, ok := wire[k]; !ok {
			t.Fatal("missing wire field", k)
		}
	}
	if _, e = r.Get(context.Background(), "missing"); e == nil || e.Error() != "not found: audit entry" {
		t.Fatal(e)
	}
}
func TestFiltersPagingAndOrdering(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	for i := 0; i < 505; i++ {
		id := fmt.Sprintf("%04d", i)
		ts := "2026-01-02T00:00:00+00:00"
		action := "login.success"
		user := "alice"
		if i == 0 {
			ts = "2026-01-01T00:00:00+00:00"
			action = "login.failure"
			user = "bob"
		}
		if _, e := s.Writer.Exec(`INSERT INTO audit_log(id,ts,user_id,action)VALUES(?,?,?,?)`, id, ts, user, action); e != nil {
			t.Fatal(e)
		}
	}
	for _, tc := range []struct {
		q      AuditLogQuery
		length int
		first  string
	}{{AuditLogQuery{}, 100, "0504"}, {AuditLogQuery{Limit: ptr(int64(1000)), Offset: ptr(int64(-1))}, 500, "0504"}, {AuditLogQuery{Limit: ptr(int64(0)), Offset: ptr(int64(2))}, 1, "0502"}, {AuditLogQuery{Offset: ptr(int64(505))}, 0, ""}, {AuditLogQuery{Action: ptr("login.failure")}, 1, "0000"}, {AuditLogQuery{UserID: ptr("bob")}, 1, "0000"}, {AuditLogQuery{Action: ptr("login.success' OR 1=1 --")}, 0, ""}} {
		v, e := r.List(ctx, tc.q)
		if e != nil || len(v) != tc.length || len(v) > 0 && v[0].ID != tc.first {
			t.Fatal(len(v), tc, e)
		}
	}
	from, _ := chronotime.FromTime(time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC))
	to := from
	q := AuditLogQuery{From: &from, To: &to, Action: ptr("login.success"), UserID: ptr("alice"), Limit: ptr(int64(1)), Offset: ptr(int64(9999))}
	n, e := r.Count(ctx, q)
	if e != nil || n != 504 {
		t.Fatal(n, e)
	}
	q.UserID = ptr("bob")
	n, e = r.Count(ctx, q)
	if e != nil || n != 0 {
		t.Fatal(n, e)
	}
}
func TestBadStoredRowsAreStrictAndErrorsHaveSourceContexts(t *testing.T) {
	r, s := fixture(t)
	v := insert(t, r, NewAuditEntry{Action: "fixture"})
	if _, e := s.Writer.Exec(`UPDATE audit_log SET detail='invalid' WHERE id=?`, v.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Get(context.Background(), v.ID); e == nil || !strings.Contains(e.Error(), "bad audit detail:") {
		t.Fatal(e)
	}
	if _, e := r.List(context.Background(), AuditLogQuery{}); e == nil {
		t.Fatal("list must not skip bad detail")
	}
	if _, e := s.Writer.Exec(`UPDATE audit_log SET detail=NULL,ts='invalid' WHERE id=?`, v.ID); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Get(context.Background(), v.ID); e == nil || !strings.Contains(e.Error(), "bad timestamp 'invalid':") {
		t.Fatal(e)
	}
	if _, e := s.Writer.Exec(`DROP TABLE audit_log`); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Insert(context.Background(), NewAuditEntry{Action: "fixture"}); e == nil || !strings.Contains(e.Error(), "insert audit entry:") {
		t.Fatal(e)
	}
	if _, e := r.List(context.Background(), AuditLogQuery{}); e == nil || !strings.Contains(e.Error(), "list audit log:") {
		t.Fatal(e)
	}
	if _, e := r.Count(context.Background(), AuditLogQuery{}); e == nil || !strings.Contains(e.Error(), "count audit log:") {
		t.Fatal(e)
	}
}
func TestInclusiveTimestampFiltersUseChronoAutoSi(t *testing.T) {
	r, s := fixture(t)
	v, _ := chronotime.FromTime(time.Date(2026, 1, 1, 0, 0, 0, 123400000, time.UTC))
	if _, e := s.Writer.Exec(`INSERT INTO audit_log(id,ts,action)VALUES('equal','2026-01-01T00:00:00.123400+00:00','fixture')`); e != nil {
		t.Fatal(e)
	}
	n, e := r.Count(context.Background(), AuditLogQuery{From: &v, To: &v})
	if e != nil || n != 1 {
		t.Fatalf("equal timestamp TEXT excluded: %d %v", n, e)
	}
}
