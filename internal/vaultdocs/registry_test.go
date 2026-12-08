package vaultdocs

import (
	"context"
	"log/slog"
	"sync"
	"testing"
)

func registryFixture(t *testing.T) *Service {
	t.Helper()
	r := testRepository(t)
	ctx, cancel := context.WithCancel(context.Background())
	s := &Service{ctx: ctx, cancel: cancel, repo: r, store: r.store, runs: map[string]*runEntry{}, logger: slog.Default()}
	t.Cleanup(s.Close)
	return s
}
func TestSourceRegistryTerminalFencesAndSnapshots(t *testing.T) {
	s := registryFixture(t)
	v := recoveryRun()
	if e := s.insertRun(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	s.finishRun(v.ID, "cancelled", nil)
	s.finishRun(v.ID, "done", nil)
	s.withRun(v.ID, func(r *Run) { r.Agents[0].State = "running" })
	got, ok := s.snapshot(v.ID)
	if !ok || got.State != "cancelled" || got.FinishedAt == nil || got.Agents[0].State != "done" {
		t.Fatal(got)
	}
	got.Agents[0].State = "tampered"
	again, _ := s.snapshot(v.ID)
	if again.Agents[0].State != "done" {
		t.Fatal("snapshot alias")
	}
	s.finalizeRun(context.Background(), v.ID)
	if _, ok = s.snapshot(v.ID); ok {
		t.Fatal("terminal persisted run not evicted")
	}
	row, e := s.repo.Get(context.Background(), v.ID)
	if e != nil || row == nil || row.State != "cancelled" {
		t.Fatal(row, e)
	}
}
func TestSourcePersisterCoalescesAndFlushesLatest(t *testing.T) {
	s := registryFixture(t)
	v := recoveryRun()
	if e := s.insertRun(context.Background(), v); e != nil {
		t.Fatal(e)
	}
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s.withRun(v.ID, func(r *Run) { r.Written = append(r.Written, "a.md") })
			s.persist(v.ID)
		}()
	}
	wg.Wait()
	s.withRun(v.ID, func(r *Run) { r.State = "done" })
	if !s.flushRun(context.Background(), v.ID) {
		t.Fatal("flush failed")
	}
	row, e := s.repo.Get(context.Background(), v.ID)
	if e != nil {
		t.Fatal(e)
	}
	got, e := RowToRun(*row)
	if e != nil || len(got.Written) != 40 || got.State != "done" {
		t.Fatal(got, e)
	}
}
func TestServiceCloseJoinsAdmittedWorkersAndRefusesLateAdmission(t *testing.T) {
	s := registryFixture(t)
	entered := make(chan struct{})
	done := make(chan struct{})
	if !s.spawn(func() { close(entered); <-s.ctx.Done(); close(done) }) {
		t.Fatal("admission denied")
	}
	<-entered
	s.Close()
	select {
	case <-done:
	default:
		t.Fatal("worker not joined")
	}
	if s.spawn(func() { t.Error("late worker ran") }) {
		t.Fatal("closed service admitted worker")
	}
	s.Close()
}
