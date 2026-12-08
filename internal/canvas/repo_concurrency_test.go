package canvas

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
	"otto/internal/core"
)

func TestRepositoryPortableReadHoldsImagesAgainstConcurrentGC(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	image := "data:image/png;base64,coherent"
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", image}}, "a"))
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	unblock := func() { releaseOnce.Do(func() { close(release) }) }
	defer unblock()
	var observed atomic.Bool
	conn, err := f.store.Writer.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	err = conn.Raw(func(raw any) error {
		raw.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(action int, table, column, _ string) int {
			if action == sqlite3.SQLITE_READ && table == "canvas_files" && column == "sha256" && observed.CompareAndSwap(false, true) {
				close(entered)
				<-release
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	})
	if err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	if err = conn.Close(); err != nil {
		t.Fatal(err)
	}
	// This pauses the actual SQLite image SELECT after the scene row was read,
	// without substituting a fake reader or adding a production test hook.
	type copied struct {
		scene *Scene
		err   error
	}
	copyDone := make(chan copied, 1)
	editDone := make(chan error, 1)
	go func() { s, e := f.repo.PortableScene(ctx, scene.ID); copyDone <- copied{s, e} }()
	select {
	case <-entered:
	case <-time.After(3 * time.Second):
		cancel()
		unblock()
		t.Fatal("portable read did not reach its source writer snapshot image query")
	}
	go func() {
		_, e := f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: ptr(imageDoc(nil, "removed"))})
		editDone <- e
	}()
	unblock()
	var result copied
	select {
	case result = <-copyDone:
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("portable read did not finish")
	}
	if result.err != nil || result.scene == nil || !strings.Contains(result.scene.DocJSON, image) || strings.Contains(result.scene.DocJSON, FileRefPrefix) {
		t.Fatal(result.scene, result.err)
	}
	select {
	case err = <-editDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		cancel()
		t.Fatal("queued image removal did not finish")
	}
	if stats(t, f).Count != 0 {
		t.Fatal("concurrent edit did not collect now-unreferenced image", stats(t, f))
	}
	conn, err = f.store.Writer.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err = conn.Raw(func(raw any) error { raw.(*sqlite3.SQLiteConn).RegisterAuthorizer(nil); return nil }); err != nil {
		t.Fatal(err)
	}
}
func TestRepositoryUnchangedRefSaveWritesNoReferenceRows(t *testing.T) {
	f := canvasRepoFixture(t)
	ctx := context.Background()
	scene := newCanvasScene(t, f, imageDoc([][2]string{{"f", "data:image/png;base64,one"}}, "a"))
	for _, q := range []string{
		`CREATE TRIGGER reject_ref_insert BEFORE INSERT ON canvas_scene_files BEGIN SELECT RAISE(ABORT,'unexpected ref insert'); END`,
		`CREATE TRIGGER reject_ref_delete BEFORE DELETE ON canvas_scene_files BEGIN SELECT RAISE(ABORT,'unexpected ref delete'); END`,
	} {
		if _, err := f.store.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.repo.UpdateSummary(ctx, scene.ID, SceneUpdate{DocJSON: &scene.DocJSON}); err != nil {
		t.Fatal("unchanged ref set was rewritten", err)
	}
	if stats(t, f).Count != 1 {
		t.Fatal(stats(t, f))
	}
}
func TestRepositoryCanceledWriteAdmissionAndConcurrentCAS(t *testing.T) {
	f := canvasRepoFixture(t)
	scene := newCanvasScene(t, f, `{"format":"d2","source":"base"}`)
	entered, release := make(chan struct{}), make(chan struct{})
	held := make(chan error, 1)
	go func() {
		held <- f.store.WithWrite(context.Background(), func(_ *sql.Tx) error { close(entered); <-release; return nil })
	}()
	<-entered
	ctx, cancel := context.WithCancel(context.Background())
	canceled := make(chan error, 1)
	go func() {
		_, e := f.repo.Update(ctx, scene.ID, SceneUpdate{DocJSON: ptr(`{"source":"canceled"}`)})
		canceled <- e
	}()
	cancel()
	select {
	case err := <-canceled:
		if err == nil {
			t.Fatal("canceled write returned success")
		}
	case <-time.After(3 * time.Second):
		close(release)
		t.Fatal("canceled waiter retained writer admission")
	}
	close(release)
	if err := <-held; err != nil {
		t.Fatal(err)
	}
	current, err := f.repo.Get(context.Background(), scene.ID)
	if err != nil || current == nil || current.DocJSON != scene.DocJSON {
		t.Fatal(current, err)
	}
	results := make(chan error, 2)
	var workers sync.WaitGroup
	for i := 0; i < 2; i++ {
		workers.Add(1)
		go func(i int) {
			defer workers.Done()
			_, e := f.repo.Update(context.Background(), scene.ID, SceneUpdate{DocJSON: ptr(fmt.Sprintf(`{"winner":%d}`, i)), ExpectUpdatedAt: &current.UpdatedAt})
			results <- e
		}(i)
	}
	workers.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else {
			requireKind(t, err, core.Conflict)
			conflict++
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
}
