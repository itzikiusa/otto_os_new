package history

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
)

func seedSessions(t *testing.T, r *IndexRepo, count int) {
	t.Helper()
	if e := r.store.WithWrite(context.Background(), func(tx *sql.Tx) error {
		if _, e := tx.Exec(`INSERT INTO users(id,username,password_hash,created_at) VALUES ('owner','owner','','2026-01-01T00:00:00Z'),('other','other','','2026-01-01T00:00:00Z')`); e != nil {
			return e
		}
		if _, e := tx.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES ('ws','ws','/private/fixture','2026-01-01T00:00:00Z')`); e != nil {
			return e
		}
		for i := 0; i < count; i++ {
			owner := "owner"
			if i%2 != 0 {
				owner = "other"
			}
			if _, e := tx.Exec(`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES (?,'ws','agent','claude',?,'exited','/repo',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z','{}')`, fmt.Sprintf("s%05d", i), fmt.Sprintf("title%d", i), owner); e != nil {
				return e
			}
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
}
func TestCandidatesBoundBeforeResolutionAndScopeOwner(t *testing.T) {
	r := indexFixture(t)
	seedSessions(t, r, 1000)
	rows, e := r.Candidates(context.Background(), PageRequest{Workspace: "ws", Owner: "owner", Budget: 400})
	if e != nil || len(rows) != 401 {
		t.Fatal(len(rows), e)
	}
	for _, row := range rows {
		if row.Session == nil || row.Session.CreatedBy != "owner" {
			t.Fatalf("owner leak %+v", row)
		}
	}
}
func TestCandidateEqualTimestampPagesLossless(t *testing.T) {
	r := indexFixture(t)
	seedSessions(t, r, 9)
	ctx := context.Background()
	var cursor *CursorPoint
	all := []string{}
	for {
		rows, e := r.Candidates(ctx, PageRequest{Workspace: "ws", Owner: "owner", Admin: true, Budget: 2, Before: cursor})
		if e != nil {
			t.Fatal(e)
		}
		more := len(rows) > 2
		if more {
			rows = rows[:2]
		}
		for _, row := range rows {
			all = append(all, row.Key)
			cursor = &CursorPoint{row.At, row.Key}
		}
		if !more {
			break
		}
		if len(all) > 12 {
			t.Fatal("cursor loop")
		}
	}
	if len(all) != 9 {
		t.Fatal(all)
	}
	for i, key := range all {
		if key != fmt.Sprintf("s%05d", i) {
			t.Fatal(all)
		}
	}
}
func TestDiskClaimsGlobalAndNeverLeakToNonAdmin(t *testing.T) {
	r := indexFixture(t)
	seedSessions(t, r, 2)
	ctx := context.Background()
	r.store.WithWrite(ctx, func(tx *sql.Tx) error {
		_, e := tx.Exec(`UPDATE sessions SET provider='codex',provider_session_id='shared',transcript_path='/claimed' WHERE id='s00000'`)
		return e
	})
	for _, item := range []struct{ path, id string }{{"/different-provider", "shared"}, {"/claimed", "other"}, {"/free", "free"}} {
		r.Upsert(ctx, IndexRow{Path: item.path, Provider: "claude", ProviderSessionID: &item.id, CWD: ptr("/repo"), LastActiveAt: ptr("2026-01-01T00:00:00Z")})
	}
	rows, e := r.Candidates(ctx, PageRequest{Workspace: "ws", Owner: "owner", Admin: true, Budget: 10})
	if e != nil || len(rows) != 3 {
		t.Fatal(rows, e)
	}
	disk := 0
	for _, c := range rows {
		if c.Indexed != nil {
			disk++
			if c.Indexed.Path != "/free" {
				t.Fatal(c)
			}
		}
	}
	if disk != 1 {
		t.Fatal(rows)
	}
	rows, e = r.Candidates(ctx, PageRequest{Workspace: "ws", Owner: "owner", Budget: 10})
	if e != nil || len(rows) != 1 || rows[0].Indexed != nil {
		t.Fatal(rows, e)
	}
	rows, e = r.Candidates(ctx, PageRequest{Workspace: "ws", Owner: "owner", Admin: true, Status: ptr("on_disk"), Budget: 10})
	if e != nil || len(rows) != 1 || rows[0].Indexed == nil {
		t.Fatal(rows, e)
	}
}
