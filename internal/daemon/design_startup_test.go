package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"otto/internal/designhall"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDesignStartupCompositionRemainsInertUntilExplicitActivation(t *testing.T) {
	f := newDesignHallHostFixture(t)
	var before int
	if e := f.store.Reader.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='design_search_fts'").Scan(&before); e != nil {
		t.Fatal(e)
	}
	r := f.compose(t, context.Background())
	_ = r
	var after int
	if e := f.store.Reader.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='design_search_fts'").Scan(&after); e != nil {
		t.Fatal(e)
	}
	if after != before {
		t.Fatalf("Design composition activated FTS before explicit startup: before=%d after=%d", before, after)
	}
}

func TestDesignStartupActualPrivateBackfillImportAndNoOriginalDataChanges(t *testing.T) {
	f := newDesignHallHostFixture(t)
	ctx := context.Background()
	actor, e := f.tokens.Authenticate(ctx, f.token)
	if e != nil {
		t.Fatal(e)
	}
	service := designhall.NewService(designhall.NewStore(f.store), f.dir, f.bus)
	saved, e := service.CreateArtifact(ctx, designhall.CreateInput{WorkspaceID: f.workspace, Format: "html", Title: "Existing artifact", Content: []byte("<p>quartz backfill body</p>"), Meta: json.RawMessage(`{}`), CreatedBy: actor.EffectiveUser.ID, Author: designhall.UserAuthor(actor.EffectiveUser.ID), Validate: true})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.ExecContext(ctx, `INSERT INTO product_stories(id,workspace_id,source_kind,account_id,source_key,title,url,created_by,created_at,updated_at) VALUES('startup-source-story',?,'jira','private','PRIV-1','Original','https://example.invalid',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.workspace, actor.EffectiveUser.ID); e != nil {
		t.Fatal(e)
	}
	relative := "product/attachments/startup-source-story/original.html"
	path := filepath.Join(f.dir, relative)
	original := []byte("<h1>original legacy bytes</h1>")
	if e = os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(path, original, 0600); e != nil {
		t.Fatal(e)
	}
	before, e := os.Stat(path)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.store.Writer.ExecContext(ctx, `INSERT INTO product_attachments(id,story_id,workspace_id,filename,mime,size_bytes,storage_path,kind,source,meta_json,created_by,created_at,updated_at) VALUES('startup-source-attachment','startup-source-story',?,'original.html','text/html',?,?,'design','agent','{}',?,'2026-01-01T00:00:00Z','2026-01-01T00:00:00Z')`, f.workspace, len(original), relative, actor.EffectiveUser.ID); e != nil {
		t.Fatal(e)
	}
	externalOriginal := filepath.Join(t.TempDir(), "original-profile-sentinel")
	if e = os.WriteFile(externalOriginal, []byte("outside selected profile"), 0600); e != nil {
		t.Fatal(e)
	}
	r := f.compose(t, ctx)
	if mirror, e := r.service.Store().FindBySource(ctx, designhall.SourceAttachment, "startup-source-attachment"); e != nil || mirror != nil {
		t.Fatal("constructor imported before activation", mirror, e)
	}
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	done := r.startupDone
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("private startup did not finish")
	}
	var count int
	if e = f.store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM design_search_fts WHERE artifact_id=? AND design_search_fts MATCH 'quartz'`, saved.Artifact.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal("preexisting content not backfilled", count, e)
	}
	mirror, e := r.service.Store().FindBySource(ctx, designhall.SourceAttachment, "startup-source-attachment")
	if e != nil || mirror == nil {
		t.Fatal("actual startup omitted legacy mirror", mirror, e)
	}
	_, body, e := r.service.HeadContent(ctx, *mirror)
	if e != nil || !bytes.Equal(body, original) {
		t.Fatal(string(body), e)
	}
	if e = r.Start(ctx); e != nil {
		t.Fatal(e)
	}
	if r.startupDone != done {
		t.Fatal("startup launched twice")
	}
	if e = f.store.Reader.QueryRowContext(ctx, "SELECT count(*) FROM design_versions WHERE artifact_id=?", mirror.ID).Scan(&count); e != nil || count != 1 {
		t.Fatal("startup duplicated import version", count, e)
	}
	actual, e := os.ReadFile(path)
	if e != nil || !bytes.Equal(actual, original) {
		t.Fatal("legacy bytes changed", e)
	}
	after, e := os.Stat(path)
	if e != nil || after.Mode() != before.Mode() || !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("legacy metadata changed", e)
	}
	sentinel, e := os.ReadFile(externalOriginal)
	if e != nil || string(sentinel) != "outside selected profile" {
		t.Fatal("unselected profile changed", e)
	}
	var stamp string
	if e = f.store.Reader.QueryRowContext(ctx, "SELECT updated_at FROM product_attachments WHERE id='startup-source-attachment'").Scan(&stamp); e != nil || stamp != "2026-01-01T00:00:00Z" {
		t.Fatal("source row changed", stamp, e)
	}
}
func TestDesignStartupFailureIsBackgroundAndDoesNotFailHost(t *testing.T) {
	f := newDesignHallHostFixture(t)
	r := f.compose(t, context.Background())
	if _, e := f.store.Writer.Exec("DROP TABLE product_attachments"); e != nil {
		t.Fatal(e)
	}
	if e := r.Start(context.Background()); e != nil {
		t.Fatal("source import failure escaped into startup", e)
	}
	select {
	case <-r.startupDone:
	case <-time.After(3 * time.Second):
		t.Fatal("failed startup did not settle")
	}
	status(t, call(t, r, "GET", "/api/v1/design/projects", "", f.token, nil), 200)
}
func TestDesignStartupCloseCancelsAndJoinsOwnedJob(t *testing.T) {
	f := newDesignHallHostFixture(t)
	r := f.compose(t, context.Background())
	entered, cancelled, release := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var count atomic.Int32
	r.startupImport = func(ctx context.Context) { count.Add(1); close(entered); <-ctx.Done(); close(cancelled); <-release }
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	if e := r.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	if e := r.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("job never started")
	}
	if count.Load() != 1 {
		t.Fatal("duplicate job", count.Load())
	}
	closed := make(chan error, 1)
	go func() { closed <- r.Close() }()
	select {
	case <-cancelled:
	case <-time.After(time.Second):
		t.Fatal("job lifetime not cancelled")
	}
	select {
	case e := <-closed:
		t.Fatal("Close returned before job joined", e)
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case e := <-closed:
		if e != nil {
			t.Fatal(e)
		}
	case <-time.After(time.Second):
		t.Fatal("Close failed to join released job")
	}
	if e := f.store.Reader.Ping(); e != nil {
		t.Fatal("borrowed state closed", e)
	}
	if e := r.Start(context.Background()); e == nil {
		t.Fatal("startup admitted after Close")
	}
}
func TestDesignStartupRechecksValidationMarkerAndCancelledCallerBeforeEffects(t *testing.T) {
	f := newDesignHallHostFixture(t)
	r := f.compose(t, context.Background())
	var calls atomic.Int32
	r.startupImport = func(context.Context) { calls.Add(1) }
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if e := r.Start(ctx); e == nil {
		t.Fatal("cancelled startup admitted")
	}
	if e := os.WriteFile(filepath.Join(f.dir, "OTTO_MIGRATION_VALIDATION_ONLY"), []byte("private snapshot"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := r.Start(context.Background()); e == nil || !strings.Contains(e.Error(), "validation-only") {
		t.Fatal(e)
	}
	if calls.Load() != 0 {
		t.Fatal("validation-only state activated")
	}
	var count int
	if e := f.store.Reader.QueryRow("SELECT count(*) FROM sqlite_master WHERE name='design_search_fts'").Scan(&count); e != nil || count != 0 {
		t.Fatal("validation-only created FTS", count, e)
	}
}
