package apiclient

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/secrets"
	"reflect"
	"strings"
	"testing"
)

func TestSecureAllSourceEnvironmentSnapshotOrderAndStrip(t *testing.T) {
	r := testRepo(t)
	ctx := context.Background()
	s := secrets.NewFileStore(t.TempDir())
	env, e := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{Name: "source", Variables: map[string]any{}}, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.store.Writer.ExecContext(ctx, `UPDATE api_environments SET variables_json=? WHERE id=?`, `{"z_token":"z","A_secret":"a","zeta":"keep-z","alpha":"keep-a"}`, env.ID); e != nil {
		t.Fatal(e)
	}
	counts, e := r.SecureAll(ctx, "w1", s)
	if e != nil || counts.EnvironmentKeysSecured != 2 {
		t.Fatal(counts, e)
	}
	after, e := r.GetEnvironment(ctx, "w1", env.ID)
	if e != nil || !reflect.DeepEqual(after.SecretKeys, []string{"z_token", "A_secret"}) {
		t.Fatal("source insertion-order keys changed", after.SecretKeys, e)
	}
	var raw string
	if e = r.store.Reader.QueryRowContext(ctx, `SELECT variables_json FROM api_environments WHERE id=?`, env.ID).Scan(&raw); e != nil || raw != `{"zeta":"keep-z","alpha":"keep-a"}` {
		t.Fatal("survivor insertion order changed", raw, e)
	}
}
func TestSecureAllSourceRequestExtrasPresenceOrderAndCanonicalization(t *testing.T) {
	for _, tc := range []struct {
		name string
		raw  any
		want sql.NullString
	}{{"ordered", `{"z":{"b":1,"a":2},"a":0}`, sql.NullString{String: `{"z":{"b":1,"a":2},"a":0}`, Valid: true}}, {"literal-null", "null", sql.NullString{String: "null", Valid: true}}, {"sql-null", nil, sql.NullString{}}, {"array", `[{"z":1,"a":2}]`, sql.NullString{String: `[{"z":1,"a":2}]`, Valid: true}}, {"duplicate", `{"z":1,"a":2,"z":3}`, sql.NullString{String: `{"z":3,"a":2}`, Valid: true}}, {"float-kind", `{"z":1e0,"a":2}`, sql.NullString{String: `{"z":1.0,"a":2}`, Valid: true}}} {
		t.Run(tc.name, func(t *testing.T) {
			r := testRepo(t)
			ctx := context.Background()
			s := secrets.NewFileStore(t.TempDir())
			q := secureAllLegacy(t, r, "source extras", map[string]any{"type": "bearer", "token": "private-token"})
			if _, e := r.store.Writer.ExecContext(ctx, `UPDATE api_requests SET extras_json=? WHERE id=?`, tc.raw, q.ID); e != nil {
				t.Fatal(e)
			}
			counts, e := r.SecureAll(ctx, "w1", s)
			if e != nil || counts.RequestsSecured != 1 {
				t.Fatal(counts, e)
			}
			var got sql.NullString
			if e = r.store.Reader.QueryRowContext(ctx, `SELECT extras_json FROM api_requests WHERE id=?`, q.ID).Scan(&got); e != nil || got != tc.want {
				t.Fatal("source ordered/optional JSON fidelity changed", got, tc.want, e)
			}
		})
	}
}
func TestSourceSecureAllExactCheckedBlobAndStripAssertions(t *testing.T) {
	s := secrets.NewFileStore(t.TempDir())
	got, e := loadBlobChecked(s, "own")
	if e != nil || len(got) != 0 {
		t.Fatal("source missing blob must be empty", got, e)
	}
	if e = s.Put("own", `{"refresh_token":"keep-me"}`); e != nil {
		t.Fatal(e)
	}
	got, e = loadBlobChecked(s, "own")
	if e != nil || got["refresh_token"] != "keep-me" {
		t.Fatal(got, e)
	}
	for _, bad := range []string{"unavailable", "fixture-private-credential", `{"refresh_token":42}`} {
		f := &secureAllFaults{SecretStore: s}
		if bad == "unavailable" {
			f.getErr = errors.New("fixture-private-credential")
		} else {
			if e = s.Put("own", bad); e != nil {
				t.Fatal(e)
			}
		}
		_, e = loadBlobChecked(f, "own")
		if e == nil || strings.Contains(e.Error(), "fixture-private-credential") || strings.Contains(e.Error(), "42") {
			t.Fatal("checked source read leaked stored/error data", e)
		}
	}
	r := testRepo(t)
	ctx := context.Background()
	v, e := r.SaveEnvironment(ctx, "w1", "", UpsertEnvironment{Name: "source strip", Variables: map[string]any{"base": "https://x", "api_token": "t"}}, s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.SecureAll(ctx, "w1", s); e != nil {
		t.Fatal(e)
	}
	after, e := r.GetEnvironment(ctx, "w1", v.ID)
	if e != nil || !reflect.DeepEqual(after.Variables, map[string]any{"base": "https://x"}) {
		t.Fatal("source strip full object differs", after.Variables, e)
	}
}
