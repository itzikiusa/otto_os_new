package canvas

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/core"
)

type tracedReader struct {
	queryer
	mu      sync.Mutex
	queries []string
}

func (r *tracedReader) record(q string) { r.mu.Lock(); r.queries = append(r.queries, q); r.mu.Unlock() }
func (r *tracedReader) QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error) {
	r.record(q)
	return r.queryer.QueryContext(ctx, q, args...)
}
func (r *tracedReader) QueryRowContext(ctx context.Context, q string, args ...any) *sql.Row {
	r.record(q)
	return r.queryer.QueryRowContext(ctx, q, args...)
}
func TestRepositoryPublicSmallReadsCreatorScopesAndSessionMetadata(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	first := newCanvasScene(t, f, `{"format":"d2","source":"first"}`)
	second, err := f.repo.Create(ctx, NewScene{WorkspaceID: "w2", Title: "Other", DocJSON: `{"format":"mermaid","source":"second"}`, Provider: "codex", CreatedBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.Create(ctx, NewScene{WorkspaceID: "w1", Title: "Foreign creator", DocJSON: `{}`, Provider: "claude", CreatedBy: "u2"}); err != nil {
		t.Fatal(err)
	}
	trace := &tracedReader{queryer: f.store.Reader}
	f.repo.reader = trace
	list, err := f.repo.ListForUser(ctx, "u1")
	if err != nil || len(list) != 2 || list[0].ID != second.ID {
		t.Fatal(list, err)
	}
	if _, err = f.repo.ListForWorkspace(ctx, "w1"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.ListForStory(ctx, "no-story"); err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.Summary(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.WorkspaceOf(ctx, first.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.ListRefsForSession(ctx, "session"); err != nil {
		t.Fatal(err)
	}
	for _, q := range trace.queries {
		if strings.Contains(q, "doc_json") || strings.Contains(q, "SELECT *") {
			t.Fatal("small read loaded opaque document", q)
		}
	}
	f.repo.reader = f.store.Reader
	if err = f.repo.SetSession(ctx, first.ID, "session"); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Get(ctx, first.ID)
	if err != nil || got == nil || got.SessionID == nil || *got.SessionID != "session" || !got.UpdatedAt.After(first.UpdatedAt) {
		t.Fatal(got, err)
	}
	requireKind(t, f.repo.SetSession(ctx, "missing", "session"), core.NotFound)
	changed, err := f.repo.Update(ctx, first.ID, SceneUpdate{Section: ptr(""), StoryID: ptr(""), Provider: ptr("")})
	if err != nil || changed.Section == nil || *changed.Section != "" || changed.StoryID == nil || *changed.StoryID != "" || changed.Provider != "" {
		t.Fatal(changed, err)
	}
	changed, err = f.repo.Update(ctx, first.ID, SceneUpdate{})
	if err != nil || changed.Section == nil || *changed.Section != "" || changed.StoryID == nil || *changed.StoryID != "" || changed.Provider != "" {
		t.Fatal(changed, err)
	}
}
func TestRepositoryPortableSnapshotMissingImagesAndRawFastPath(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	raw := `{ "format":"d2", "source":"x", "huge":1e999 }`
	prep := prepareDoc(raw)
	if prep.Doc != raw || prep.Format != nil || len(prep.Files) != 0 || len(prep.Refs) != 0 {
		t.Fatal(prep)
	}
	plain := newCanvasScene(t, f, raw)
	copy, err := f.repo.PortableScene(ctx, plain.ID)
	if err != nil || copy == nil || copy.DocJSON != raw {
		t.Fatal(copy, err)
	}
	if copy, err = f.repo.PortableScene(ctx, "missing"); err != nil || copy != nil {
		t.Fatal(copy, err)
	}
	image := "data:image/png;base64,portable"
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", image}}, "a"))
	copy, err = f.repo.PortableScene(ctx, scene.ID)
	if err != nil || copy == nil || !strings.Contains(copy.DocJSON, image) || strings.Contains(copy.DocJSON, FileRefPrefix) {
		t.Fatal(copy, err)
	}
	// A reference can exist without a file row; ordinary reads retain its marker,
	// but a portable copy must refuse a silently incomplete export.
	missing := newCanvasScene(t, f, imageDoc([][2]string{{"f", FileRefPrefix + strings.Repeat("a", 64)}}, "m"))
	_, err = f.repo.PortableScene(ctx, missing.ID)
	requireKind(t, err, core.NotFound)
	if err.Error() != "not found: a Canvas image is missing; cannot create a portable copy" {
		t.Fatal(err)
	}
	hydrated, err := f.repo.RehydrateLive(ctx, missing)
	if err != nil || !strings.Contains(hydrated.DocJSON, FileRefPrefix) {
		t.Fatal(hydrated, err)
	}
}
func TestRepositoryAtomicFilesSceneAndReferenceRollback(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", "data:image/png;base64,old"}}, "a"))
	old := scene.DocJSON
	if _, err := f.store.Writer.Exec(`CREATE TRIGGER reject_scene_update BEFORE UPDATE ON canvas_scenes BEGIN SELECT RAISE(ABORT,'reject'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: ptr(imageDoc([][2]string{{"g", "data:image/png;base64,new"}}, "b"))})
	requireKind(t, err, core.Internal)
	got, err := f.repo.Get(ctx, scene.ID)
	if err != nil || got == nil || got.DocJSON != old || stats(t, f).Count != 1 {
		t.Fatal(got, err, stats(t, f))
	}
	if _, err = f.store.Writer.Exec(`DROP TRIGGER reject_scene_update`); err != nil {
		t.Fatal(err)
	}
	if _, err = f.store.Writer.Exec(`CREATE TRIGGER reject_scene_create BEFORE INSERT ON canvas_scenes BEGIN SELECT RAISE(ABORT,'reject'); END`); err != nil {
		t.Fatal(err)
	}
	_, err = f.repo.Create(ctx, NewScene{WorkspaceID: "w1", Title: "Denied", Provider: "claude", CreatedBy: "u1", DocJSON: imageDoc([][2]string{{"g", "data:image/png;base64,new"}}, "b")})
	requireKind(t, err, core.Internal)
	if stats(t, f).Count != 1 {
		t.Fatal("failed create committed file", stats(t, f))
	}
	if _, err = f.store.Writer.Exec(`DROP TRIGGER reject_scene_create`); err != nil {
		t.Fatal(err)
	}
	if err = f.repo.SetSession(ctx, scene.ID, "session"); err != nil {
		t.Fatal(err)
	}
	_, err = f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: ptr(imageDoc([][2]string{{"g", "data:image/png;base64,new"}}, "b")), ExpectUpdatedAt: &scene.UpdatedAt})
	requireKind(t, err, core.Conflict)
	if stats(t, f).Count != 1 {
		t.Fatal("CAS failure committed file", stats(t, f))
	}
}
func TestRepositoryPostCommitGCFailureReportsLandedMutation(t *testing.T) {
	for _, operation := range []string{"update", "delete"} {
		t.Run(operation, func(t *testing.T) {
			f := canvasRepoFixture(t)
			ctx := context.Background()
			scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", "data:image/png;base64,only"}}, "a"))
			if _, err := f.store.Writer.Exec(`CREATE TRIGGER reject_file_gc BEFORE DELETE ON canvas_files BEGIN SELECT RAISE(ABORT,'gc blocked'); END`); err != nil {
				t.Fatal(err)
			}
			var err error
			if operation == "delete" {
				err = f.repo.Delete(ctx, scene.ID)
			} else {
				_, err = f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: ptr(`{"format":"d2","source":"landed"}`)})
			}
			requireKind(t, err, core.Internal)
			if !strings.Contains(err.Error(), "gc canvas files") {
				t.Fatal(err)
			}
			got, err := f.repo.Get(ctx, scene.ID)
			if err != nil {
				t.Fatal(err)
			}
			if operation == "delete" && got != nil || operation == "update" && (got == nil || !strings.Contains(got.DocJSON, "landed")) {
				t.Fatal("mutation was incorrectly undone", got)
			}
			if stats(t, f).Count != 1 {
				t.Fatal("GC failure state not observable", stats(t, f))
			}
			if _, err = f.store.Writer.Exec(`DROP TRIGGER reject_file_gc`); err != nil {
				t.Fatal(err)
			}
			if n, err := f.repo.gcFiles(ctx); err != nil || n != 1 {
				t.Fatal(n, err)
			}
		})
	}
}
func TestRepositorySnapshotSizeBranchesChronoAndMissing(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	plain := `{"format":"d2","source":"é"}`
	a := newCanvasScene(t, f, plain)
	snapshot(t, f, a.ID)
	if got := versions(t, f, a.ID)[0].Size; got != int64(len([]rune(plain))) {
		t.Fatal("plain size must retain source SQLite character count", got)
	}
	b := newCanvasScene(t, f, imageDoc([][2]string{{"f", "data:image/png;base64,é"}}, "é"))
	snapshot(t, f, b.ID)
	if got := versions(t, f, b.ID)[0].Size; got != int64(len(b.DocJSON)) {
		t.Fatal("dataURL snapshot branch must count UTF8 bytes", got, len(b.DocJSON))
	}
	if id, err := f.repo.Snapshot(ctx, "missing", "agent", nil, nil); err != nil || id != nil {
		t.Fatal(id, err)
	}
	if _, err := f.store.Writer.Exec(`UPDATE canvas_scenes SET created_at='2016-12-31T23:59:60.500+00:00' WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	got, err := f.repo.Get(ctx, a.ID)
	if err != nil || got == nil || !got.CreatedAt.LeapSecond() {
		t.Fatal(got, err)
	}
	if _, err = f.store.Writer.Exec(`UPDATE canvas_scenes SET created_at='not a timestamp' WHERE id=?`, a.ID); err != nil {
		t.Fatal(err)
	}
	_, err = f.repo.Get(ctx, a.ID)
	requireKind(t, err, core.Internal)
	if !strings.Contains(err.Error(), "bad timestamp 'not a timestamp'") {
		t.Fatal(err)
	}
	// Version provenance times are also source RFC3339 columns, never normalized
	// through Go time.Time where a leap instant would be silently narrowed.
	leap, _ := chronotime.ParseRFC3339("2016-12-31T23:59:60.500Z")
	if _, err = f.store.Writer.Exec(`UPDATE canvas_scene_versions SET created_at=? WHERE scene_id=?`, leap.RFC3339(), b.ID); err != nil {
		t.Fatal(err)
	}
	if got := versions(t, f, b.ID)[0].CreatedAt; !got.Equal(leap) {
		t.Fatal(fmt.Sprint(got))
	}
}

func TestRepositoryPruningRetainsSourceAutocommitFailureBoundary(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", "data:image/png;base64,first"}}, "a"))
	old := snapshot(t, f, scene.ID)
	if old == nil {
		t.Fatal("snapshot")
	}
	for i := 0; i < 29; i++ {
		patchCanvas(t, f, scene.ID, imageDoc([][2]string{{"f", fmt.Sprintf("data:image/png;base64,img%d", i)}}, fmt.Sprintf("b%d", i)))
		snapshot(t, f, scene.ID)
	}
	if _, err := f.store.Writer.Exec(`CREATE TRIGGER reject_version_prune BEFORE DELETE ON canvas_scene_versions BEGIN SELECT RAISE(ABORT,'prune blocked'); END`); err != nil {
		t.Fatal(err)
	}
	patchCanvas(t, f, scene.ID, imageDoc([][2]string{{"f", "data:image/png;base64,last"}}, "last"))
	_, err := f.repo.Snapshot(ctx, scene.ID, "agent", nil, nil)
	requireKind(t, err, core.Internal)
	if len(versions(t, f, scene.ID)) != 31 {
		t.Fatal("source landed snapshot was incorrectly rolled back")
	}
	var refs int
	if err = f.store.Reader.QueryRow(`SELECT COUNT(*) FROM canvas_version_files WHERE version_id=?`, *old).Scan(&refs); err != nil || refs != 0 {
		t.Fatal("source's prior ref-prune autocommit was not retained", refs, err)
	}
	if _, err = f.store.Writer.Exec(`DROP TRIGGER reject_version_prune`); err != nil {
		t.Fatal(err)
	}
	if err = f.repo.pruneVersions(ctx, scene.ID); err != nil {
		t.Fatal(err)
	}
	if len(versions(t, f, scene.ID)) != 30 || stats(t, f).Count != 31 {
		t.Fatal("source conditional GC boundary changed", len(versions(t, f, scene.ID)), stats(t, f))
	}
	if n, err := f.repo.gcFiles(ctx); err != nil || n != 1 {
		t.Fatal(n, err)
	}
}
