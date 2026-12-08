package canvas

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"otto/internal/chronotime"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"otto/internal/state"
)

type repoFixture struct {
	repo  *Repo
	store *state.Store
}

func canvasRepoFixture(t *testing.T) *repoFixture {
	t.Helper()
	s, err := featureTemplate.Clone(context.Background(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	now := chronotime.Now().RFC3339()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT INTO users(id,username,password_hash,display_name,is_root,created_at) VALUES('u1','u1','x','u1',0,?)`, []any{now}},
		{`INSERT INTO workspaces(id,name,root_path,settings_json,archived,created_at) VALUES('w1','private',?,'{}',0,?)`, []any{t.TempDir(), now}},
		{`INSERT INTO sessions(id,workspace_id,kind,provider,title,status,cwd,created_by,created_at,last_active_at,meta_json) VALUES('session','w1','agent','shell','private','running',?,'u1',?,?,'{}')`, []any{t.TempDir(), now, now}},
	} {
		if _, err = s.Writer.ExecContext(context.Background(), q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
	return &repoFixture{NewRepo(s), s}
}
func ptr[T any](v T) *T { return &v }
func newCanvasScene(t *testing.T, f *repoFixture, doc string) Scene {
	t.Helper()
	s, err := f.repo.Create(context.Background(), NewScene{WorkspaceID: "w1", Title: "Scene", DocJSON: doc, Provider: "claude", CreatedBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func patchCanvas(t *testing.T, f *repoFixture, id, doc string) Scene {
	t.Helper()
	s, err := f.repo.Update(context.Background(), id, SceneUpdate{DocJSON: &doc})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func versions(t *testing.T, f *repoFixture, id string) []SceneVersion {
	t.Helper()
	v, err := f.repo.ListVersions(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func snapshot(t *testing.T, f *repoFixture, id string) *string {
	t.Helper()
	v, err := f.repo.Snapshot(context.Background(), id, "agent", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func stats(t *testing.T, f *repoFixture) FileStats {
	t.Helper()
	s, err := f.repo.FileStoreStats(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func requireKind(t *testing.T, err error, kind core.Kind) {
	t.Helper()
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != kind {
		t.Fatal("wrong domain error", err)
	}
}
func imageDoc(images [][2]string, label string) string {
	files := orderedjson.New()
	for _, image := range images {
		f := orderedjson.New()
		f.Set("id", image[0])
		f.Set("mimeType", "image/png")
		f.Set("dataURL", image[1])
		files.Set(image[0], f)
	}
	inner := orderedjson.New()
	inner.Set("type", "excalidraw")
	el := orderedjson.New()
	el.Set("id", label)
	inner.Set("elements", []any{el})
	inner.Set("files", files)
	raw, _ := orderedjson.Marshal(inner)
	outer := EmptyDoc("")
	outer.Remove("title")
	outer.Set("format", "excalidraw")
	outer.Set("source", string(raw))
	out, _ := orderedjson.Marshal(outer)
	return string(out)
}
func TestSourceCreateGetListUpdateDeleteRoundtrip(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	doc := `{"schema":1,"nodes":[],"edges":[],"slides":[]}`
	scene, err := f.repo.Create(ctx, NewScene{WorkspaceID: "w1", StoryID: ptr("s1"), Title: "My Scene", DocJSON: doc, Provider: "claude", Section: ptr("Platform/Staging"), CreatedBy: "u1"})
	if err != nil {
		t.Fatal(err)
	}
	if scene.Title != "My Scene" || scene.Thumbnail != nil || scene.Provider != "claude" || scene.Section == nil || *scene.Section != "Platform/Staging" {
		t.Fatal(scene)
	}
	list, err := f.repo.ListForStory(ctx, "s1")
	if err != nil || len(list) != 1 || list[0].Section == nil || *list[0].Section != "Platform/Staging" {
		t.Fatal(list, err)
	}
	prov, err := f.repo.Update(ctx, scene.ID, SceneUpdate{Provider: ptr("codex")})
	if err != nil || prov.Provider != "codex" || prov.Section == nil || *prov.Section != "Platform/Staging" {
		t.Fatal(prov, err)
	}
	ws, err := f.repo.ListForWorkspace(ctx, "w1")
	if err != nil || len(ws) != 1 {
		t.Fatal(ws, err)
	}
	list, err = f.repo.ListForStory(ctx, "s1")
	if err != nil || len(list) != 1 {
		t.Fatal(list, err)
	}
	updated, err := f.repo.Update(ctx, scene.ID, SceneUpdate{Title: ptr("Renamed")})
	if err != nil || updated.Title != "Renamed" || updated.DocJSON != scene.DocJSON {
		t.Fatal(updated, err)
	}
	changed := `{"schema":1,"nodes":[{"id":"n1"}],"edges":[],"slides":[]}`
	next, err := f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: &changed, Thumbnail: ptr("data:image/png;base64,AAAA")})
	if err != nil || next.Title != "Renamed" || !strings.Contains(next.DocJSON, "n1") || next.Thumbnail == nil || *next.Thumbnail != "data:image/png;base64,AAAA" {
		t.Fatal(next, err)
	}
	_, err = f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: &doc, ExpectUpdatedAt: &updated.UpdatedAt})
	requireKind(t, err, core.Conflict)
	still, err := f.repo.Get(ctx, scene.ID)
	if err != nil || still == nil || !strings.Contains(still.DocJSON, "n1") {
		t.Fatal(still, err)
	}
	if _, err = f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: &doc, ExpectUpdatedAt: &still.UpdatedAt}); err != nil {
		t.Fatal(err)
	}
	if err = f.repo.Delete(ctx, scene.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := f.repo.Get(ctx, scene.ID); err != nil || got != nil {
		t.Fatal(got, err)
	}
	_, err = f.repo.Update(ctx, "missing", SceneUpdate{})
	requireKind(t, err, core.NotFound)
	requireKind(t, f.repo.Delete(ctx, "missing"), core.NotFound)
}
func TestSourceVersionsSnapshotDedupeThrottlePruneAndCascade(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, `{"format":"d2","source":"a"}`)
	first, err := f.repo.Snapshot(ctx, scene.ID, "agent", ptr("u1"), nil)
	if err != nil || first == nil {
		t.Fatal(first, err)
	}
	if snapshot(t, f, scene.ID) != nil {
		t.Fatal("same document not deduped")
	}
	patchCanvas(t, f, scene.ID, `{"format":"d2","source":"b"}`)
	v, err := f.repo.Snapshot(ctx, scene.ID, "user", nil, ptr(int64(600)))
	if err != nil || v == nil {
		t.Fatal(v, err)
	}
	patchCanvas(t, f, scene.ID, `{"format":"d2","source":"c"}`)
	v, err = f.repo.Snapshot(ctx, scene.ID, "user", nil, ptr(int64(600)))
	if err != nil || v != nil {
		t.Fatal(v, err)
	}
	list := versions(t, f, scene.ID)
	if len(list) != 2 || list[0].Origin != "user" || list[0].Format == nil || *list[0].Format != "d2" {
		t.Fatal(list)
	}
	doc, err := f.repo.VersionDoc(ctx, scene.ID, list[1].ID)
	if err != nil || doc == nil || !strings.Contains(*doc, `"source":"a"`) {
		t.Fatal(doc, err)
	}
	if doc, err = f.repo.VersionDoc(ctx, "other", list[1].ID); err != nil || doc != nil {
		t.Fatal(doc, err)
	}
	for i := 0; i < 35; i++ {
		patchCanvas(t, f, scene.ID, fmt.Sprintf(`{"format":"d2","source":"n%d"}`, i))
		if snapshot(t, f, scene.ID) == nil {
			t.Fatal("snapshot absent")
		}
	}
	if list = versions(t, f, scene.ID); len(list) != 30 {
		t.Fatal(len(list))
	}
	if err = f.repo.Delete(ctx, scene.ID); err != nil || len(versions(t, f, scene.ID)) != 0 {
		t.Fatal(err)
	}
}
func TestSourceFailedDeleteLeavesSceneWhole(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, `{"format":"d2","source":"a"}`)
	snapshot(t, f, scene.ID)
	if _, err := f.store.Writer.Exec(`CREATE TRIGGER block_scene_delete BEFORE DELETE ON canvas_scenes BEGIN SELECT RAISE(ABORT,'blocked'); END`); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Delete(ctx, scene.ID); err == nil {
		t.Fatal("delete unexpectedly succeeded")
	}
	if len(versions(t, f, scene.ID)) != 1 {
		t.Fatal("versions were not rolled back")
	}
	if _, err := f.store.Writer.Exec(`DROP TRIGGER block_scene_delete`); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.Delete(ctx, scene.ID); err != nil || len(versions(t, f, scene.ID)) != 0 {
		t.Fatal(err)
	}
}
func TestSourceExcalidrawImagesStoredOnceAndRehydrated(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	image := "data:image/png;base64," + strings.Repeat("A", 200000)
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f1", image}}, "e0"))
	for i := 0; i < 10; i++ {
		if snapshot(t, f, scene.ID) == nil {
			t.Fatal("snapshot absent")
		}
		patchCanvas(t, f, scene.ID, imageDoc([][2]string{{"f1", image}}, fmt.Sprintf("e%d", i+1)))
	}
	if snapshot(t, f, scene.ID) == nil || snapshot(t, f, scene.ID) != nil {
		t.Fatal("externalized dedupe")
	}
	s := stats(t, f)
	if s.Count != 1 || s.Bytes != int64(len(image)) {
		t.Fatal(s)
	}
	var stored int64
	if err := f.store.Reader.QueryRow(`SELECT SUM(length(doc_json)) FROM canvas_scene_versions WHERE scene_id=?`, scene.ID).Scan(&stored); err != nil || stored >= 20000 {
		t.Fatal(stored, err)
	}
	list := versions(t, f, scene.ID)
	if len(list) != 11 || list[0].Format == nil || *list[0].Format != "excalidraw" || list[0].Size >= 20000 {
		t.Fatal(list)
	}
	oldest, err := f.repo.VersionDoc(ctx, scene.ID, list[10].ID)
	if err != nil || oldest == nil || !strings.Contains(*oldest, image) || strings.Contains(*oldest, FileRefPrefix) {
		t.Fatal(oldest, err)
	}
	outer, err := orderedjson.Decode([]byte(*oldest))
	if err != nil {
		t.Fatal(err)
	}
	inner, err := orderedjson.Decode([]byte(canvasValue(outer, "source").(string)))
	if err != nil || canvasValue(canvasValue(inner, "elements").([]any)[0], "id") != "e0" {
		t.Fatal(inner, err)
	}
	if err = f.repo.Delete(ctx, scene.ID); err != nil || stats(t, f).Count != 0 {
		t.Fatal(err, stats(t, f))
	}
}
func TestSourceLiveDocExternalizesAndReferenceSavesStaySmall(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	image := "data:image/png;base64," + strings.Repeat("C", 3*1024*1024)
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f1", image}}, "e0"))
	if len(scene.DocJSON) >= 10000 {
		t.Fatal(len(scene.DocJSON))
	}
	shas := scanRefs(scene.DocJSON)
	if len(shas) != 1 || stats(t, f).Count != 1 {
		t.Fatal(shas, stats(t, f))
	}
	sha := shas[0]
	for i := 1; i <= 5; i++ {
		doc := imageDoc([][2]string{{"f1", FileRefPrefix + sha}}, fmt.Sprintf("e%d", i))
		if len(doc) >= 200000 {
			t.Fatal(len(doc))
		}
		snapshot(t, f, scene.ID)
		if _, err := f.repo.UpdateSummary(ctx, scene.ID, SceneUpdate{DocJSON: &doc}); err != nil {
			t.Fatal(err)
		}
	}
	if stats(t, f).Count != 1 {
		t.Fatal(stats(t, f))
	}
	list := versions(t, f, scene.ID)
	if list[0].Format == nil || *list[0].Format != "excalidraw" {
		t.Fatal(list)
	}
	old, err := f.repo.VersionDoc(ctx, scene.ID, list[0].ID)
	if err != nil || old == nil || !strings.Contains(*old, image) {
		t.Fatal(err)
	}
	live, err := f.repo.Get(ctx, scene.ID)
	if err != nil || live == nil || strings.Contains(live.DocJSON, image) {
		t.Fatal(err)
	}
	full, err := f.repo.RehydrateLive(ctx, *live)
	if err != nil || !strings.Contains(full.DocJSON, image) || strings.Contains(full.DocJSON, FileRefPrefix) {
		t.Fatal(err)
	}
	file, err := f.repo.FileWithWorkspaces(ctx, sha)
	if err != nil || file == nil || file.MIME != "image/png" || len(file.DataURL) != len(image) || !reflectStrings(file.Workspaces, []string{"w1"}) {
		t.Fatal(file, err)
	}
	patchCanvas(t, f, scene.ID, imageDoc(nil, "gone"))
	if stats(t, f).Count != 1 {
		t.Fatal(stats(t, f))
	}
	if err = f.repo.Delete(ctx, scene.ID); err != nil || stats(t, f).Count != 0 {
		t.Fatal(err)
	}
	if file, err = f.repo.FileWithWorkspaces(ctx, sha); err != nil || file != nil {
		t.Fatal(file, err)
	}
}
func reflectStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
func TestSourceLiveOnlyFileCollectedWhenDocumentDropsIt(t *testing.T) {
	f := canvasRepoFixture(t)
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", "data:image/png;base64,only"}}, "a"))
	if stats(t, f).Count != 1 {
		t.Fatal(stats(t, f))
	}
	patchCanvas(t, f, scene.ID, imageDoc(nil, "b"))
	if stats(t, f).Count != 0 {
		t.Fatal(stats(t, f))
	}
}
func TestSourcePruningCollectsUnreferencedFiles(t *testing.T) {
	f := canvasRepoFixture(t)
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", "data:image/png;base64,first"}}, "a"))
	if snapshot(t, f, scene.ID) == nil {
		t.Fatal("snapshot")
	}
	for i := 0; i < 30; i++ {
		patchCanvas(t, f, scene.ID, imageDoc([][2]string{{"f", fmt.Sprintf("data:image/png;base64,img%d", i)}}, fmt.Sprintf("b%d", i)))
		if snapshot(t, f, scene.ID) == nil {
			t.Fatal("snapshot")
		}
	}
	if got := stats(t, f).Count; got != 30 {
		t.Fatal(got)
	}
}
func TestSourceListVersionsReadsColumnsNotDocuments(t *testing.T) {
	f := canvasRepoFixture(t)
	doc := `{"format":"d2","source":"abc"}`
	scene := newCanvasScene(t, f, doc)
	snapshot(t, f, scene.ID)
	if _, err := f.store.Writer.Exec(`UPDATE canvas_scene_versions SET doc_json='x' WHERE scene_id=?`, scene.ID); err != nil {
		t.Fatal(err)
	}
	list := versions(t, f, scene.ID)
	if len(list) != 1 || list[0].Format == nil || *list[0].Format != "d2" || list[0].Size != int64(len(doc)) {
		t.Fatal(list)
	}
}
func TestSourceRefsIdempotentListAndRemove(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, `{"type":"otto-canvas","version":1,"format":"d2","source":""}`)
	refs, err := f.repo.ListRefsForSession(ctx, "session")
	if err != nil || len(refs) != 0 {
		t.Fatal(refs, err)
	}
	for i := 0; i < 2; i++ {
		if err = f.repo.AddRef(ctx, scene.ID, "session", "w1", "u1"); err != nil {
			t.Fatal(err)
		}
	}
	refs, err = f.repo.ListRefsForSession(ctx, "session")
	if err != nil || len(refs) != 1 || refs[0].ID != scene.ID || refs[0].Format == nil || *refs[0].Format != "d2" {
		t.Fatal(refs, err)
	}
	if err = f.repo.RemoveRef(ctx, scene.ID, "session"); err != nil {
		t.Fatal(err)
	}
	refs, err = f.repo.ListRefsForSession(ctx, "session")
	if err != nil || len(refs) != 0 {
		t.Fatal(refs, err)
	}
	if err = f.repo.RemoveRef(ctx, scene.ID, "session"); err != nil {
		t.Fatal(err)
	}
}
func TestSourceDeleteCascadesSceneRefs(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, `{"schema":1}`)
	if err := f.repo.AddRef(ctx, scene.ID, "session", "w1", "u1"); err != nil {
		t.Fatal(err)
	}
	refs, err := f.repo.ListRefsForSession(ctx, "session")
	if err != nil || len(refs) != 1 {
		t.Fatal(refs, err)
	}
	if err = f.repo.Delete(ctx, scene.ID); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err = f.store.Reader.QueryRow(`SELECT COUNT(*) FROM canvas_scene_refs WHERE scene_id=?`, scene.ID).Scan(&count); err != nil || count != 0 {
		t.Fatal(count, err)
	}
}
func TestSourceFormatColumnTracksDocumentAndSummarySkipsIt(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, `{"type":"otto-canvas","format":"d2","source":"a -> b"}`)
	list, err := f.repo.ListForWorkspace(ctx, "w1")
	if err != nil || len(list) != 1 || list[0].Format == nil || *list[0].Format != "d2" {
		t.Fatal(list, err)
	}
	row, err := f.repo.UpdateSummary(ctx, scene.ID, SceneUpdate{DocJSON: ptr(`{"type":"otto-canvas","format":"excalidraw","source":"{}"}`)})
	if err != nil || row.ID != scene.ID || row.Format == nil || *row.Format != "excalidraw" {
		t.Fatal(row, err)
	}
	if _, err = f.repo.Update(ctx, scene.ID, SceneUpdate{Title: ptr("T")}); err != nil {
		t.Fatal(err)
	}
	summary, err := f.repo.Summary(ctx, scene.ID)
	if err != nil || summary.Format == nil || *summary.Format != "excalidraw" {
		t.Fatal(summary, err)
	}
	patchCanvas(t, f, scene.ID, "not json")
	summary, err = f.repo.Summary(ctx, scene.ID)
	if err != nil || summary.Format != nil {
		t.Fatal(summary, err)
	}
	ws, err := f.repo.WorkspaceOf(ctx, scene.ID)
	if err != nil || ws == nil || *ws != "w1" {
		t.Fatal(ws, err)
	}
	ws, err = f.repo.WorkspaceOf(ctx, "missing")
	if err != nil || ws != nil {
		t.Fatal(ws, err)
	}
	_, err = f.repo.UpdateSummary(ctx, "missing", SceneUpdate{})
	requireKind(t, err, core.NotFound)
}
func TestStoredModelWireAndChronoFields(t *testing.T) {
	stamp, err := chronotime.ParseRFC3339("2016-12-31T23:59:60.5Z")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(Scene{CreatedAt: stamp, UpdatedAt: stamp})
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err = json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"story_id", "thumbnail", "section", "session_id"} {
		if string(fields[key]) != "null" {
			t.Fatal(key, string(raw))
		}
	}
	if string(fields["created_at"]) != `"2016-12-31T23:59:60.500Z"` {
		t.Fatal(string(raw))
	}
	raw, err = json.Marshal(SceneSummary{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "doc_json") || strings.Contains(string(raw), "provider") || strings.Contains(string(raw), "created_by") {
		t.Fatal(string(raw))
	}
	raw, err = json.Marshal(SceneVersion{Size: -1})
	if err != nil || !strings.Contains(string(raw), `"size":-1`) {
		t.Fatal(string(raw), err)
	}
}

// Compile-check the exact real transaction type used by failure fixtures.
var _ interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
} = (*sql.Tx)(nil)
