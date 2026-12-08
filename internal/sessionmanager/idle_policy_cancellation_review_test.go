package sessionmanager

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"otto/internal/sessionmodel"
)

func TestIdlePolicyRetirementSettlesAfterMaintenanceCancellation(t *testing.T) {
	m, repo, _, ws := fixture(t)
	row := idlePolicyChild(t, m, ws, sessionmodel.Agent, "claude", `{"source":"review"}`, true)
	store := repo.Pool()
	store.Writer.SetMaxOpenConns(1)
	writer, err := store.Writer.Conn(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	handle := m.LiveHandle(row.ID)
	type result struct {
		changed bool
		err     error
	}
	done := make(chan result, 1)
	go func() {
		changed, err := m.retireIdle(ctx, idleCandidate{id: row.ID, handle: handle}, time.Now(), 0, "idle", false)
		done <- result{changed, err}
	}()
	eventually(t, "idle retirement did not detach", func() bool { return !m.IsLive(row.ID) })
	// The process has been irreversibly detached; owner cancellation must join
	// its durable settlement instead of abandoning it at the blocked writer.
	cancel()
	select {
	case result := <-done:
		t.Fatalf("cancellation abandoned detached retirement before writer release: changed=%v err=%v", result.changed, result.err)
	case <-time.After(50 * time.Millisecond):
	}
	if err = writer.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case result := <-done:
		if !result.changed || result.err != nil {
			t.Fatalf("retirement failed after writer release: %+v", result)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("retirement did not settle after writer release")
	}
	stored, err := repo.Get(context.Background(), row.ID)
	if err != nil {
		t.Fatal(err)
	}
	var stamp struct{ Reason string }
	if err = json.Unmarshal(metadata(stored.Meta)["suspended"], &stamp); err != nil {
		t.Fatal(err)
	}
	if stored.Status != sessionmodel.Reconnectable || stamp.Reason != "idle" {
		t.Fatalf("detached process has stale durable state: status=%s stamp=%+v", stored.Status, stamp)
	}
}
