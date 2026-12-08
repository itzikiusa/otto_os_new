package adoption

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/state"
	"otto/internal/state/testfixture"
)

type adoptionFixtureMigrationReceipt struct {
	Version                          int64
	Description, Installed, Checksum string
	Success                          bool
	ExecutionNS                      int64
}

func adoptionFixtureMigrationLedger(t *testing.T, db *sql.DB, exactReceipts bool) []adoptionFixtureMigrationReceipt {
	t.Helper()
	rows, err := db.Query(`SELECT version,description,CAST(installed_on AS TEXT),success,hex(checksum),execution_time FROM _sqlx_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []adoptionFixtureMigrationReceipt
	for rows.Next() {
		var row adoptionFixtureMigrationReceipt
		if err := rows.Scan(&row.Version, &row.Description, &row.Installed, &row.Success, &row.Checksum, &row.ExecutionNS); err != nil {
			t.Fatal(err)
		}
		if !row.Success || len(row.Checksum) != 96 {
			t.Fatal("invalid production migration receipt", row.Version, row.Success, row.Checksum)
		}
		if !exactReceipts {
			row.Installed = ""
			row.ExecutionNS = 0
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(out) == 0 {
		t.Fatal("source fixture has no migration/checksum ledger")
	}
	return out
}

func adoptionFixtureSchema(t *testing.T, db *sql.DB) [][4]string {
	t.Helper()
	rows, err := db.Query(`SELECT type,name,tbl_name,COALESCE(sql,'') FROM sqlite_schema WHERE name NOT LIKE 'sqlite_%' ORDER BY type,name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out [][4]string
	for rows.Next() {
		var row [4]string
		if err := rows.Scan(&row[0], &row[1], &row[2], &row[3]); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// Inspect only a closed source-generation database. Immutable read-only mode
// cannot introduce WAL/SHM files or change the exact source hash pinned by tests.
func adoptionInspectClosedSource(t *testing.T, f preparedFixture, inspect func(*sql.DB)) {
	t.Helper()
	path := filepath.Join(f.input.SourceProfile, "otto.db")
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 {
		t.Fatal("source must be an ordinary private source/otto.db", info, err)
	}
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if _, err := os.Lstat(path + suffix); !os.IsNotExist(err) {
			t.Fatal("source fixture retained an open/uncheckpointed sidecar", suffix, err)
		}
	}
	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{"mode": {"ro"}, "immutable": {"1"}}
	u.RawQuery = q.Encode()
	db, err := sql.Open("sqlite3", u.String())
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	inspect(db)
}

func TestAdoptionSourceFixturesReuseOnlyPristineMigrationReceipts(t *testing.T) {
	first, second := fixture(t), fixture(t)
	var a, b []adoptionFixtureMigrationReceipt
	adoptionInspectClosedSource(t, first, func(db *sql.DB) { a = adoptionFixtureMigrationLedger(t, db, true) })
	adoptionInspectClosedSource(t, second, func(db *sql.DB) { b = adoptionFixtureMigrationLedger(t, db, true) })
	if !reflect.DeepEqual(a, b) {
		t.Fatal("source fixtures reran migration DDL instead of reusing one pristine initialization")
	}
	assertSources(t, first)
	assertSources(t, second)
}

func TestAdoptionSourceFixtureMatchesIndependentColdSchemaAndChecksums(t *testing.T) {
	f := currentHostFixture(t)
	cold, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "independent-cold.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer cold.Close()
	adoptionInspectClosedSource(t, f, func(db *sql.DB) {
		if !reflect.DeepEqual(adoptionFixtureSchema(t, db), adoptionFixtureSchema(t, cold.Reader)) {
			t.Fatal("pooled source fixture changed the actual production schema")
		}
		if !reflect.DeepEqual(adoptionFixtureMigrationLedger(t, db, false), adoptionFixtureMigrationLedger(t, cold.Reader, false)) {
			t.Fatal("pooled source fixture changed production migration/checksum coverage")
		}
	})
	assertSources(t, f)
}

func TestAdoptionSourceFixturesRetainIndependentRowsHashesAndCloseOwnership(t *testing.T) {
	first, second := currentHostFixture(t), currentHostFixture(t)
	firstPath, secondPath := filepath.Join(first.input.SourceProfile, "otto.db"), filepath.Join(second.input.SourceProfile, "otto.db")
	if firstPath == secondPath || fileSHA(t, firstPath) == fileSHA(t, secondPath) {
		t.Fatal("source generations share one database or seeded content identity")
	}
	var ids, hashes [2]string
	for index, f := range []preparedFixture{first, second} {
		adoptionInspectClosedSource(t, f, func(db *sql.DB) {
			if err := db.QueryRow(`SELECT id,password_hash FROM users WHERE username='copied-fixture-user'`).Scan(&ids[index], &hashes[index]); err != nil {
				t.Fatal(err)
			}
		})
	}
	if ids[0] == ids[1] || hashes[0] == hashes[1] {
		t.Fatal("source fixture shared seeded identity or reused the per-fixture password salt")
	}
	a, err := state.Open(context.Background(), firstPath)
	if err != nil {
		t.Fatal(err)
	}
	b, err := state.Open(context.Background(), secondPath)
	if err != nil {
		a.Close()
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := a.Writer.Exec(`CREATE TABLE adoption_fixture_first_only(value TEXT)`); err != nil {
		a.Close()
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := a.Reader.PingContext(context.Background()); err == nil {
		t.Fatal("closed original store remained usable")
	}
	if err := b.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("closing one source store retired another source owner", err)
	}
	var count int
	if err := b.Reader.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='adoption_fixture_first_only'`).Scan(&count); err != nil || count != 0 {
		t.Fatal("source DDL leaked into an independent generation", count, err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	third := currentHostFixture(t)
	adoptionInspectClosedSource(t, third, func(db *sql.DB) {
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='adoption_fixture_first_only'`).Scan(&count); err != nil || count != 0 {
			t.Fatal("a mutable source contaminated the pristine template", count, err)
		}
	})
	assertSources(t, second)
	assertSources(t, third)
}

func TestAdoptionSourceFixtureRetainsProductionChecksumRejection(t *testing.T) {
	f := currentHostFixture(t)
	path := filepath.Join(f.input.SourceProfile, "otto.db")
	store, err := state.Open(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Writer.Exec(`UPDATE _sqlx_migrations SET checksum=zeroblob(48) WHERE version=(SELECT MIN(version) FROM _sqlx_migrations)`); err != nil {
		store.Close()
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := state.Open(context.Background(), path)
	if reopened != nil {
		reopened.Close()
	}
	if err == nil {
		t.Fatal("source template bypassed actual migration checksum validation")
	}
	next := currentHostFixture(t)
	adoptionInspectClosedSource(t, next, func(db *sql.DB) { adoptionFixtureMigrationLedger(t, db, false) })
	assertSources(t, next)
}

func TestAdoptionSourceFixtureIsGenuineHistorical196(t *testing.T) {
	f := fixture(t)
	adoptionInspectClosedSource(t, f, func(db *sql.DB) {
		ledger := adoptionFixtureMigrationLedger(t, db, true)
		if len(ledger) != 195 || ledger[len(ledger)-1].Version != 196 {
			t.Fatal("legacy adoption source must physically contain only the195 immutable migrations through196")
		}
		var bindings int
		if err := db.QueryRow(`SELECT count(*) FROM sqlite_schema WHERE name='channel_conversation_bindings'`).Scan(&bindings); err != nil || bindings != 0 {
			t.Fatal("host197 schema leaked into legacy source fixture", bindings, err)
		}
	})
	assertSources(t, f)
}

func TestAdoptionSourceFixtureMatchesIndependentHistorical196SchemaAndChecksums(t *testing.T) {
	f := fixture(t)
	registry, err := testfixture.Source196Registry(filepath.Join("..", "state"))
	if err != nil {
		t.Fatal(err)
	}
	cold, err := testfixture.CreateSource196(context.Background(), filepath.Join("..", "state"), filepath.Join(t.TempDir(), "independent-source196.db"), registry)
	if err != nil {
		t.Fatal(err)
	}
	defer cold.Close()
	adoptionInspectClosedSource(t, f, func(db *sql.DB) {
		if !reflect.DeepEqual(adoptionFixtureSchema(t, db), adoptionFixtureSchema(t, cold)) {
			t.Fatal("historical template schema differs from independent cold196")
		}
		if !reflect.DeepEqual(adoptionFixtureMigrationLedger(t, db, false), adoptionFixtureMigrationLedger(t, cold, false)) {
			t.Fatal("historical template changed immutable source checksums")
		}
	})
	assertSources(t, f)
}
func TestAdoptionCurrentHostFixtureCannotEnterLegacyPrepare(t *testing.T) {
	f := currentHostFixture(t)
	if _, err := Prepare(context.Background(), f.input); err == nil {
		t.Fatal("current host fixture acquired legacy-source authority")
	}
	assertSources(t, f)
}
