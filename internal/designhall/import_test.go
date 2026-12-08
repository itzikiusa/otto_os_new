package designhall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"otto/internal/canvas"
	"path/filepath"
	"strings"
	"testing"
)

func seedImportStory(t *testing.T, s *Service) {
	t.Helper()
	execFixture(t, s.store.pool, `INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,created_by,created_at,updated_at) VALUES('st1','w1','jira','acc','LOY-142','Rewards launch','https://x','u1',?,?)`, fixtureStamp, fixtureStamp)
}
func seedImportAttachment(t *testing.T, s *Service, id, kind, mime string, body []byte, meta any) string {
	t.Helper()
	rel := "product/attachments/st1/" + id + ".bin"
	path := filepath.Join(s.DataDir(), rel)
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, body, 0600); e != nil {
		t.Fatal(e)
	}
	raw, _ := json.Marshal(meta)
	execFixture(t, s.store.pool, `INSERT INTO product_attachments(id,story_id,workspace_id,filename,mime,size_bytes,sha256,storage_path,kind,source,meta_json,created_by,created_at,updated_at) VALUES(?,'st1','w1',?,?,?,NULL,?,?,'agent',?,'u1',?,?)`, id, id+".file", mime, len(body), rel, kind, string(raw), fixtureStamp, fixtureStamp)
	return path
}
func importSource(t *testing.T, s *Service, kind, id string) DesignArtifact {
	t.Helper()
	a, e := s.store.FindBySource(context.Background(), kind, id)
	if e != nil || a == nil {
		t.Fatalf("source %s/%s missing: %v", kind, id, e)
	}
	return *a
}
func TestLegacyImportClassificationAndTitles(t *testing.T) {
	for _, v := range []struct {
		k, m string
		want bool
	}{{"mockup", "text/html", true}, {"file", "image/png", true}, {"file", "model/gltf-binary", true}, {"file", "model/gltf+json", true}, {"file", "application/pdf", false}} {
		if got := IsDesignAttachment(v.k, v.m); got != v.want {
			t.Fatalf("classification %#v: %v", v, got)
		}
	}
	for _, v := range []struct{ in, want string }{{"AI screen.html", "AI screen"}, {".html", ".html"}, {"", "Untitled"}, {" x .json", "x"}, {"dir/.", "dir"}, {"a/..", "a/.."}, {"/", "/"}} {
		eq(t, TitleFromFilename(v.in), v.want)
	}
}
func TestLegacyImportIdempotentStoryLinksDurableSyncAndSourceUntouched(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	seedImportStory(t, s)
	original := []byte(`{"type":"otto-scene3d","version":1,"objects":[{"id":"hero","type":"gltf","attachment_id":"glb1"}]}`)
	path := seedImportAttachment(t, s, "att1", "design", "application/vnd.otto.scene3d+json", original, map[string]any{"format": "scene3d", "group": "Models"})
	seedImportAttachment(t, s, "glb1", "design", "model/gltf-binary", []byte("glTF\x02\x00\x00\x00\x0c\x00\x00\x00"), map[string]any{"derived_from": "att1"})
	seedImportAttachment(t, s, "doc1", "file", "application/pdf", []byte("%PDF-1"), nil)
	sceneDoc := `{"type":"otto-canvas","version":1,"format":"mermaid","source":"flowchart TD\n A --> B\n"}`
	repo := canvas.NewRepo(s.store.pool)
	scene, e := repo.Create(ctx, canvas.NewScene{WorkspaceID: "w1", StoryID: str("st1"), Title: "Checkout flow", DocJSON: sceneDoc, Provider: "claude", Section: str("Flows"), CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	r, e := s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.AttachmentsScanned, 2)
	eq(t, r.ScenesScanned, 1)
	eq(t, r.Created, 3)
	eq(t, len(r.Errors), 0)
	a := importSource(t, s, SourceAttachment, "att1")
	eq(t, a.Format, "scene3d")
	eq(t, a.Studio, "3d")
	eq(t, a.Tags, []string{"Models"})
	var meta map[string]any
	if e = json.Unmarshal(a.Meta, &meta); e != nil {
		t.Fatal(e)
	}
	eq(t, meta["imported_from"].(map[string]any)["id"], "att1")
	ids, e := s.store.StoryIDsFor(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, ids, []string{"st1"})
	glb := importSource(t, s, SourceAttachment, "glb1")
	links, e := s.store.LinksOut(ctx, glb.ID)
	if e != nil {
		t.Fatal(e)
	}
	derived := false
	for _, l := range links {
		if l.Rel == "derived_from" && l.DstID == a.ID {
			derived = true
		}
	}
	if !derived {
		t.Fatal("missing Blender derived link")
	}
	links, e = s.store.LinksOut(ctx, a.ID)
	if e != nil {
		t.Fatal(e)
	}
	embed := false
	for _, l := range links {
		if l.Rel == "embeds" && (l.DstID == "glb1" || l.DstID == glb.ID) {
			embed = true
		}
	}
	if !embed {
		t.Fatal("missing scene embed link")
	}
	board := importSource(t, s, SourceScene, scene.ID)
	eq(t, board.Format, "otto-canvas")
	if !strings.Contains(string(board.Meta), `"canvas_format":"mermaid"`) {
		t.Fatal(string(board.Meta))
	}
	// An unchanged source skips its bytes, even if its file becomes unavailable.
	if e = os.Rename(path, path+".kept"); e != nil {
		t.Fatal(e)
	}
	r, e = s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.Created, 0)
	eq(t, r.Unchanged, 3)
	eq(t, len(r.Errors), 0)
	if e = os.Rename(path+".kept", path); e != nil {
		t.Fatal(e)
	}
	changed := strings.ReplaceAll(sceneDoc, "A --> B", "A --> C")
	execFixture(t, s.store.pool, `UPDATE canvas_scenes SET doc_json=?,updated_at=? WHERE id=?`, changed, "2026-10-24T00:00:00Z", scene.ID)
	r, e = s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.Synced, 1)
	versions, e := s.store.ListVersions(ctx, board.ID, nil, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(versions), 2)
	eq(t, versions[0].Kind, "sync")
	eq(t, versions[1].Kind, "import")
	fresh := required(t, s.store, board.ID)
	_, head, e := s.HeadContent(ctx, fresh)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, string(head), changed)
	var still string
	if e = s.store.pool.Reader.QueryRowContext(ctx, `SELECT doc_json FROM canvas_scenes WHERE id=?`, scene.ID).Scan(&still); e != nil {
		t.Fatal(e)
	}
	eq(t, still, changed)
	raw, e := os.ReadFile(path)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, string(raw), string(original))
	// Deleted source rows must never delete their mirrored graph/history.
	execFixture(t, s.store.pool, `DELETE FROM product_attachments WHERE id='att1'`)
	if _, e = s.Import(ctx); e != nil {
		t.Fatal(e)
	}
	required(t, s.store, a.ID)
}
func TestLegacyImportCanvasImagesSurviveLegacyDeletionAndFork(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	repo := canvas.NewRepo(s.store.pool)
	image := "data:image/png;base64,aGVsbG8="
	inner := map[string]any{"type": "excalidraw", "elements": []any{}, "files": map[string]any{"img": map[string]any{"id": "img", "mimeType": "image/png", "dataURL": image}}}
	raw, _ := json.Marshal(inner)
	doc, _ := json.Marshal(map[string]any{"type": "otto-canvas", "version": 1, "format": "excalidraw", "source": string(raw)})
	scene, e := repo.Create(ctx, canvas.NewScene{WorkspaceID: "w1", Title: "Board", DocJSON: string(doc), Provider: "claude", CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(scene.DocJSON, "otto-canvas-file:") {
		t.Fatal("image not extracted by actual source repo")
	}
	if _, e = s.Import(ctx); e != nil {
		t.Fatal(e)
	}
	a := importSource(t, s, SourceScene, scene.ID)
	fork, e := s.CreateArtifact(ctx, CreateInput{WorkspaceID: "w1", Format: "otto-canvas", Title: "Copy", Meta: json.RawMessage(`{}`), DerivedFrom: &ForkFrom{ArtifactID: a.ID}, CreatedBy: "u1", Author: UserAuthor("u1"), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	if e = repo.Delete(ctx, scene.ID); e != nil {
		t.Fatal(e)
	}
	stats, e := repo.FileStoreStats(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, stats.Count, int64(0))
	for _, artifact := range []DesignArtifact{a, fork.Artifact} {
		_, b, e := s.HeadContent(ctx, artifact)
		if e != nil {
			t.Fatal(e)
		}
		var outer map[string]any
		if e = json.Unmarshal(b, &outer); e != nil {
			t.Fatal(e)
		}
		var payload map[string]any
		if e = json.Unmarshal([]byte(outer["source"].(string)), &payload); e != nil {
			t.Fatal(e)
		}
		eq(t, payload["files"].(map[string]any)["img"].(map[string]any)["dataURL"], image)
	}
}
func TestLegacyImportStampPreservesAcknowledgedMetadataApprovalAndThumbnail(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	repo := canvas.NewRepo(s.store.pool)
	scene, e := repo.Create(ctx, canvas.NewScene{WorkspaceID: "w1", Title: "Board", DocJSON: `{"type":"otto-canvas","version":1,"format":"mermaid","source":"flowchart TD\n A --> B\n"}`, Provider: "claude", CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Import(ctx); e != nil {
		t.Fatal(e)
	}
	stale := importSource(t, s, SourceScene, scene.ID)
	title := "Human title"
	tags := []string{"human-tag"}
	meta := json.RawMessage(`{"human":true,"imported_from":{"custom":"preserve"}}`)
	if _, e = s.UpdateMeta(ctx, stale.ID, UpdateArtifactInput{Title: &title, Tags: &tags, Meta: &meta}, UserAuthor("u1")); e != nil {
		t.Fatal(e)
	}
	if _, e = s.Approve(ctx, stale.ID, nil, UserAuthor("u1")); e != nil {
		t.Fatal(e)
	}
	fresh, e := s.SetThumbnail(ctx, stale, []byte("\x89PNG\r\n\x1a\nstamp-thumb"))
	if e != nil {
		t.Fatal(e)
	}
	if e = s.stampImportSource(ctx, stale, "2026-10-05T00:00:00Z", "new-source-hash"); e != nil {
		t.Fatal(e)
	}
	saved := required(t, s.store, stale.ID)
	eq(t, saved.Title, title)
	eq(t, saved.Tags, tags)
	eq(t, saved.Status, "approved")
	eq(t, saved.ApprovedVersionID, fresh.ApprovedVersionID)
	eq(t, saved.ThumbBlob, fresh.ThumbBlob)
	var got map[string]any
	if e = json.Unmarshal(saved.Meta, &got); e != nil {
		t.Fatal(e)
	}
	eq(t, got["human"], true)
	nested := got["imported_from"].(map[string]any)
	eq(t, nested["custom"], "preserve")
	eq(t, nested["source_sha256"], "new-source-hash")
}
func TestLegacyImportScalarMetadataAndSameContentStampDoesNotAppend(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	seedImportStory(t, s)
	body := []byte("<h1>Hi</h1>")
	seedImportAttachment(t, s, "numeric", "design", "text/html", body, map[string]any{"group": "Frames", "format": 3.25, "session_id": 7, "run_id": true, "discard": "no"})
	r, e := s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.Created, 1)
	a := importSource(t, s, SourceAttachment, "numeric")
	var got map[string]any
	if e = json.Unmarshal(a.Meta, &got); e != nil {
		t.Fatal(e)
	}
	legacy := got["legacy_meta"].(map[string]any)
	eq(t, legacy["format"], 3.25)
	eq(t, legacy["session_id"], float64(7))
	if _, ok := legacy["run_id"]; ok {
		t.Fatal("bool metadata should not be carried")
	}
	if _, ok := legacy["discard"]; ok {
		t.Fatal("unknown metadata should not be carried")
	}
	execFixture(t, s.store.pool, `UPDATE product_attachments SET updated_at='2026-10-24T00:00:00Z' WHERE id='numeric'`)
	r, e = s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.Synced, 0)
	eq(t, r.Unchanged, 1)
	versions, e := s.store.ListVersions(ctx, a.ID, nil, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(versions), 1)
	a = required(t, s.store, a.ID)
	if !strings.Contains(string(a.Meta), "2026-10-24T00:00:00Z") {
		t.Fatal(string(a.Meta))
	}
}
func TestLegacyImportFailureIsolationCapsDiagnosticsAndAttachmentContainment(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	seedImportStory(t, s)
	seedImportAttachment(t, s, "good", "mockup", "text/html", []byte("GOOD"), nil)
	seedImportAttachment(t, s, "unsupported", "design", "application/unknown", []byte("SKIP"), nil)
	p := seedImportAttachment(t, s, "escape", "design", "text/html", []byte("ORIGINAL"), nil)
	outside := filepath.Join(s.DataDir(), "outside.txt")
	if e := os.WriteFile(outside, []byte("OUTSIDE"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Remove(p); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(outside, p); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < 55; i++ {
		id := fmt.Sprintf("missing-%02d", i)
		p := seedImportAttachment(t, s, id, "design", "text/html", []byte("missing"), nil)
		if e := os.Remove(p); e != nil {
			t.Fatal(e)
		}
	}
	r, e := s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.AttachmentsScanned, 58)
	eq(t, r.Created, 1)
	eq(t, r.Skipped, 57)
	eq(t, len(r.Errors), 50)
	raw, e := os.ReadFile(outside)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, string(raw), "OUTSIDE")
	if _, e = s.readImportAttachment("../outside.txt"); e == nil {
		t.Fatal("parent escape accepted")
	}
	if _, e = s.readImportAttachment(outside); e == nil {
		t.Fatal("absolute path accepted")
	}
	// Missing ordinary attachment is a row failure; missing table is fatal.
	execFixture(t, s.store.pool, `DROP TABLE product_attachments`)
	if _, e = s.Import(ctx); e == nil {
		t.Fatal("missing source table fabricated success")
	}
}
func TestLegacyImportStartupBackfillsExistingArtifactsAndNeverReturnsBootFailure(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	a := createContent(t, s, "html", "Backfill marker", []byte("<h1>Search original content</h1>"))
	execFixture(t, s.store.pool, `DROP TABLE IF EXISTS design_search_fts`)
	execFixture(t, s.store.pool, `DROP TABLE IF EXISTS design_search_fts_ids`)
	s.StartupImport(ctx)
	var count int
	if e := s.store.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM design_search_fts WHERE artifact_id=? AND design_search_fts MATCH 'original'`, a.Artifact.ID).Scan(&count); e != nil {
		t.Fatal(e)
	}
	eq(t, count, 1)
	// Repeated startup does not duplicate existing FTS rows.
	s.StartupImport(ctx)
	if e := s.store.pool.Reader.QueryRowContext(ctx, `SELECT COUNT(*) FROM design_search_fts WHERE artifact_id=?`, a.Artifact.ID).Scan(&count); e != nil {
		t.Fatal(e)
	}
	eq(t, count, 1)
	execFixture(t, s.store.pool, `DROP TABLE product_attachments`)
	s.StartupImport(ctx)
}
func TestLegacyImportConcurrentRunsSerializeAndCanceledWaitDoesNotOwnGate(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	seedImportStory(t, s)
	seedImportAttachment(t, s, "once", "design", "text/html", []byte("ONCE"), nil)
	type outcome struct {
		r ImportReport
		e error
	}
	done := make(chan outcome, 4)
	for i := 0; i < 4; i++ {
		go func() { r, e := s.Import(ctx); done <- outcome{r, e} }()
	}
	created, unchanged := 0, 0
	for i := 0; i < 4; i++ {
		v := <-done
		if v.e != nil {
			t.Fatal(v.e)
		}
		created += v.r.Created
		unchanged += v.r.Unchanged
	}
	eq(t, created, 1)
	eq(t, unchanged, 3)
	a := importSource(t, s, SourceAttachment, "once")
	versions, e := s.store.ListVersions(ctx, a.ID, nil, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(versions), 1)
	legacyImportGate <- struct{}{}
	canceled, cancel := context.WithCancel(ctx)
	cancel()
	_, e = s.Import(canceled)
	<-legacyImportGate
	if !errors.Is(e, context.Canceled) {
		t.Fatalf("canceled waiter: %v", e)
	}
	if _, e = s.Import(ctx); e != nil {
		t.Fatal(e)
	}
}
func TestLegacyImportFailedSyncKeepsVersionAndCanRetryAndPortableMarkerUpgrade(t *testing.T) {
	s, _ := privateService(t)
	ctx := context.Background()
	seedImportStory(t, s)
	path := seedImportAttachment(t, s, "retry", "design", "text/html", []byte("OLD"), nil)
	if _, e := s.Import(ctx); e != nil {
		t.Fatal(e)
	}
	old := importSource(t, s, SourceAttachment, "retry")
	if e := os.WriteFile(path, []byte("NEW"), 0600); e != nil {
		t.Fatal(e)
	}
	execFixture(t, s.store.pool, `UPDATE product_attachments SET updated_at='2026-10-24T00:00:00Z' WHERE id='retry'`)
	execFixture(t, s.store.pool, `CREATE TRIGGER reject_import_sync BEFORE INSERT ON design_versions WHEN NEW.kind='sync' BEGIN SELECT RAISE(ABORT,'private sync failure'); END`)
	r, e := s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(r.Errors), 1)
	eq(t, r.Synced, 0)
	fresh := required(t, s.store, old.ID)
	eq(t, fresh.HeadVersionID, old.HeadVersionID)
	eq(t, string(fresh.Meta), string(old.Meta))
	_, b, e := s.HeadContent(ctx, fresh)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, string(b), "OLD")
	execFixture(t, s.store.pool, `DROP TRIGGER reject_import_sync`)
	r, e = s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.Synced, 1)
	fresh = required(t, s.store, old.ID)
	_, b, e = s.HeadContent(ctx, fresh)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, string(b), "NEW")
	repo := canvas.NewRepo(s.store.pool)
	scene, e := repo.Create(ctx, canvas.NewScene{WorkspaceID: "w1", Title: "Board", DocJSON: `{"format":"mermaid","source":"A"}`, Provider: "claude", CreatedBy: "u1"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = s.Import(ctx); e != nil {
		t.Fatal(e)
	}
	board := importSource(t, s, SourceScene, scene.ID)
	execFixture(t, s.store.pool, `UPDATE design_artifacts SET meta_json=json_remove(meta_json,'$.imported_from.portable_images') WHERE id=?`, board.ID)
	r, e = s.Import(ctx)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, r.Created, 0)
	eq(t, r.Synced, 0)
	eq(t, r.Unchanged, 2)
	board = required(t, s.store, board.ID)
	if !strings.Contains(string(board.Meta), `"portable_images":true`) {
		t.Fatal(string(board.Meta))
	}
	versions, e := s.store.ListVersions(ctx, board.ID, nil, 0, 0)
	if e != nil {
		t.Fatal(e)
	}
	eq(t, len(versions), 1)
}
