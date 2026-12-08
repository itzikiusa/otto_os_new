package designhall

import (
	"context"
	"encoding/json"
	"testing"
)

func TestSourceOptionalJoinedColumnsKeepTypeFallback(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	execFixture(t, pool, `INSERT INTO users(id,username,password_hash,display_name,created_at) VALUES('u1','ada','fixture',X'416461',?)`, fixtureStamp)
	insert(t, s, sourceArtifact("A", "w"))
	a, e := s.RequireArtifact(ctx, "A")
	if e != nil {
		t.Fatal(e)
	}
	if a.CreatedByName != nil {
		t.Errorf("source opt_col rejects BLOB enrichment rather than coercing it to text: %#v", a.CreatedByName)
	}
	v := commit(t, s, sourceVersion("A", "fixture"), nil)
	version, e := s.GetVersion(ctx, v.ID)
	if e != nil {
		t.Fatal(e)
	}
	if version.AuthorName != nil {
		t.Errorf("source version opt_col rejects BLOB author name: %#v", version.AuthorName)
	}
	execFixture(t, pool, `UPDATE design_versions SET seq=X'32' WHERE id=?`, v.ID)
	a, e = s.RequireArtifact(ctx, "A")
	if e != nil {
		t.Fatalf("source try_get::<Option<i64>> defaults bad head_seq to None, got %v", e)
	}
	if a.HeadSeq != nil {
		t.Errorf("source bad head_seq fallback must be None, got %#v", a.HeadSeq)
	}
}

// SQLx try_get validates runtime SQLite types before decoding; its cosmetic
// callers deliberately discard type/UTF-8 decode failures. No mandatory field
// mapper is covered or relaxed by these scanners.
func TestOptionalProjectionRuntimeTypeAndUTF8Matrix(t *testing.T) {
	pool, _ := privateStore(t)
	ctx := context.Background()
	for _, tt := range []struct {
		name    string
		value   any
		text    *string
		integer *int64
	}{
		{"null", nil, nil, nil},
		{"text", "Ada", projectionString("Ada"), nil},
		{"empty text", "", projectionString(""), nil},
		{"unicode", "אדה 😀", projectionString("אדה 😀"), nil},
		{"numeric text", "2", projectionString("2"), nil},
		{"blob", []byte("Ada"), nil, nil},
		{"empty blob", []byte{}, nil, nil},
		{"invalid text", string([]byte{0xff}), nil, nil},
		{"integer", int64(2), nil, projectionInteger(2)},
		{"negative", int64(-2), nil, projectionInteger(-2)},
		{"integer min", int64(-9223372036854775808), nil, projectionInteger(-9223372036854775808)},
		{"integer max", int64(9223372036854775807), nil, projectionInteger(9223372036854775807)},
		{"real", 2.5, nil, nil}, {"integral real", float64(2), nil, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var text nullableTextProjection
			var integer nullableI64Projection
			if e := pool.Reader.QueryRowContext(ctx, `SELECT ?,?`, tt.value, tt.value).Scan(&text, &integer); e != nil {
				t.Fatal(e)
			}
			a, _ := json.Marshal(text.value)
			b, _ := json.Marshal(tt.text)
			if string(a) != string(b) {
				t.Fatalf("text runtime fallback got%s want%s", a, b)
			}
			a, _ = json.Marshal(integer.value)
			b, _ = json.Marshal(tt.integer)
			if string(a) != string(b) {
				t.Fatalf("i64 runtime fallback got%s want%s", a, b)
			}
		})
	}
}
func projectionString(s string) *string { return &s }
func projectionInteger(i int64) *int64  { return &i }
func TestSourceOptionalDisplayNameRetainsDecodeFailureFallback(t *testing.T) {
	pool, s := privateStore(t)
	ctx := context.Background()
	execFixture(t, pool, `INSERT INTO users(id,username,password_hash,display_name,created_at)VALUES('u1','ada','fixture','Ada',?)`, fixtureStamp)
	insert(t, s, sourceArtifact("A", "w"))
	v := commit(t, s, sourceVersion("A", "fixture"), nil)
	for _, value := range []any{[]byte("Ada"), string([]byte{0xff})} {
		execFixture(t, pool, `UPDATE users SET display_name=? WHERE id='u1'`, value)
		a, e := s.RequireArtifact(ctx, "A")
		if e != nil {
			t.Fatal(e)
		}
		got, e := s.GetVersion(ctx, v.ID)
		if e != nil {
			t.Fatal(e)
		}
		if a.CreatedByName != nil || a.LastEditorName != nil || got.AuthorName != nil || s.UserDisplayName(ctx, "u1") != nil {
			t.Fatal("cosmetic decode fallback leaked incompatible/invalid text", a, got)
		}
	}
	execFixture(t, pool, `UPDATE users SET display_name='' WHERE id='u1'`)
	if name := s.UserDisplayName(ctx, "u1"); name == nil || *name != "ada" {
		t.Fatal("ordinary username fallback changed", name)
	}
}
