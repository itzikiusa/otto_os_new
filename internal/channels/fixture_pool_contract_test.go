package channels

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/state"
)

type channelMigrationReceipt struct {
	Version                          int64
	Description, Installed, Checksum string
	Success                          bool
	ExecutionNS                      int64
}

func channelFixtureLedger(t *testing.T, s *state.Store, receipts bool) []channelMigrationReceipt {
	t.Helper()
	rows, e := s.Reader.Query(`SELECT version,description,CAST(installed_on AS TEXT),success,hex(checksum),execution_time FROM _sqlx_migrations ORDER BY version`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var out []channelMigrationReceipt
	for rows.Next() {
		var item channelMigrationReceipt
		if e = rows.Scan(&item.Version, &item.Description, &item.Installed, &item.Success, &item.Checksum, &item.ExecutionNS); e != nil {
			t.Fatal(e)
		}
		if !item.Success || len(item.Checksum) != 96 {
			t.Fatal("incomplete/invalid production migration receipt", item.Version, item.Success, item.Checksum)
		}
		if !receipts {
			item.Installed = ""
			item.ExecutionNS = 0
		}
		out = append(out, item)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	if len(out) == 0 {
		t.Fatal("no production migration ledger")
	}
	return out
}
func channelFixtureSchema(t *testing.T, s *state.Store) [][4]string {
	t.Helper()
	rows, e := s.Reader.Query(`SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY type,name`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var out [][4]string
	for rows.Next() {
		var item [4]string
		if e = rows.Scan(&item[0], &item[1], &item[2], &item[3]); e != nil {
			t.Fatal(e)
		}
		out = append(out, item)
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	return out
}
func channelFixturePath(t *testing.T, s *state.Store) string {
	t.Helper()
	rows, e := s.Reader.Query(`PRAGMA database_list`)
	if e != nil {
		t.Fatal(e)
	}
	defer rows.Close()
	var main string
	for rows.Next() {
		var index int
		var name, path string
		if e = rows.Scan(&index, &name, &path); e != nil {
			t.Fatal(e)
		}
		if name == "main" {
			main = path
		}
	}
	if e = rows.Err(); e != nil {
		t.Fatal(e)
	}
	if !filepath.IsAbs(main) {
		t.Fatal("fixture has no explicit private file", main)
	}
	return main
}

func TestChannelFeatureFixtureUsesOnePristineMigrationReceipt(t *testing.T) {
	_, _, first := bridgeFixture(t)
	_, _, second := bridgeFixture(t)
	// Receipt identity, not a wall-clock speed threshold: clones must preserve
	// the original full migration execution receipts instead of rerunning DDL.
	if !reflect.DeepEqual(channelFixtureLedger(t, first, true), channelFixtureLedger(t, second, true)) {
		t.Fatal("feature fixtures reran migrations instead of cloning one pristine initialization")
	}
}
func TestChannelFeatureFixtureMatchesIndependentColdSchemaAndChecksums(t *testing.T) {
	_, _, clone := bridgeFixture(t)
	fresh, e := state.Open(context.Background(), filepath.Join(t.TempDir(), "fresh-production.db"))
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	if !reflect.DeepEqual(channelFixtureSchema(t, clone), channelFixtureSchema(t, fresh)) {
		t.Fatal("feature template changed production schema")
	}
	if !reflect.DeepEqual(channelFixtureLedger(t, clone, false), channelFixtureLedger(t, fresh, false)) {
		t.Fatal("feature template changed migration/checksum contract")
	}
	path := channelFixturePath(t, clone)
	info, e := os.Stat(path)
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal("private DB mode", info, e)
	}
	info, e = os.Stat(filepath.Dir(path))
	if e != nil || info.Mode().Perm() != 0700 {
		t.Fatal("private DB parent mode", info, e)
	}
}
func TestChannelFeatureFixtureRowsDDLAndCloseStayIndependentlyOwned(t *testing.T) {
	b, r, first := bridgeFixture(t)
	_, secondRepo, second := bridgeFixture(t)
	path := channelFixturePath(t, first)
	if other := channelFixturePath(t, second); path == other {
		t.Fatal("fixtures share mutable DB file")
	}
	row := bridgeRow(t, r, "private-first", `{"source":"channel","channel":"slack","chat":"C","thread":"1.0"}`)
	if _, e := secondRepo.Get(context.Background(), row.ID); e == nil {
		t.Fatal("session leaked into independent fixture")
	}
	if _, e := first.Writer.Exec(`CREATE TABLE channel_fixture_only_first (value TEXT)`); e != nil {
		t.Fatal(e)
	}
	var count int
	if e := second.Reader.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='channel_fixture_only_first'`).Scan(&count); e != nil || count != 0 {
		t.Fatal("DDL leaked into second clone", count, e)
	}
	b.Close()
	if e := first.Close(); e != nil {
		t.Fatal(e)
	}
	if e := first.Reader.PingContext(context.Background()); e == nil {
		t.Fatal("closed original store still usable")
	}
	if e := second.Reader.PingContext(context.Background()); e != nil {
		t.Fatal("closing one clone closed another", e)
	}
	reopened, e := state.Open(context.Background(), path)
	if e != nil {
		t.Fatal("clone was not a normally production-reopenable database", e)
	}
	if e = reopened.Reader.QueryRow(`SELECT count(*) FROM sessions WHERE id=?`, row.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal("production reopen lost private rows", count, e)
	}
	if e = reopened.Close(); e != nil {
		t.Fatal(e)
	}
	_, _, third := bridgeFixture(t)
	if e := third.Reader.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='channel_fixture_only_first'`).Scan(&count); e != nil || count != 0 {
		t.Fatal("mutable clone contaminated pristine template", count, e)
	}
}
func TestChannelFeatureFixtureStillUsesProductionChecksumValidation(t *testing.T) {
	b, _, clone := bridgeFixture(t)
	path := channelFixturePath(t, clone)
	if _, e := clone.Writer.Exec(`UPDATE _sqlx_migrations SET checksum=zeroblob(48) WHERE version=(SELECT MIN(version) FROM _sqlx_migrations)`); e != nil {
		t.Fatal(e)
	}
	b.Close()
	if e := clone.Close(); e != nil {
		t.Fatal(e)
	}
	reopened, e := state.Open(context.Background(), path)
	if reopened != nil {
		_ = reopened.Close()
	}
	if e == nil {
		t.Fatal("cloned fixture bypassed production migration checksum validation")
	}
	_, _, next := bridgeFixture(t)
	channelFixtureLedger(t, next, false)
}
