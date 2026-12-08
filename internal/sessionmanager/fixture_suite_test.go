package sessionmanager

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"otto/internal/state"
	"otto/internal/state/testfixture"
)

// Only fixture() feature consumers use the existing pristine template. Each
// clone is reopened by production state.Open and owns its DB/WAL/store/rows.
// Capture package temp authority before any individual test can override TMPDIR.
var sessionFeatureFixtures = testfixture.NewFeatureSuite()

func TestMain(m *testing.M) {
	code := m.Run()
	if err := sessionFeatureFixtures.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close owned session feature template:", err)
		code = 1
	}
	os.Exit(code)
}

func sessionFixtureDatabase(t *testing.T, store *state.Store) string {
	t.Helper()
	rows, err := store.Reader.Query(`PRAGMA database_list`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var main string
	for rows.Next() {
		var seq int
		var name, path string
		if err := rows.Scan(&seq, &name, &path); err != nil {
			t.Fatal(err)
		}
		if name == "main" {
			main = path
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if main == "" {
		t.Fatal("independent fixture main database missing")
	}
	return main
}

func sessionFixtureLedger(t *testing.T, store *state.Store) [][]string {
	t.Helper()
	rows, err := store.Reader.Query(`SELECT CAST(version AS TEXT),CAST(success AS TEXT),hex(checksum) FROM _sqlx_migrations ORDER BY version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ledger [][]string
	for rows.Next() {
		var version, success, checksum string
		if err := rows.Scan(&version, &success, &checksum); err != nil {
			t.Fatal(err)
		}
		if success != "1" || checksum == "" {
			t.Fatal("incomplete original migration authority", version, success, checksum)
		}
		ledger = append(ledger, []string{version, success, checksum})
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(ledger) == 0 {
		t.Fatal("fixture migration ledger absent")
	}
	return ledger
}

func TestSessionFeatureFixturesKeepDatabaseRowsAndCloseIndependent(t *testing.T) {
	first, _, _, _ := fixture(t)
	second, _, _, _ := fixture(t)
	a, b := first.repo.Pool(), second.repo.Pool()
	if a == b || a.Reader == b.Reader || a.Writer == b.Writer || first.events == second.events || first.providers == second.providers || first == second {
		t.Fatal("independent session fixtures shared mutable authorities")
	}
	pathA, pathB := sessionFixtureDatabase(t, a), sessionFixtureDatabase(t, b)
	infoA, err := os.Stat(pathA)
	if err != nil {
		t.Fatal(err)
	}
	infoB, err := os.Stat(pathB)
	if err != nil {
		t.Fatal(err)
	}
	if pathA == pathB || os.SameFile(infoA, infoB) || infoA.Mode().Perm() != 0600 || infoB.Mode().Perm() != 0600 {
		t.Fatal("fixture database identity/mode shared or unsafe", pathA, pathB)
	}
	for _, path := range []string{pathA, pathB} {
		parent, err := os.Stat(filepath.Dir(path))
		if err != nil || parent.Mode().Perm() != 0700 {
			t.Fatal("fixture clone directory is not private", err)
		}
	}
	ledger := sessionFixtureLedger(t, a)
	if !reflect.DeepEqual(ledger, sessionFixtureLedger(t, b)) {
		t.Fatal("independent clone migration metadata differs")
	}
	if _, err := a.Writer.Exec(`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('only-first-clone','only-first-clone','private','Only First',0,'now')`); err != nil {
		t.Fatal(err)
	}
	assertPristine := func(store *state.Store) {
		t.Helper()
		var count int
		if err := store.Reader.QueryRow(`SELECT count(*) FROM users WHERE id='only-first-clone'`).Scan(&count); err != nil || count != 0 {
			t.Fatal("mutable row leaked between cloned fixtures", count, err)
		}
		if err := store.Reader.QueryRow(`SELECT count(*) FROM mcp_profiles`).Scan(&count); err != nil || count != 5 {
			t.Fatal("source default profile seeds lost", count, err)
		}
	}
	assertPristine(b)
	if _, _, err := first.ShutdownForRestart(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if err := b.Reader.PingContext(context.Background()); err != nil {
		t.Fatal("closing first fixture closed second", err)
	}
	third, _, _, _ := fixture(t)
	assertPristine(third.repo.Pool())
	if !reflect.DeepEqual(ledger, sessionFixtureLedger(t, third.repo.Pool())) {
		t.Fatal("mutable clone contaminated pristine migration template")
	}
}
