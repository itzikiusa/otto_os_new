package projectsrepo_test

import (
	"context"
	"crypto/sha512"
	"database/sql"
	"encoding/json"
	"os"
	"otto/internal/core"
	"otto/internal/projectsrepo"
	"otto/internal/sessionsrepo"
	"otto/internal/state"
	"otto/internal/swarmrepo"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// Apply the same immutable pre-134 registry as the Rust fixture. Reopening with
// the real Store additionally verifies its genuine ledger and upgrade boundary.
func TestSourceMigrationPreservesLegacyProjectAndBackfillsSwarmMembership(t *testing.T) {
	path := filepath.Join(t.TempDir(), "historical.sqlite")
	d, e := sql.Open("sqlite3", path)
	if e != nil {
		t.Fatal(e)
	}
	defer d.Close()
	if _, e = d.Exec(`CREATE TABLE _sqlx_migrations(version BIGINT PRIMARY KEY,description TEXT NOT NULL,installed_on TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,success BOOLEAN NOT NULL,checksum BLOB NOT NULL,execution_time BIGINT NOT NULL)`); e != nil {
		t.Fatal(e)
	}
	files, e := filepath.Glob("../state/migrations/*.sql")
	if e != nil {
		t.Fatal(e)
	}
	for _, file := range files {
		parts := strings.SplitN(strings.TrimSuffix(filepath.Base(file), ".sql"), "_", 2)
		version, e := strconv.ParseInt(parts[0], 10, 64)
		if e != nil {
			t.Fatal(e)
		}
		if version >= 134 {
			continue
		}
		body, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		tx, e := d.Begin()
		if e != nil {
			t.Fatal(e)
		}
		if _, e = tx.Exec(string(body)); e != nil {
			tx.Rollback()
			t.Fatalf("migration %d: %v", version, e)
		}
		hash := sha512.Sum384(body)
		if _, e = tx.Exec(`INSERT INTO _sqlx_migrations(version,description,success,checksum,execution_time)VALUES(?,?,1,?,0)`, version, strings.ReplaceAll(parts[1], "_", " "), hash[:]); e != nil {
			tx.Rollback()
			t.Fatal(e)
		}
		if e = tx.Commit(); e != nil {
			t.Fatal(e)
		}
	}
	if _, e = d.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES ('user','user','x','2026-01-01T00:00:00Z');
 INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('one','one','/tmp','2026-01-01T00:00:00Z');
 INSERT INTO swarm_projects(id,swarm_id,workspace_id,name,goal_md,story_id,integration_branch,created_by,created_at,updated_at) VALUES ('project','team','one','Legacy','Preserved goal','story','integration/keep','user','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
 INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES ('session','one','agent','codex','Worker','idle','/tmp','user','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{"source":"swarm","keep":true}');
 INSERT INTO swarm_runs(id,swarm_id,workspace_id,project_id,agent_id,session_id,kind,trigger,status,enqueued_at) VALUES ('run','team','one','project','agent','session','task','manual','done','2026-01-01T00:00:00Z');`); e != nil {
		t.Fatal(e)
	}
	if e = d.Close(); e != nil {
		t.Fatal(e)
	}
	s, e := state.Open(context.Background(), path)
	if e != nil {
		t.Fatal(e)
	}
	defer s.Close()
	ctx := context.Background()
	old, e := swarmrepo.New(s).GetProject(ctx, "project")
	if e != nil || old.SwarmID != "team" || old.GoalMD == nil || *old.GoalMD != "Preserved goal" || old.StoryID == nil || *old.StoryID != "story" || old.IntegrationBranch == nil || *old.IntegrationBranch != "integration/keep" {
		t.Fatal(old, e)
	}
	member, e := sessionsrepo.New(s).Get(ctx, "session")
	if e != nil {
		t.Fatal(e)
	}
	var meta map[string]any
	if e = json.Unmarshal(member.Meta, &meta); e != nil {
		t.Fatal(e)
	}
	if meta["project_id"] != "project" || meta["keep"] != true {
		t.Fatal(meta)
	}
	repo := projectsrepo.New(s)
	common, e := repo.Get(ctx, "project")
	if e != nil || common.InstructionsMD != "" || common.ContextVersion != 1 {
		t.Fatal(common, e)
	}
	free, e := repo.Create(ctx, "one", "user", input())
	if e != nil {
		t.Fatal(e)
	}
	_, e = swarmrepo.New(s).GetProject(ctx, free.ID)
	requireKind(t, e, core.NotFound)
}
