package workflowhttp

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"otto/internal/core"
	"otto/internal/workflows"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mattn/go-sqlite3"
)

func TestMountedWorkflowRestoreRefusesStaleAndConcurrentDefinition(t *testing.T) {
	f := setup(t)
	wf := create(t, f)
	path := "/workflows/" + wf.ID
	restore := path + "/versions/1/restore"
	edited := decode[workflows.Workflow](t, req(t, f, "PATCH", path, `{"instructions":"current v2 definition"}`))
	if wf.Version != 1 || edited.Version != 2 {
		t.Fatalf("initial and edited revisions = %d, %d", wf.Version, edited.Version)
	}

	assertConflict := func(w *httptest.ResponseRecorder, message string) {
		t.Helper()
		var problem core.Problem
		if err := json.Unmarshal(w.Body.Bytes(), &problem); w.Code != http.StatusConflict || err != nil ||
			problem.Code != "conflict" || problem.Message != message {
			t.Fatalf("restore response = HTTP %d %s, want 409 %q", w.Code, w.Body.String(), message)
		}
	}
	assertSaved := func(version int64, instructions, note string) {
		t.Helper()
		live := decode[workflows.Workflow](t, req(t, f, "GET", path, ""))
		history := decode[[]workflows.WorkflowVersion](t, req(t, f, "GET", path+"/versions", ""))
		if live.ID != wf.ID || live.Version != version || live.Instructions != instructions ||
			len(history) != int(version) || history[0].Version != version ||
			history[0].Instructions != instructions || history[0].Note != note ||
			history[0].CreatedBy != f.owner.ID {
			t.Fatalf("restore changed live definition or history: live=%+v history=%+v", live, history)
		}
	}
	assertConflict(req(t, f, "POST", restore, `{"expected_version":1,"note":"stale restore"}`),
		"conflict: workflow changed elsewhere (now version 2)")
	assertSaved(2, "current v2 definition", "edited")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	f.db.Reader.SetMaxOpenConns(1)
	conn, err := f.db.Reader.Conn(ctx)
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	defer cancel()

	atHistory, writerDone := make(chan struct{}), make(chan struct{})
	var intercepted atomic.Bool
	// The version query prepares after the handler has read and authorized the
	// live workflow. Let a writer on the independent WAL pool commit before it
	// continues to publication, without changing the production route or stores.
	err = conn.Raw(func(raw any) error {
		raw.(*sqlite3.SQLiteConn).RegisterAuthorizer(func(action int, table, column, _ string) int {
			if action == sqlite3.SQLITE_READ && table == "workflow_versions" && column == "version" &&
				intercepted.CompareAndSwap(false, true) {
				close(atHistory)
				select {
				case <-writerDone:
				case <-ctx.Done():
					return sqlite3.SQLITE_DENY
				}
			}
			return sqlite3.SQLITE_OK
		})
		return nil
	})
	closeErr := conn.Close()
	if err != nil || closeErr != nil {
		t.Fatalf("install history query barrier: %v %v", err, closeErr)
	}

	const concurrent = "concurrent v3 writer"
	var saved workflows.Workflow
	var writerErr error
	go func() {
		defer close(writerDone)
		select {
		case <-atHistory:
			instructions := concurrent
			saved, writerErr = f.store.Publish(ctx, wf.ID, workflows.PublishPatch{
				Instructions: &instructions, Actor: &f.owner.ID, Note: "concurrent writer",
			})
		case <-ctx.Done():
			writerErr = ctx.Err()
		}
	}()
	defer func() { cancel(); <-writerDone }()

	w := req(t, f, "POST", restore, `{"note":"racing restore without a version"}`)
	if !intercepted.Load() {
		t.Fatal("omitted-version restore did not read its historical snapshot")
	}
	select {
	case <-writerDone:
	case <-ctx.Done():
		t.Fatalf("writer did not finish: %v", ctx.Err())
	}
	if writerErr != nil || saved.ID != wf.ID || saved.Version != 3 {
		t.Fatalf("independent writer did not commit v3: %+v %v", saved, writerErr)
	}
	assertConflict(w, "conflict: workflow changed elsewhere (now version 3)")
	assertSaved(3, concurrent, "concurrent writer")
}
