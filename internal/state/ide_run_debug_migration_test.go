package state

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIDERunDebug0266CopiedProfileOrdinaryRollback(t *testing.T) {
	ctx := context.Background()
	registry, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	if len(registry) < 206 || registry[204].version != 265 || registry[205].version != 266 {
		t.Fatal("expected the exact 0265 predecessor and the 0266 Debug append")
	}
	previous := registry[:205]
	originalPath := filepath.Join(t.TempDir(), "otto.db")
	original, err := sql.Open("sqlite3", originalPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := bootstrapWithMigrations(ctx, original, originalPath, previous); err != nil {
		original.Close()
		t.Fatal(err)
	}
	const flow = `{"instructions":"preserved 0265","default_step_budget_secs":600}`
	if _, err := original.Exec(`INSERT INTO thread_flow_presets
		VALUES('feature-implementation@fixture-workspace','fixture-workspace','Saved prior flow',
		'unchanged','feature','split','/fixture',1,?,'fixture-owner','2026-12-05T00:00:00Z','2026-12-06T00:00:00Z')`, flow); err != nil {
		original.Close()
		t.Fatal(err)
	}
	prefix := existingLedgerWitness(t, original)
	if err := original.Close(); err != nil {
		t.Fatal(err)
	}

	copyClosedProfile := func(src string) (string, []byte) {
		t.Helper()
		for _, suffix := range []string{"-wal", "-shm", "-journal"} {
			if _, err := os.Stat(src + suffix); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("profile must be closed before copy (%s): %v", suffix, err)
			}
		}
		b, err := os.ReadFile(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(t.TempDir(), "otto.db")
		if err := os.WriteFile(dst, b, 0600); err != nil {
			t.Fatal(err)
		}
		return dst, b
	}
	candidatePath, originalBytes := copyClosedProfile(originalPath)
	candidate, err := OpenExistingProfile(ctx, candidatePath, ExistingRewrite)
	if err != nil {
		t.Fatal(err)
	}
	ledger := existingLedgerWitness(t, candidate.Reader)
	count, ledgerErr := readExistingLedger(ctx, candidate.Reader, ExistingRewrite, registry)
	if !strings.HasPrefix(ledger, prefix+";") || ledgerErr != nil || count != len(registry) {
		candidate.Close()
		t.Fatalf("upgrade changed the 0265 prefix or did not append the full registry: count=%d err=%v", count, ledgerErr)
	}
	_, err = candidate.Writer.Exec(`
		INSERT INTO ide_project_environments(project_key,root_path,inherit_shell_env,env_vars_json)
		VALUES('local:/fixture','/fixture',0,'[{"key":"FIXTURE","value":"demo"}]');
		INSERT INTO ide_run_configs(id,project_key,root_path,name,runner,args_json,build_flags_json,
			inherit_shell_env,toolchain_id,compound_ids_json)
		VALUES('config','local:/fixture','/fixture','Debug fixture','go_run','["run","."]',
			'["-tags","fixture"]',0,'fixture-sdk','["fixture-child"]');`)
	if closeErr := candidate.Close(); err != nil || closeErr != nil {
		t.Fatalf("save Debug rows or close candidate: %v / %v", err, closeErr)
	}

	rollbackPath, upgradedBytes := copyClosedProfile(candidatePath)
	readback := func(store *Store) {
		t.Helper()
		defer func() {
			if err := store.Close(); err != nil {
				t.Error(err)
			}
		}()
		q := store.Reader
		if existingLedgerWitness(t, q) != ledger ||
			scalar(t, q, `SELECT count(*) FROM thread_flow_presets
				WHERE id='feature-implementation@fixture-workspace' AND name='Saved prior flow'
				AND config_json='{"instructions":"preserved 0265","default_step_budget_secs":600}'`) != 1 ||
			scalar(t, q, `SELECT count(*) FROM ide_project_environments WHERE project_key='local:/fixture'
				AND root_path='/fixture' AND inherit_shell_env=0 AND env_vars_json='[{"key":"FIXTURE","value":"demo"}]'`) != 1 ||
			scalar(t, q, `SELECT count(*) FROM ide_run_configs WHERE id='config' AND project_key='local:/fixture'
				AND root_path='/fixture' AND name='Debug fixture' AND runner='go_run' AND args_json='["run","."]'
				AND build_flags_json='["-tags","fixture"]' AND inherit_shell_env=0 AND toolchain_id='fixture-sdk'
				AND compound_ids_json='["fixture-child"]'`) != 1 {
			t.Fatal("rollback or current reopen changed Debug data, 0265 data or the migration ledger")
		}
	}
	if _, err := inspectExistingProfile(ctx, rollbackPath, ExistingRewrite, previous, nil); !errors.Is(err, errUnqualifiedExistingProfile) ||
		!strings.Contains(err.Error(), "SQLx migration 266") {
		t.Fatalf("strict preceding registry must refuse migration 0266: %v", err)
	}
	if _, err := cleanExistingDatabase(rollbackPath); err != nil {
		t.Fatal(err)
	}
	if after, err := os.ReadFile(rollbackPath); err != nil || !bytes.Equal(after, upgradedBytes) {
		t.Fatalf("read-only strict prior refusal changed the copied bytes: %v", err)
	}

	ordinaryPrior, err := openPools(ctx, rollbackPath, false, func(ctx context.Context, d *sql.DB, path string) error {
		return bootstrapWithMigrations(ctx, d, path, previous)
	})
	if err != nil {
		t.Fatal(err)
	}
	readback(ordinaryPrior)
	reopened, err := OpenExistingProfile(ctx, rollbackPath, ExistingRewrite)
	if err != nil {
		t.Fatal(err)
	}
	readback(reopened)
	if after, err := os.ReadFile(originalPath); err != nil || !bytes.Equal(after, originalBytes) {
		t.Fatalf("private copy chain changed the original 0265 profile bytes: %v", err)
	}
}
