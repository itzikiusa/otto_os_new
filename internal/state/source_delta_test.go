package state

import (
	"bytes"
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// Frozen independently from the implementation's embed: baseline inventory02a
// remains immutable; source1f adds migration0196 and Channels appends0197.
const scopePromptMigration = "0196_swarm_scope_prompt_editor.sql"
const scopePromptChecksum = "44c933d81fe3e734599d23f160fb413cabef57589b221e98e561f658cb1bd83528a43c4446d44e0b7510800332b30257"

type baselineMigration struct {
	Version int64  `json:"version"`
	File    string `json:"file"`
	SHA384  string `json:"sha384"`
}

func baseline196(t *testing.T) []baselineMigration {
	t.Helper()
	b, e := os.ReadFile("testdata/baseline-02a64019-migrations.json")
	if e != nil {
		t.Fatal(e)
	}
	var fixture struct {
		Source     string              `json:"source_commit"`
		Count      int                 `json:"migration_count"`
		Migrations []baselineMigration `json:"migrations"`
	}
	if e = json.Unmarshal(b, &fixture); e != nil {
		t.Fatal(e)
	}
	if fixture.Source != "02a64019b9f6fb9e12838be3dba61e40fdea87c5" || fixture.Count != 194 || len(fixture.Migrations) != 194 {
		t.Fatal("baseline fixture identity/count changed")
	}
	return fixture.Migrations
}
func TestSourceDelta196FrozenBytesAndBaselineChecksums(t *testing.T) {
	for _, m := range baseline196(t) {
		b, e := migrationFiles.ReadFile("migrations/" + m.File)
		if e != nil {
			t.Fatal(e)
		}
		sum := sha512.Sum384(b)
		if hex.EncodeToString(sum[:]) != m.SHA384 {
			t.Fatalf("immutable baseline migration%d changed", m.Version)
		}
	}
	b, e := migrationFiles.ReadFile("migrations/" + scopePromptMigration)
	if e != nil {
		t.Fatalf("frozen source1f migration196 missing: %v", e)
	}
	sum := sha512.Sum384(b)
	if hex.EncodeToString(sum[:]) != scopePromptChecksum {
		t.Fatal("source196 bytes/checksum differ from frozen1f")
	}
	bindingBytes, e := migrationFiles.ReadFile("migrations/0197_channel_conversation_bindings.sql")
	if e != nil {
		t.Fatal(e)
	}
	bindingSum := sha512.Sum384(bindingBytes)
	if hex.EncodeToString(bindingSum[:]) != "2ad095e86d7fc598208e06922ce52c6f5e7efe473701a6363b777e68535b32b89ace1f185e28c92598e241a1690bd029" {
		t.Fatal("append-only channel197 migration bytes changed")
	}
	native198Bytes, e := migrationFiles.ReadFile("migrations/0198_native_session_control.sql")
	if e != nil {
		t.Fatal(e)
	}
	native198Sum := sha512.Sum384(native198Bytes)
	if hex.EncodeToString(native198Sum[:]) != "b57c45a7a99886bb09c7665601c758b9ec0422b354a725e89a978c4fa5303a255612d53238a5cce272766656d3be5ff6" {
		t.Fatal("append-only native198 migration bytes changed")
	}
	native199Bytes, e := migrationFiles.ReadFile("migrations/0199_native_notice_journal.sql")
	if e != nil {
		t.Fatal(e)
	}
	native199Sum := sha512.Sum384(native199Bytes)
	if hex.EncodeToString(native199Sum[:]) != "bec07083317f87f17d29f233aac633cb4fe0fa58e45fcc4dae0f4dc4a463d1a21430939e0e0d6fc4c7a702f282ce97d4" {
		t.Fatal("append-only native199 migration bytes changed")
	}
	ms, e := migrations()
	if e != nil {
		t.Fatal(e)
	}
	if len(ms) != 207 {
		t.Fatalf("want194 baseline+source196+channel197+native198+notice199+scope232+namedProjects260+jenkinsControllers261+structuredRuntime262+composerDrafts263+workbenchDocsExported264+threadFlows265+runDebugSettings266+workflowPause267; got%d", len(ms))
	}
	releaseJenkins, err := releaseMigrationFiles.ReadFile("release_migrations/0243_jenkins_controllers.sql")
	if err != nil {
		t.Fatal(err)
	}
	if jenkins := ms[200]; jenkins.version != 261 || jenkins.checksum != sha512.Sum384(releaseJenkins) {
		t.Fatal("fresh Go Jenkins schema diverged from the signed release DDL")
	}
	releaseDrafts, err := releaseMigrationFiles.ReadFile("release_migrations/0205_runtime_composer_drafts.sql")
	if err != nil {
		t.Fatal(err)
	}
	if drafts := ms[202]; drafts.version != 263 || drafts.checksum != sha512.Sum384(releaseDrafts) {
		t.Fatal("fresh Go composer draft schema diverged from the signed release DDL")
	}
	releaseExport, err := releaseMigrationFiles.ReadFile("release_migrations/0219_workbench_docs_exported.sql")
	if err != nil {
		t.Fatal(err)
	}
	if exported := ms[203]; exported.version != 264 || exported.checksum != sha512.Sum384(releaseExport) {
		t.Fatal("fresh Go Workbench export column diverged from the signed release DDL")
	}
	releaseFlows, err := releaseMigrationFiles.ReadFile("release_migrations/0257_thread_flows.sql")
	if err != nil {
		t.Fatal(err)
	}
	if flows := ms[204]; flows.version != 265 || flows.checksum != sha512.Sum384(releaseFlows) {
		t.Fatal("fresh Go Thread Flow schema diverged from the signed release DDL")
	}
	if settings := ms[205]; settings.version != 266 || hex.EncodeToString(settings.checksum[:]) != "d0b2d817153b5aee8f11d1304daa864db321300b81d9547e432e0001a4499860af6a9a9771911f131bf7caae026d1fea" {
		t.Fatal("fresh Go Run/Debug schema bytes changed")
	}
	seen := map[int64]bool{}
	for _, m := range ms {
		if seen[m.version] {
			t.Fatalf("renumber/duplicate version%d", m.version)
		}
		seen[m.version] = true
	}
	if seen[57] || !seen[195] || !seen[196] || !seen[197] || !seen[198] || !seen[199] || !seen[232] || !seen[260] || !seen[261] || !seen[262] || !seen[263] || !seen[264] || !seen[265] || !seen[266] || !seen[267] || seen[257] || seen[205] || seen[219] || seen[243] {
		t.Fatal("baseline numbering gap or append boundary changed")
	}
}
func legacy196Rows(t *testing.T, d *sql.DB, suffix string) {
	t.Helper()
	stamp := "2026-10-23T00:00:00Z"
	queries := []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO swarms(id,workspace_id,name,description,created_by,created_at,updated_at)VALUES(?,?,'legacy swarm','saved swarm text',?,?,?)`, []any{"s" + suffix, "w", "origin", stamp, stamp}},
		{`INSERT INTO swarm_projects(id,swarm_id,workspace_id,name,description,goal_md,created_by,created_at,updated_at)VALUES(?,?,'w','legacy project','saved project text','saved goal',?,?,?)`, []any{"p" + suffix, "s" + suffix, "origin", stamp, stamp}},
		{`INSERT INTO swarm_tasks(id,project_id,swarm_id,workspace_id,title,description,created_by,created_at,updated_at)VALUES(?,?,?,'w','legacy task','saved task text',?,?,?)`, []any{"t" + suffix, "p" + suffix, "s" + suffix, "origin", stamp, stamp}},
	}
	for _, q := range queries {
		if _, e := d.Exec(q.sql, q.args...); e != nil {
			t.Fatal(e)
		}
	}
}
func assert196Nullable(t *testing.T, d *sql.DB) {
	t.Helper()
	for table, expected := range map[string][]string{"swarm_projects": {"prompt_updated_by", "prompt_updated_at"}, "swarms": {"prompt_updated_by", "prompt_updated_at"}, "swarm_tasks": {"prompt_updated_at"}} {
		rows, e := d.Query("PRAGMA table_info(" + table + ")")
		if e != nil {
			t.Fatal(e)
		}
		seen := map[string]bool{}
		for rows.Next() {
			var cid, notnull, pk int
			var name, kind string
			var defaultValue sql.NullString
			if e = rows.Scan(&cid, &name, &kind, &notnull, &defaultValue, &pk); e != nil {
				rows.Close()
				t.Fatal(e)
			}
			for _, column := range expected {
				if name == column {
					if kind != "TEXT" || notnull != 0 || defaultValue.Valid || pk != 0 {
						rows.Close()
						t.Fatalf("%s.%s must be nullable TEXT/no default", table, column)
					}
					seen[column] = true
				}
			}
		}
		if e = rows.Err(); e != nil {
			rows.Close()
			t.Fatal(e)
		}
		rows.Close()
		for _, column := range expected {
			if !seen[column] {
				t.Fatalf("missing additive column%s.%s", table, column)
			}
		}
	}
}
func assert196Ledger(t *testing.T, d *sql.DB) {
	t.Helper()
	for _, m := range baseline196(t) {
		var actual []byte
		if e := d.QueryRow("SELECT checksum FROM _sqlx_migrations WHERE version=?", m.Version).Scan(&actual); e != nil {
			t.Fatal(e)
		}
		if hex.EncodeToString(actual) != m.SHA384 {
			t.Fatalf("baseline ledger checksum%d changed", m.Version)
		}
	}
	var actual []byte
	var description string
	if e := d.QueryRow("SELECT checksum,description FROM _sqlx_migrations WHERE version=196 AND success=1").Scan(&actual, &description); e != nil {
		t.Fatal(e)
	}
	expected, e := hex.DecodeString(scopePromptChecksum)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(actual, expected) || description != "swarm scope prompt editor" {
		t.Fatal("SQLx196 identity/checksum not preserved")
	}
	if scalar(t, d, "SELECT count(*) FROM _sqlx_migrations WHERE version=57") != 0 {
		t.Fatal("numbering gap57 rewritten")
	}
}
func TestSourceDelta196UpgradePreservesLegacyRowsWritersAndReopen(t *testing.T) {
	d, p := historical(t, 195)
	legacy196Rows(t, d, "old")
	var before string
	if e := d.QueryRow(`SELECT json_array(title,description,created_by,prompt_updated_by) FROM swarm_tasks WHERE id='told'`).Scan(&before); e != nil {
		t.Fatal(e)
	}
	d.Close()
	s, e := Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	assert196Nullable(t, s.Reader)
	assert196Ledger(t, s.Reader)
	for _, q := range []string{`SELECT count(*) FROM swarm_projects WHERE id='pold' AND prompt_updated_by IS NULL AND prompt_updated_at IS NULL`, `SELECT count(*) FROM swarms WHERE id='sold' AND prompt_updated_by IS NULL AND prompt_updated_at IS NULL`, `SELECT count(*) FROM swarm_tasks WHERE id='told' AND prompt_updated_by IS NULL AND prompt_updated_at IS NULL`} {
		if scalar(t, s.Reader, q) != 1 {
			t.Fatal("existing prompt editor must remainNULL")
		}
	}
	var after string
	if e = s.Reader.QueryRow(`SELECT json_array(title,description,created_by,prompt_updated_by) FROM swarm_tasks WHERE id='told'`).Scan(&after); e != nil || after != before {
		t.Fatal("legacy saved row changed", e)
	}
	legacy196Rows(t, s.Writer, "new")
	for _, table := range []string{"swarms", "swarm_projects", "swarm_tasks"} {
		if scalar(t, s.Reader, fmt.Sprintf("SELECT count(*) FROM %s WHERE prompt_updated_at IS NULL", table)) != 2 {
			t.Fatal("old writer did not receiveNULL default")
		}
	}
	if _, e = s.Writer.Exec(`UPDATE swarms SET prompt_updated_by='editor',prompt_updated_at='2026-10-23T12:00:00Z' WHERE id='sold';UPDATE swarm_projects SET prompt_updated_by='project-editor',prompt_updated_at='2026-10-23T13:00:00Z' WHERE id='pold';UPDATE swarm_tasks SET prompt_updated_at='2026-10-23T14:00:00Z' WHERE id='told'`); e != nil {
		t.Fatal(e)
	}
	s.Close()
	s, e = Open(context.Background(), p)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	assert196Ledger(t, s.Reader)
	if scalar(t, s.Reader, `SELECT count(*) FROM swarms WHERE id='sold' AND prompt_updated_by='editor' AND prompt_updated_at='2026-10-23T12:00:00Z'`) != 1 {
		t.Fatal("new prompt metadata lost on reopen")
	}
	if scalar(t, s.Reader, "SELECT count(*) FROM _sqlx_migrations") != 207 {
		t.Fatal("reopen reapplied or rewrote migrations")
	}
	names, e := filepath.Glob(filepath.Join(filepath.Dir(p), "backups", "otto.db.pre-195-*"))
	if e != nil || len(names) != 1 {
		t.Fatal("upgrade must retain one195 before-image", e, len(names))
	}
}
