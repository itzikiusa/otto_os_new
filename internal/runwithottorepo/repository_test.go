package runwithottorepo

import (
	"context"
	"otto/internal/state"
	"path/filepath"
	"testing"
)

func TestNeutralSourceRunRepositoryUsesActualSelectedStore(t *testing.T) {
	ctx := context.Background()
	db, err := state.Open(ctx, filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err = db.Writer.Exec(`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','fixture','/owned','2026-10-01T00:00:00Z')`); err != nil {
		t.Fatal(err)
	}
	repo := NewRepository(db)
	run, err := repo.Create(ctx, NewRun{WorkspaceID: "ws", SourceKind: SourceFinding, SourceRef: "fixture", Mode: SingleAgent, OriginKind: OriginUI, CreatedBy: "root"})
	if err != nil {
		t.Fatal(err)
	}
	review := "review-before-spawn"
	if err = repo.SetFields(ctx, run.ID, Patch{ReviewID: &review}); err != nil {
		t.Fatal(err)
	}
	got, err := repo.Get(ctx, run.ID)
	if err != nil || got.ReviewID == nil || *got.ReviewID != review || !repo.UsesStore(db) {
		t.Fatal(got, err)
	}
	var persisted string
	if err = db.Reader.QueryRow(`SELECT review_id FROM otto_runs WHERE id=?`, run.ID).Scan(&persisted); err != nil || persisted != review {
		t.Fatal(persisted, err)
	}
}
