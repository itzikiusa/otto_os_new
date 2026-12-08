package connectionsrepo

import (
	"context"
	"encoding/json"
	"fmt"
	"otto/internal/chronotime"
	"path/filepath"
	"strings"
	"testing"

	"otto/internal/core"
	"otto/internal/state"
)

func fixture(t *testing.T) (*ConnectionsRepo, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "fixture.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, u := range []string{"alice", "bob"} {
		_, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?, 'fixture-not-a-secret',?,0,'2026-01-01T00:00:00+00:00')`, u, u, u)
		if e != nil {
			t.Fatal(e)
		}
	}
	for _, w := range []string{"w", "other"} {
		_, e = s.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES(?,?, '/fixture','2026-01-01T00:00:00+00:00')`, w, w)
		if e != nil {
			t.Fatal(e)
		}
	}
	return New(s), s
}
func ptr[T any](v T) *T { return &v }
func profile(user string, ws *string) NewConnection {
	return NewConnection{WorkspaceID: ws, Name: "c", Kind: Mysql, Params: json.RawMessage(`{"host":"fixture.invalid","large":9007199254740993}`), CreatedBy: user, Environment: Dev}
}
func create(t *testing.T, r *ConnectionsRepo, c NewConnection) Connection {
	t.Helper()
	v, e := r.Create(context.Background(), c)
	if e != nil {
		t.Fatal(e)
	}
	return v
}
func mustExec(t *testing.T, s *state.Store, q string, args ...any) {
	t.Helper()
	if _, e := s.Writer.Exec(q, args...); e != nil {
		t.Fatal(e)
	}
}
func TestAllKindsAnd64ProfilesRoundTrip(t *testing.T) {
	r, s := fixture(t)
	if r.Pool() != s {
		t.Fatal("pool identity")
	}
	kinds := []ConnectionKind{SSH, Mysql, Redis, Mongodb, Clickhouse, Postgres, Custom}
	for i := 0; i < 64; i++ {
		c := profile("alice", nil)
		c.Name = fmt.Sprintf("profile-%02d", i)
		c.Kind = kinds[i%len(kinds)]
		c.SecretRef = ptr(fmt.Sprintf("fixture-keychain-ref-%02d", i))
		c.FirstCommand = ptr("echo fixture")
		got := create(t, r, c)
		fetched, e := r.Get(context.Background(), got.ID)
		if e != nil {
			t.Fatal(e)
		}
		if fetched.Kind != c.Kind || fetched.Name != c.Name || string(fetched.Params) != string(c.Params) || fetched.SecretRef == nil || *fetched.SecretRef != *c.SecretRef || fetched.FirstCommand == nil || *fetched.FirstCommand != *c.FirstCommand || fetched.CreatedAt.Unix() == 0 || len(fetched.ID) != 26 {
			t.Fatalf("profile %d fields did not roundtrip", i)
		}
	}
	all, e := r.ListVisible(context.Background(), "w")
	if e != nil || len(all) != 64 {
		t.Fatalf("count %d: %v", len(all), e)
	}
}
func TestEnvironmentAndReadOnlyRoundTrip(t *testing.T) {
	r, _ := fixture(t)
	for _, env := range []Environment{Dev, Staging, Prod} {
		for _, ro := range []bool{false, true} {
			c := profile("alice", nil)
			c.Environment = env
			c.ReadOnly = ro
			v := create(t, r, c)
			if v.IsWriteGuarded() != (ro || env == Prod) {
				t.Fatal("write guard")
			}
			got, e := r.Update(context.Background(), v.ID, Update{Environment: ptr(Staging), ReadOnly: ptr(true)})
			if e != nil || got.Environment != Staging || !got.ReadOnly || !got.IsWriteGuarded() {
				t.Fatalf("update: %v", e)
			}
		}
	}
	var v Connection
	if e := json.Unmarshal([]byte(`{"id":"fixture","name":"n","kind":"mysql","params":{},"created_by":"alice","created_at":"2026-01-01T00:00:00Z"}`), &v); e != nil || v.Environment != Dev {
		t.Fatalf("default environment: %q %v", v.Environment, e)
	}
	for _, kind := range []string{"ssh", "mysql", "redis", "mongodb", "clickhouse", "postgres", "custom"} {
		k, ok := ParseConnectionKind(kind)
		if !ok || k.String() != kind {
			t.Fatal(kind)
		}
	}
	if _, ok := ParseConnectionKind("MYSQL"); ok {
		t.Fatal("accepted unknown kind")
	}
	for _, env := range []string{"dev", "staging", "prod"} {
		v, ok := ParseEnvironment(env)
		if !ok || v.String() != env || v.IsProduction() != (env == "prod") {
			t.Fatal(env)
		}
	}
	if _, ok := ParseEnvironment("production"); ok {
		t.Fatal("accepted unknown environment")
	}
}
func TestVisibilityOwnershipAndOrder(t *testing.T) {
	r, s := fixture(t)
	var ids []string
	for _, c := range []NewConnection{profile("alice", ptr("w")), profile("bob", ptr("w")), profile("alice", nil), profile("alice", ptr("other"))} {
		v := create(t, r, c)
		ids = append(ids, v.ID)
	}
	mustExec(t, s, `UPDATE connections SET name='a',last_opened_at=NULL WHERE id=?`, ids[0])
	mustExec(t, s, `UPDATE connections SET name='z',last_opened_at='2026-01-01T00:00:00+00:00' WHERE id=?`, ids[1])
	mustExec(t, s, `UPDATE connections SET pinned=1,name='p' WHERE id=?`, ids[2])
	all, e := r.ListVisible(context.Background(), "w")
	if e != nil || len(all) != 3 || all[0].ID != ids[2] || all[1].ID != ids[1] || all[2].ID != ids[0] {
		t.Fatalf("ordering %v: %v", all, e)
	}
	for _, tc := range []struct {
		user string
		want int
	}{{"alice", 2}, {"bob", 1}, {"absent", 0}} {
		own, e := r.ListVisibleFor(context.Background(), "w", tc.user)
		if e != nil || len(own) != tc.want {
			t.Fatalf("owner %s count %d: %v", tc.user, len(own), e)
		}
	}
	pin, e := r.SetPinned(context.Background(), ids[0], true)
	if e != nil || !pin.Pinned {
		t.Fatal(e)
	}
	r.StampOpened(context.Background(), ids[0])
	v, e := r.Get(context.Background(), ids[0])
	if e != nil || v.LastOpenedAt == nil || chronotime.Now().Sub(*v.LastOpenedAt).NumSeconds() > 60 {
		t.Fatal("stamp failed", e)
	}
	r.StampOpened(context.Background(), "missing")
}
func TestTolerantListAndStrictGet(t *testing.T) {
	r, s := fixture(t)
	good := create(t, r, profile("alice", nil))
	for _, column := range []string{"kind", "environment", "params_json", "created_at"} {
		bad := create(t, r, profile("alice", nil))
		mustExec(t, s, `PRAGMA ignore_check_constraints=ON`)
		mustExec(t, s, `UPDATE connections SET `+column+`='future-invalid' WHERE id=?`, bad.ID)
		mustExec(t, s, `PRAGMA ignore_check_constraints=OFF`)
		if _, e := r.Get(context.Background(), bad.ID); e == nil {
			t.Fatal("strict get accepted bad", column)
		}
	}
	for _, forOwner := range []bool{false, true} {
		var list []Connection
		var e error
		if forOwner {
			list, e = r.ListVisibleFor(context.Background(), "w", "alice")
		} else {
			list, e = r.ListVisible(context.Background(), "w")
		}
		if e != nil || len(list) != 1 || list[0].ID != good.ID {
			t.Fatalf("tolerant list: %d %v", len(list), e)
		}
	}
	_, e := r.Get(context.Background(), "missing")
	if e == nil || e.Error() != "not found: connection" {
		t.Fatalf("missing get %v", e)
	}
	_, e = r.SetPinned(context.Background(), "missing", true)
	if e == nil || e.Error() != "not found: connection" {
		t.Fatalf("missing pin %v", e)
	}
	_, e = r.Update(context.Background(), "missing", Update{})
	if e == nil || e.Error() != "not found: updated connection" {
		t.Fatalf("missing update %v", e)
	}
	if e := r.Delete(context.Background(), "missing"); e != nil {
		t.Fatal(e)
	}
}
func TestUpdateAtomicAndNullableFields(t *testing.T) {
	r, _ := fixture(t)
	c := profile("alice", nil)
	c.SecretRef = ptr("fixture-keychain-ref")
	c.FirstCommand = ptr("old")
	v := create(t, r, c)
	name := "new"
	params := json.RawMessage(`{"host":"new.invalid"}`)
	_, e := r.Update(context.Background(), v.ID, Update{Name: &name, Params: &params, SecretRef: NullableString{Set: true, Value: ptr("fixture-new-ref")}, SectionID: NullableString{Set: true, Value: ptr("missing-section")}, Environment: ptr(Prod), ReadOnly: ptr(true)})
	if e == nil || !strings.Contains(e.Error(), "update connection:") {
		t.Fatalf("expected FK failure %v", e)
	}
	got, e := r.Get(context.Background(), v.ID)
	if e != nil || got.Name != v.Name || string(got.Params) != string(v.Params) || *got.SecretRef != *v.SecretRef || got.Environment != Dev || got.ReadOnly {
		t.Fatal("partial update survived", e)
	}
	got, e = r.Update(context.Background(), v.ID, Update{Name: &name, Params: &params, SecretRef: NullableString{Set: true}, FirstCommand: NullableString{Set: true}, SectionID: NullableString{Set: true}, Environment: ptr(Prod), ReadOnly: ptr(true)})
	if e != nil || got.Name != "new" || string(got.Params) != string(params) || got.SecretRef != nil || got.FirstCommand != nil || got.SectionID != nil || got.Environment != Prod || !got.ReadOnly {
		t.Fatal("update clear failed", e)
	}
}
func TestDeleteCascadesDBExplorerRowsAndRollsBack(t *testing.T) {
	r, s := fixture(t)
	gone := create(t, r, profile("alice", nil))
	kept := create(t, r, profile("alice", nil))
	for _, c := range []Connection{gone, kept} {
		mustExec(t, s, `INSERT INTO db_saved_queries(id,workspace_id,connection_id,name,statement,created_by,created_at)VALUES(?, 'w',?,'q','SELECT 1','alice','2026-01-01T00:00:00Z')`, "s"+c.ID, c.ID)
		mustExec(t, s, `INSERT INTO db_query_history(id,connection_id,user_id,statement,ok,duration_ms,row_count,created_at)VALUES(?,?,'alice','SELECT 1',1,0,0,'2026-01-01T00:00:00Z')`, "h"+c.ID, c.ID)
		mustExec(t, s, `INSERT INTO db_widgets(id,workspace_id,connection_id,title,statement,created_by,created_at,updated_at)VALUES(?,'w',?,'t','SELECT 1','alice','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, "w"+c.ID, c.ID)
	}
	mustExec(t, s, `CREATE TRIGGER fail_connection_delete BEFORE DELETE ON connections BEGIN SELECT RAISE(ABORT,'fixture failure'); END`)
	if e := r.Delete(context.Background(), gone.ID); e == nil {
		t.Fatal("expected trigger failure")
	}
	var n int
	s.Reader.QueryRow(`SELECT count(*) FROM db_widgets`).Scan(&n)
	if n != 2 {
		t.Fatal("delete was not atomic")
	}
	mustExec(t, s, `DROP TRIGGER fail_connection_delete`)
	if e := r.Delete(context.Background(), gone.ID); e != nil {
		t.Fatal(e)
	}
	for _, table := range []string{"db_widgets", "db_query_history", "db_saved_queries"} {
		for _, c := range []Connection{gone, kept} {
			want := 0
			if c.ID == kept.ID {
				want = 1
			}
			if e := s.Reader.QueryRow(`SELECT count(*) FROM `+table+` WHERE connection_id=?`, c.ID).Scan(&n); e != nil || n != want {
				t.Fatalf("%s got %d want %d: %v", table, n, want, e)
			}
		}
	}
	s.Reader.QueryRow(`SELECT count(*) FROM db_saved_queries WHERE connection_id IS NULL`).Scan(&n)
	if n != 1 {
		t.Fatal("saved query not detached")
	}
	if _, e := r.Get(context.Background(), gone.ID); e == nil {
		t.Fatal("connection survived")
	}
}
func TestConnectionWireShape(t *testing.T) {
	r, _ := fixture(t)
	v := create(t, r, profile("alice", nil))
	data, e := json.Marshal(v)
	if e != nil {
		t.Fatal(e)
	}
	var m map[string]any
	if e = json.Unmarshal(data, &m); e != nil {
		t.Fatal(e)
	}
	if _, ok := m["last_opened_at"]; ok {
		t.Fatal("nil recency must be omitted")
	}
	for _, key := range []string{"id", "workspace_id", "name", "kind", "params", "secret_ref", "first_command", "section_id", "environment", "read_only", "created_by", "created_at", "pinned"} {
		if _, ok := m[key]; !ok {
			t.Fatal("missing wire field", key)
		}
	}
	status, p := core.AsProblem(core.Error{Kind: core.NotFound, Detail: "connection"})
	if status != 404 || p.Code != "not_found" {
		t.Fatal("domain error mapping")
	}
}

func TestLegacyRecencyColumnsAndMalformedRecency(t *testing.T) {
	r, s := fixture(t)
	v := create(t, r, profile("alice", nil))
	mustExec(t, s, `UPDATE connections SET last_opened_at='invalid', pinned=2 WHERE id=?`, v.ID)
	got, e := r.Get(context.Background(), v.ID)
	if e != nil || got.LastOpenedAt != nil || !got.Pinned {
		t.Fatal("recency fallback", e)
	}
	mustExec(t, s, `DROP INDEX idx_connections_recency`)
	mustExec(t, s, `ALTER TABLE connections DROP COLUMN last_opened_at`)
	mustExec(t, s, `ALTER TABLE connections DROP COLUMN pinned`)
	got, e = r.Get(context.Background(), v.ID)
	if e != nil || got.LastOpenedAt != nil || got.Pinned {
		t.Fatal("older schema defaults", e)
	}
	r.StampOpened(context.Background(), v.ID)
	if _, e = r.SetPinned(context.Background(), v.ID, true); e == nil || !strings.Contains(e.Error(), "pin connection:") {
		t.Fatal("missing pinned should fail with context", e)
	}
}
