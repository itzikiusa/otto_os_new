package workgraph

import (
	"context"
	"os"
	"testing"
)

func TestSourceMigration0126KeepsOldestNullReferenceAndReinstatesUniqueness(t *testing.T) {
	r, s, _, _ := fixture(t)
	item := mustItem(t, r, up("s"))
	execSQL(t, s, "DROP INDEX ux_work_artifacts_item_kind_nullref")
	for _, v := range []struct{ id, at string }{{"old", "2020-01-01T00:00:00+00:00"}, {"new", "2021-01-01T00:00:00+00:00"}, {"tie", "2020-01-01T00:00:00+00:00"}} {
		execSQL(t, s, "INSERT INTO work_artifacts(id,work_item_id,workspace_id,kind,title,\"ref\",payload_json,created_at) VALUES(?,?,'w1','report',?,NULL,'{}',?)", v.id, item.ID, v.id, v.at)
	}
	execSQL(t, s, "INSERT INTO work_artifacts(id,work_item_id,workspace_id,kind,title,\"ref\",payload_json,created_at) VALUES('non-null',?,'w1','report','linked','','{}','2019-01-01T00:00:00+00:00')", item.ID)
	migration, e := os.ReadFile("../state/migrations/0126_work_artifacts_nullref.sql")
	if e != nil {
		t.Fatal(e)
	}
	execSQL(t, s, string(migration))
	arts, e := r.ArtifactsFor(context.Background(), item.ID)
	if e != nil || len(arts) != 2 {
		t.Fatal(arts, e)
	}
	for _, a := range arts {
		if a.Reference == nil && a.ID != "old" {
			t.Fatal("source oldest/rowid tie order lost", a)
		}
	}
	again, e := r.AddArtifact(context.Background(), NewArtifact{WorkItemID: item.ID, WorkspaceID: "w1", Kind: ArtifactReport, Title: "retry"})
	if e != nil || again.ID != "old" {
		t.Fatal(again, e)
	}
}
