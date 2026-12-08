package apiclient

import (
	"context"
	"database/sql"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSavedHistoryPruneIsOwnedNonblockingAndSourceThrottled(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	allowLocal(t, r, "w1")
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) { _, _ = io.WriteString(w, "ok") }))
	defer peer.Close()
	saved, err := r.SaveRequest(ctx, "w1", "", UpsertRequest{Name: "Saved", Method: "GET", URL: peer.URL})
	if err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	defer e.Close()
	// Seed actual sends with source keep-all defaults, then configure retention.
	for i := 0; i < 2; i++ {
		if _, err := e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := r.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"allow_local":true,"history_max_rows":1}}' WHERE id='w1'`); err != nil {
		t.Fatal(err)
	}
	// Exercise the same scheduler at an explicit later Instant without changing
	// production clocks or sleeping30s; source throttle admits the next pass.
	held, release := make(chan struct{}), make(chan struct{})
	lockDone := make(chan error, 1)
	go func() {
		lockDone <- r.store.WithWrite(ctx, func(tx *sql.Tx) error { close(held); <-release; return nil })
	}()
	<-held
	scheduled := make(chan struct{})
	go func() { e.scheduleHistoryPruneAt("w1", time.Now().Add(31*time.Second)); close(scheduled) }()
	select {
	case <-scheduled:
	case <-time.After(time.Second):
		close(release)
		<-lockDone
		t.Fatal("response path blocked on retention SQL")
	}
	close(release)
	if err := <-lockDone; err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(time.Second)
	for {
		var count int
		if err := r.store.Reader.QueryRow("SELECT count(*) FROM api_history WHERE workspace_id='w1'").Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("actual prune did not finish", count)
		}
		time.Sleep(time.Millisecond)
	}
	// Still within30s of the admitted prune: a new actual send is retained until
	// the next permitted pass, rather than deleting synchronously per request.
	if _, err := e.RunSaved(ctx, "w1", saved.ID, Actor{UserID: "alice"}, RunSavedRequestReq{}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := r.store.Reader.QueryRow("SELECT count(*) FROM api_history WHERE workspace_id='w1'").Scan(&count); err != nil || count != 2 {
		t.Fatal(count, err)
	}
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.pruner.done:
	default:
		t.Fatal("prune worker not joined before borrowed Store shutdown")
	}
}

func TestHistoryPrunerCloseCancelsQueuedStoreWriter(t *testing.T) {
	ctx := context.Background()
	r := testRepo(t)
	if _, err := r.store.Writer.Exec(`UPDATE workspaces SET settings_json='{"api_client":{"history_max_rows":1}}' WHERE id='w1'`); err != nil {
		t.Fatal(err)
	}
	e := newTestExecutor(t, r, &memorySecrets{values: map[string]string{}})
	held, release := make(chan struct{}), make(chan struct{})
	lockDone := make(chan error, 1)
	go func() {
		lockDone <- r.store.WithWrite(ctx, func(tx *sql.Tx) error { close(held); <-release; return nil })
	}()
	<-held
	e.scheduleHistoryPruneAt("w1", time.Now())
	closed := make(chan struct{})
	go func() { _ = e.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(time.Second):
		close(release)
		<-lockDone
		t.Fatal("Close did not cancel/join borrowed writer admission")
	}
	close(release)
	if err := <-lockDone; err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.pruner.done:
	default:
		t.Fatal("retention worker left running")
	}
}
