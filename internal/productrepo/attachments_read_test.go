package productrepo

import (
	"context"
	"testing"
)

func TestAttachmentReadForDeletionUsesActualStoreAndFullSourceRows(t *testing.T) {
	db, repo := productFixture(t)
	if !repo.UsesStore(db) || repo.UsesStore(nil) || (*Repository)(nil).UsesStore(db) {
		t.Fatal("attachment authority changed")
	}
	for _, row := range []struct{ id, time string }{{"later", "2026-10-02T00:00:00Z"}, {"first", "2026-10-01T00:00:00Z"}} {
		_, e := db.Writer.Exec(`INSERT INTO product_attachments(id,story_id,workspace_id,filename,mime,size_bytes,sha256,storage_path,kind,source,meta_json,created_by,created_at,updated_at)VALUES(?,'story','ws','file.png','image/png',10,NULL,'product/attachments/story/file.png','image','user','opaque metadata','owner',?,?)`, row.id, row.time, row.time)
		if e != nil {
			t.Fatal(e)
		}
	}
	rows, e := repo.ListAttachmentsForStory(context.Background(), "story")
	if e != nil || len(rows) != 2 {
		t.Fatal(rows, e)
	}
	first := rows[0]
	if first.ID != "first" || first.StoryID != "story" || first.WorkspaceID != "ws" || first.Filename != "file.png" || first.Mime != "image/png" || first.SizeBytes != 10 || first.SHA256 != nil || first.StoragePath != "product/attachments/story/file.png" || first.Kind != "image" || first.Source != "user" || first.MetaJSON == nil || *first.MetaJSON != "opaque metadata" || first.CreatedBy != "owner" || first.CreatedAt.RFC3339() != "2026-10-01T00:00:00+00:00" {
		t.Fatal(first)
	}
	empty, e := repo.ListAttachmentsForStory(context.Background(), "other")
	if e != nil || empty == nil || len(empty) != 0 {
		t.Fatal(empty, e)
	}
	if _, e = db.Writer.Exec(`UPDATE product_attachments SET created_at='invalid' WHERE id='later'`); e != nil {
		t.Fatal(e)
	}
	if _, e = repo.ListAttachmentsForStory(context.Background(), "story"); e == nil {
		t.Fatal("source row timestamp failure was silently normalized")
	}
}
