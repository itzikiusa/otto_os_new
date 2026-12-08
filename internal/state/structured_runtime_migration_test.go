package state

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
)

func TestStructuredRuntimeRewriteSchemaAndReleaseLedger(t *testing.T) {
	ctx := context.Background()
	fresh, _ := openTest(t)
	releasePath := existingReleaseFixture(t)
	oldRelease, err := sql.Open("sqlite3", dsn(releasePath, true))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { oldRelease.Close() })
	originalLedger := existingLedgerWitness(t, oldRelease)
	releaseSchema := structuredRuntimeSchemaWitness(t, oldRelease)
	if got := structuredRuntimeSchemaWitness(t, fresh.Reader); got != releaseSchema {
		t.Fatalf("rewrite structured schema differs from the release\ngot: %s\nwant: %s", got, releaseSchema)
	}
	if err := oldRelease.Close(); err != nil {
		t.Fatal(err)
	}
	release, err := OpenExistingProfile(ctx, releasePath, ExistingRelease0710)
	if err != nil {
		t.Fatal(err)
	}
	defer release.Close()
	if existingLedgerWitness(t, release.Reader) != originalLedger ||
		structuredRuntimeSchemaWitness(t, release.Reader) != releaseSchema ||
		scalar(t, release.Reader, "SELECT count(*) FROM _otto_go_migrations") != 3 {
		t.Fatal("rewrite structured migration changed the release ledger or extensions")
	}
	if scalar(t, fresh.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=262 AND success=1 AND length(checksum)=48") != 1 ||
		scalar(t, fresh.Reader, "SELECT count(*) FROM agent_runtime_sessions") != 0 ||
		scalar(t, fresh.Reader, "SELECT count(*) FROM agent_runtime_entities") != 0 {
		t.Fatal("fresh structured tables or SQLx receipt are missing")
	}
}

// Include released column order, affinity, defaults, foreign keys and every
// named index definition (including its expression and partial predicate).
func structuredRuntimeSchemaWitness(t *testing.T, d *sql.DB) string {
	t.Helper()
	const query = `SELECT signature FROM (
		SELECT json_array('column',tab.name,col.cid,col.name,col.type,col."notnull",col.dflt_value,col.pk) AS signature
		FROM sqlite_schema tab JOIN pragma_table_info(tab.name) col
		WHERE tab.type='table' AND tab.name IN ('agent_runtime_sessions','agent_runtime_entities')
		UNION ALL
		SELECT json_array('fk',tab.name,fk.id,fk.seq,fk."table",fk."from",fk."to",fk.on_update,fk.on_delete,fk."match")
		FROM sqlite_schema tab JOIN pragma_foreign_key_list(tab.name) fk
		WHERE tab.type='table' AND tab.name IN ('agent_runtime_sessions','agent_runtime_entities')
	) ORDER BY signature`
	rows, err := d.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var witness strings.Builder
	for rows.Next() {
		var record string
		if err := rows.Scan(&record); err != nil {
			t.Fatal(err)
		}
		witness.WriteString(record)
		witness.WriteByte('\n')
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if witness.Len() == 0 {
		t.Fatal("structured schema is missing")
	}
	if err := rows.Close(); err != nil {
		t.Fatal(err)
	}
	indexes, err := d.Query(`SELECT sql FROM sqlite_schema WHERE type='index' AND sql IS NOT NULL
		AND tbl_name IN ('agent_runtime_sessions','agent_runtime_entities') ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer indexes.Close()
	for indexes.Next() {
		var statement string
		if err := indexes.Scan(&statement); err != nil {
			t.Fatal(err)
		}
		ddl := strings.Join(strings.Fields(statement), " ")
		witness.WriteString(strings.Replace(ddl, "CREATE INDEX IF NOT EXISTS ", "CREATE INDEX ", 1))
		witness.WriteByte('\n')
	}
	if err := indexes.Err(); err != nil {
		t.Fatal(err)
	}
	return witness.String()
}

func TestStructuredRuntimeRewriteUpgradeAndOrdinaryRollback(t *testing.T) {
	ctx := context.Background()
	prior, path := priorStructuredRuntimeRewrite(t)
	preimage := existingLedgerWitness(t, prior)
	if err := prior.Close(); err != nil {
		t.Fatal(err)
	}
	upgraded, err := OpenExistingProfile(ctx, path, ExistingRewrite)
	if err != nil {
		t.Fatal(err)
	}
	upgradedLedger := existingLedgerWitness(t, upgraded.Reader)
	if !strings.HasPrefix(upgradedLedger, preimage+";") ||
		scalar(t, upgraded.Reader, "SELECT count(*) FROM _sqlx_migrations WHERE version=262 AND success=1") != 1 {
		upgraded.Close()
		t.Fatal("rewrite upgrade changed its authenticated prefix or lost the structured migration")
	}
	_, err = upgraded.Writer.Exec(`
		INSERT INTO users(id,username,password_hash,display_name,created_at) VALUES ('owner','owner','test-hash','Owner','2026-12-06T00:00:00Z');
		INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('ws','Workspace','/fixture/ws','2026-12-06T00:00:00Z');
		INSERT INTO agent_runtime_sessions(id,workspace_id,provider,title,cwd,created_by,created_at,last_active_at,native_thread_id)
		VALUES ('thread','ws','codex','Saved','/fixture/ws','owner','2026-12-06T00:00:00Z','2026-12-06T00:00:00Z','native-thread');
		INSERT INTO agent_runtime_entities(session_id,kind,entity_id,sequence,payload_json)
		VALUES ('thread','go_continuation','control',1,'{"phase":"ready"}')`)
	if closeErr := upgraded.Close(); err != nil || closeErr != nil {
		t.Fatalf("seed structured state or close: %v / %v", err, closeErr)
	}
	registry, err := migrations()
	if err != nil {
		t.Fatal(err)
	}
	boundary := 0
	for boundary < len(registry) && registry[boundary].version < 262 {
		boundary++
	}
	if boundary == len(registry) || registry[boundary].version != 262 {
		t.Fatal("structured migration is missing")
	}
	older := registry[:boundary]
	rollback, err := openPools(ctx, path, false, func(ctx context.Context, d *sql.DB, path string) error {
		return bootstrapWithMigrations(ctx, d, path, older)
	})
	if err != nil {
		t.Fatal(err)
	}
	if existingLedgerWitness(t, rollback.Reader) != upgradedLedger ||
		scalar(t, rollback.Reader, `SELECT count(*) FROM agent_runtime_entities
			WHERE session_id='thread' AND kind='go_continuation' AND payload_json='{"phase":"ready"}'`) != 1 ||
		scalar(t, rollback.Reader, `SELECT count(*) FROM agent_runtime_sessions WHERE id='thread' AND native_thread_id='native-thread'
			AND closed=0 AND seq_reserved=0 AND last_seq=0 AND title_auto=0 AND access_mode='approval-required'`) != 1 {
		rollback.Close()
		t.Fatal("ordinary prior boot changed the new ledger or saved projection")
	}
	if _, err := readExistingLedger(ctx, rollback.Reader, ExistingRewrite, older); !errors.Is(err, errUnqualifiedExistingProfile) {
		rollback.Close()
		t.Fatalf("old explicit rewrite admission accepted a future registry: %v", err)
	}
	if err := rollback.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if existingLedgerWitness(t, reopened.Reader) != upgradedLedger {
		t.Fatal("current ordinary reopen replayed structured migration")
	}
	if _, err := reopened.Writer.Exec(`DELETE FROM workspaces WHERE id='ws'`); err != nil {
		t.Fatal(err)
	}
	if scalar(t, reopened.Reader, "SELECT count(*) FROM agent_runtime_sessions") != 0 ||
		scalar(t, reopened.Reader, "SELECT count(*) FROM agent_runtime_entities") != 0 {
		t.Fatal("workspace deletion did not cascade through structured entities")
	}
}

func TestStructuredRuntimeRewriteCollisionRollsBack(t *testing.T) {
	prior, path := priorStructuredRuntimeRewrite(t)
	preimage := existingLedgerWitness(t, prior)
	if _, err := prior.Exec(`CREATE TABLE agent_runtime_entities (legacy TEXT NOT NULL); INSERT INTO agent_runtime_entities VALUES ('preserve')`); err != nil {
		t.Fatal(err)
	}
	if err := prior.Close(); err != nil {
		t.Fatal(err)
	}
	if store, err := Open(context.Background(), path); err == nil || !strings.Contains(err.Error(), "agent_runtime_entities already exists") {
		if store != nil {
			store.Close()
		}
		t.Fatalf("structured collision did not fail the migration: %v", err)
	}
	disk, err := sql.Open("sqlite3", dsn(path, true))
	if err != nil {
		t.Fatal(err)
	}
	defer disk.Close()
	if existingLedgerWitness(t, disk) != preimage ||
		scalar(t, disk, "SELECT count(*) FROM sqlite_schema WHERE name='agent_runtime_sessions'") != 0 ||
		scalar(t, disk, "SELECT count(*) FROM agent_runtime_entities WHERE legacy='preserve'") != 1 {
		t.Fatal("failed structured migration changed the ledger or the colliding object")
	}
}

func priorStructuredRuntimeRewrite(t *testing.T) (*sql.DB, string) {
	t.Helper()
	db, path := historical(t, 261)
	scope, err := readMigration(releaseMigrationFiles, "release_migrations", "0232_mcp_server_scope.sql")
	if err != nil {
		t.Fatal(err)
	}
	if err := applyMigration(context.Background(), db, scope); err != nil {
		t.Fatal(err)
	}
	return db, path
}
