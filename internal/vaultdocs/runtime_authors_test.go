package vaultdocs

import (
	"context"
	"errors"
	"otto/internal/agentrun"
	"otto/internal/core"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func runtimeAuthorFixture(t *testing.T) (*Service, string, *agentrun.SlotControl) {
	t.Helper()
	s := registryFixture(t)
	run := recoveryRun()
	run.ID = "author-" + core.NewID()
	run.State = "running"
	run.Agents = run.Agents[:2]
	run.Review = DefaultReview()
	for i := range run.Agents {
		run.Agents[i].Index = uint(i)
		run.Agents[i].State = "pending"
		run.Agents[i].SessionID = nil
	}
	if e := s.insertRun(context.Background(), run); e != nil {
		t.Fatal(e)
	}
	ctl := s.writerControl(run.ID)
	ctl.Poll = 5 * time.Millisecond
	return s, run.ID, ctl
}
func TestSourceUserRetryRerunsOnlyFailedWriter(t *testing.T) {
	s, id, ctl := runtimeAuthorFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var calls [2]atomic.Int32
	_, queue := s.runControl(id)
	retried := make(chan struct{})
	slots := []agentrun.Reviewer[struct{}]{func(ctx context.Context) (struct{}, error) {
		calls[0].Add(1)
		deadline := time.NewTimer(time.Second)
		defer deadline.Stop()
		ticker := time.NewTicker(time.Millisecond)
		defer ticker.Stop()
		for {
			run, _ := s.snapshot(id)
			if run.Agents[1].State == "error" {
				break
			}
			select {
			case <-ctx.Done():
				return struct{}{}, ctx.Err()
			case <-deadline.C:
				return struct{}{}, errors.New("failed writer never became visible")
			case <-ticker.C:
			}
		}
		if e := queue.Request(1); e != nil {
			return struct{}{}, e
		}
		s.withRun(id, func(r *Run) { r.Agents[1].State, r.Agents[1].Error = "pending", nil })
		select {
		case <-retried:
			return struct{}{}, nil
		case <-ctx.Done():
			return struct{}{}, ctx.Err()
		}
	}, func(context.Context) (struct{}, error) {
		if calls[1].Add(1) == 1 {
			return struct{}{}, errors.New("auth expired")
		}
		close(retried)
		return struct{}{}, nil
	}}
	done := agentrun.RunSlots(ctx, slots, ctl)
	if len(done) != 2 || calls[0].Load() != 1 || calls[1].Load() != 2 {
		t.Fatal(len(done), calls[0].Load(), calls[1].Load())
	}
	run, _ := s.snapshot(id)
	if run.Agents[0].State != "done" || run.Agents[1].State != "done" || run.Agents[1].Error != nil {
		t.Fatal(run)
	}
	if !queue.IsClosed(1) || queue.Request(1) == nil {
		t.Fatal("settled source slot accepted another retry")
	}
}
func TestSourceFailedWriterStillSummarizesSurvivorAndRecordsFailure(t *testing.T) {
	s, id, ctl := runtimeAuthorFixture(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := agentrun.RunSlots(ctx, []agentrun.Reviewer[struct{}]{func(ctx context.Context) (struct{}, error) {
		select {
		case <-time.After(20 * time.Millisecond):
			return struct{}{}, nil
		case <-ctx.Done():
			return struct{}{}, ctx.Err()
		}
	}, func(context.Context) (struct{}, error) { return struct{}{}, errors.New("quota") }}, ctl)
	if len(done) != 1 || done[0].Index != 0 {
		t.Fatal(done)
	}
	run, _ := s.snapshot(id)
	if run.Agents[1].State != "error" || run.Agents[1].Error == nil || *run.Agents[1].Error != "quota" {
		t.Fatal(run)
	}
	sumCtl := *ctl
	sumCtl.MaxAutoRetries, sumCtl.Wait = 0, agentrun.RetryNever
	seen := []uint{}
	summary, cancelled := agentrun.SummarizeWithRetries(ctx, done, &sumCtl, func(_ context.Context, results []agentrun.IndexedResult[struct{}]) (bool, error) {
		for _, r := range results {
			seen = append(seen, r.Index)
		}
		return false, errors.New("summarizer vanished")
	}, func([]agentrun.IndexedResult[struct{}]) bool { return false })
	if cancelled || !reflect.DeepEqual(seen, []uint{0}) || summary.Value || summary.Error == nil || summary.Error.Error() != "summarizer vanished" {
		t.Fatal(cancelled, seen, summary)
	}
	run, _ = s.snapshot(id)
	if run.State != "summarizing" || run.Summarizer.State != "error" || run.Summarizer.Error == nil || *run.Summarizer.Error != "summarizer vanished" {
		t.Fatal(run)
	}
}
