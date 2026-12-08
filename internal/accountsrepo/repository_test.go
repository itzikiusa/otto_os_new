package accountsrepo

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/state"
)

func fixture(t *testing.T) (*ProviderAccountsRepo, *state.Store) {
	t.Helper()
	s, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "accounts.db"))
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { s.Close() })
	for _, u := range []string{"alice", "bob"} {
		if _, e = s.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES(?,?,'fixture',?,0,'2026-01-01T00:00:00Z')`, u, u, u); e != nil {
			t.Fatal(e)
		}
	}
	return New(s), s
}
func requireKind(t *testing.T, e error, k core.Kind) {
	t.Helper()
	var v core.Error
	if !errors.As(e, &v) || v.Kind != k {
		t.Fatalf("wanted error kind %v, got %v", k, e)
	}
}
func TestOwnerScopeOrderingAndMetadata(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	for _, v := range [][3]string{{"alice", "codex", "  Work\u2003"}, {"alice", "claude", "Z"}, {"alice", "claude", "A"}, {"bob", "codex", "Work"}} {
		if _, e := r.Create(ctx, v[0], v[1], v[2]); e != nil {
			t.Fatal(e)
		}
	}
	all, e := r.List(ctx, "alice")
	if e != nil {
		t.Fatal(e)
	}
	if len(all) != 3 || all[0].Label != "A" || all[1].Label != "Z" || all[2].Label != "Work" {
		t.Fatalf("ordering/trimming: %+v", all)
	}
	got, e := r.Get(ctx, "alice", all[2].ID)
	if e != nil {
		t.Fatal(e)
	}
	if got.Provider != "codex" || len(got.ID) != 26 || got.CreatedAt.Unix() == 0 {
		t.Fatal("metadata not retained")
	}
	_, e = r.Get(ctx, "bob", got.ID)
	requireKind(t, e, core.NotFound)
	_, e = r.Get(ctx, "alice", "missing")
	requireKind(t, e, core.NotFound)
	if all, e = r.List(ctx, "missing"); e != nil || all == nil || len(all) != 0 {
		t.Fatalf("empty list %v %v", all, e)
	}
	raw, e := json.Marshal(got)
	if e != nil {
		t.Fatal(e)
	}
	var fields map[string]any
	if e = json.Unmarshal(raw, &fields); e != nil {
		t.Fatal(e)
	}
	if len(fields) != 4 {
		t.Fatalf("metadata JSON fields: %s", raw)
	}
	var stored string
	if e = s.Reader.QueryRow(`SELECT created_at FROM provider_accounts WHERE id=?`, got.ID).Scan(&stored); e != nil {
		t.Fatal(e)
	}
	parsed, e := chronotime.ParseRFC3339(stored)
	if e != nil || !parsed.Equal(got.CreatedAt) {
		t.Fatal("timestamp roundtrip")
	}
}
func TestValidationUniqueConstraintsAndForeignKey(t *testing.T) {
	r, _ := fixture(t)
	ctx := context.Background()
	for _, v := range [][2]string{{"shell", "label"}, {"Claude", "label"}, {"codex", " \n\t"}, {"claude", strings.Repeat("界", 81)}} {
		_, e := r.Create(ctx, "alice", v[0], v[1])
		requireKind(t, e, core.Invalid)
	}
	if _, e := r.Create(ctx, "alice", "codex", strings.Repeat("界", 80)); e != nil {
		t.Fatal(e)
	}
	if _, e := r.Create(ctx, "alice", "codex", "Work"); e != nil {
		t.Fatal(e)
	}
	_, e := r.Create(ctx, "alice", "codex", " Work ")
	requireKind(t, e, core.Conflict)
	for _, v := range [][3]string{{"bob", "codex", "Work"}, {"alice", "claude", "Work"}, {"alice", "codex", "work"}} {
		if _, e = r.Create(ctx, v[0], v[1], v[2]); e != nil {
			t.Fatal(e)
		}
	}
	_, e = r.Create(ctx, "unknown", "codex", "valid")
	requireKind(t, e, core.Internal)
}
func TestMalformedTimestampFailsWholeListAndGet(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	a, e := r.Create(ctx, "alice", "claude", "A")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE provider_accounts SET created_at='invalid' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	_, e = r.List(ctx, "alice")
	requireKind(t, e, core.Internal)
	_, e = r.Get(ctx, "alice", a.ID)
	requireKind(t, e, core.Internal)
}
func TestCoreRequestModelsRequiredFieldsAndUnknownFields(t *testing.T) {
	for _, raw := range []string{`{}`, `{"provider":"codex"}`, `{"provider":null,"label":"Work"}`, `{"provider":"codex","label":null}`} {
		var v CreateProviderAccount
		if e := json.Unmarshal([]byte(raw), &v); e == nil {
			t.Fatalf("accepted invalid create %s", raw)
		}
	}
	var c CreateProviderAccount
	if e := json.Unmarshal([]byte(`{"provider":"shell","label":"","unknown":1}`), &c); e != nil {
		t.Fatal(e)
	} // validation belongs to Create, not deserialization
	for _, raw := range []string{`{}`, `{"workspace_id":null}`, `{"workspace_id":5}`} {
		var v LoginProviderAccount
		if e := json.Unmarshal([]byte(raw), &v); e == nil {
			t.Fatalf("accepted invalid login %s", raw)
		}
	}
	var l LoginProviderAccount
	if e := json.Unmarshal([]byte(`{"workspace_id":"","unknown":true}`), &l); e != nil {
		t.Fatal(e)
	}
	for _, raw := range []string{`{}`, `{"id":"a","provider":"codex","label":"A","created_at":null}`} {
		var v ProviderAccount
		if e := json.Unmarshal([]byte(raw), &v); e == nil {
			t.Fatalf("accepted invalid account %s", raw)
		}
	}
}
func TestContextCancellation(t *testing.T) {
	r, _ := fixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, e := r.List(ctx, "alice"); e == nil {
		t.Fatal("cancelled list succeeded")
	}
	if _, e := r.Get(ctx, "alice", "missing"); e == nil {
		t.Fatal("cancelled get succeeded")
	}
	if _, e := r.Create(ctx, "alice", "codex", "Work"); e == nil {
		t.Fatal("cancelled create succeeded")
	}
}

func TestTimestampNormalizesUTCAndOwnerDeletionCascades(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	a, e := r.Create(ctx, "alice", "codex", "A")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE provider_accounts SET created_at='2026-10-23T12:34:56.123456789+03:00' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, "alice", a.ID)
	if e != nil {
		t.Fatal(e)
	}
	ordinary, e := got.CreatedAt.ToTime()
	if e != nil || ordinary.Location() != time.UTC || ordinary.Hour() != 9 || got.CreatedAt.Nanosecond() != 123456789 {
		t.Fatal("UTC timestamp fidelity")
	}
	if _, e = s.Writer.Exec(`DELETE FROM users WHERE id='alice'`); e != nil {
		t.Fatal(e)
	}
	_, e = r.Get(ctx, "alice", a.ID)
	requireKind(t, e, core.NotFound)
}
func TestClosedStoreErrorsRemainInternal(t *testing.T) {
	r, s := fixture(t)
	if e := s.Close(); e != nil {
		t.Fatal(e)
	}
	_, e := r.List(context.Background(), "alice")
	requireKind(t, e, core.Internal)
	_, e = r.Get(context.Background(), "alice", "missing")
	requireKind(t, e, core.Internal)
	_, e = r.Create(context.Background(), "alice", "codex", "A")
	requireKind(t, e, core.Internal)
}

func TestModelFieldNamesAreExactAndDuplicatesRejected(t *testing.T) {
	var create CreateProviderAccount
	if e := json.Unmarshal([]byte(`{"provider":"codex","Provider":"shell","label":"Work","LABEL":"other"}`), &create); e != nil || create.Provider != "codex" || create.Label != "Work" {
		t.Fatal("unknown differently-cased fields must be ignored", create, e)
	}
	for _, raw := range []string{`{"provider":"codex","provider":"claude","label":"Work"}`, `{"provider":"codex","label":"Work","label":"Other"}`} {
		if e := json.Unmarshal([]byte(raw), &create); e == nil {
			t.Fatal("duplicate known field accepted")
		}
	}
	var login LoginProviderAccount
	if e := json.Unmarshal([]byte(`{"workspace_id":"w","WORKSPACE_ID":"other"}`), &login); e != nil || login.WorkspaceID != "w" {
		t.Fatal("login key casing", login, e)
	}
	if e := json.Unmarshal([]byte(`{"workspace_id":"w","workspace_id":"other"}`), &login); e == nil {
		t.Fatal("duplicate workspace field accepted")
	}
}

func TestChronoSQLLeapStrictAndSerdeFormatting(t *testing.T) {
	r, s := fixture(t)
	ctx := context.Background()
	a, e := r.Create(ctx, "alice", "codex", "Chrono")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Writer.Exec(`UPDATE provider_accounts SET created_at='2016-07-08t05:05:60.123456789987+02:00' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	got, e := r.Get(ctx, "alice", a.ID)
	if e != nil {
		t.Fatal("source SQL leap timestamp rejected", e)
	}
	raw, e := json.Marshal(got)
	if e != nil || !strings.Contains(string(raw), `"created_at":"2016-07-08T03:05:60.123456789Z"`) {
		t.Fatal("leap identity/format", string(raw), e)
	}
	if e = json.Unmarshal([]byte(`{"id":"a","provider":"codex","label":"A","created_at":"+10000-01-01T00:00:00Z"}`), &got); e != nil {
		t.Fatal("serde extended year rejected", e)
	}
	if _, e = s.Writer.Exec(`UPDATE provider_accounts SET created_at='+10000-01-01T00:00:00Z' WHERE id=?`, a.ID); e != nil {
		t.Fatal(e)
	}
	_, e = r.Get(ctx, "alice", a.ID)
	requireKind(t, e, core.Internal)
	if e = json.Unmarshal([]byte(`{"id":"a","provider":"codex","label":"A","created_at":"2026-01-01T00:00:00.250Z"}`), &got); e != nil {
		t.Fatal(e)
	}
	raw, e = json.Marshal(got)
	if e != nil || !strings.Contains(string(raw), `.250Z`) {
		t.Fatal("source AutoSi precision", string(raw), e)
	}
}

func TestSerdePositionalAndKnownUnicode(t *testing.T) {
	var create CreateProviderAccount
	if e := json.Unmarshal([]byte(`["codex","Work"]`), &create); e != nil || create.Provider != "codex" || create.Label != "Work" {
		t.Fatal("source positional create", create, e)
	}
	var login LoginProviderAccount
	if e := json.Unmarshal([]byte(`["w"]`), &login); e != nil || login.WorkspaceID != "w" {
		t.Fatal("source positional login", login, e)
	}
	var a ProviderAccount
	if e := json.Unmarshal([]byte(`["a","codex","Work","2026-01-01T00:00:00.250Z"]`), &a); e != nil {
		t.Fatal("source positional account", e)
	}
	for _, raw := range []string{`{"provider":"codex","label":"\ud800"}`, `{"provider":"codex","label":"Work","bad\ud800":"ignored"}`} {
		if e := json.Unmarshal([]byte(raw), &create); e == nil {
			t.Fatal("malformed known string/key accepted")
		}
	}
	if e := json.Unmarshal([]byte(`{"provider":"codex","label":"Work","ignored":"\ud800"}`), &create); e != nil {
		t.Fatal("source ignored-value tolerance", e)
	}
}
