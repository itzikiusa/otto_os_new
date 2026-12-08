package runwithotto

import (
	"context"
	"otto/internal/events"
	"strings"
	"testing"
	"time"
)

func TestSourceRecoveryFailsOnlyLostLiveWorkAndProjects(t *testing.T) {
	r, first, bus := controlFixture(t)
	ctx := context.Background()
	statuses := []Status{StatusExecuting, StatusReviewing, StatusQueued, StatusAwaitingApproval, StatusCompleted, StatusRejected, StatusCancelled, StatusFailed}
	runs := []Run{first}
	for i := 1; i < len(statuses); i++ {
		v, e := r.o.Service.repo.Create(ctx, NewRun{WorkspaceID: "ws", Title: "recover", SourceKind: SourceChannel, SourceRef: "thread", Mode: SingleAgent, OriginKind: OriginUI, CreatedBy: "root"})
		if e != nil {
			t.Fatal(e)
		}
		runs = append(runs, v)
	}
	for i, v := range runs {
		if e := r.o.Service.repo.SetStatus(ctx, v.ID, statuses[i]); e != nil {
			t.Fatal(e)
		}
	}
	sub := bus.Subscribe()
	defer sub.Close()
	if e := r.RecoverInterrupted(ctx); e != nil {
		t.Fatal(e)
	}
	for i, v := range runs {
		got, e := r.o.Service.repo.Get(ctx, v.ID)
		if e != nil {
			t.Fatal(e)
		}
		es, e := r.o.Service.repo.ListEvents(ctx, v.ID)
		if e != nil {
			t.Fatal(e)
		}
		if i < 2 {
			if got.Status != StatusFailed || got.Error == nil || *got.Error != "interrupted by daemon restart" || len(es) != 1 || es[0].Kind != "stage_error" || es[0].Status == nil || *es[0].Status != "failed" || !strings.Contains(es[0].Message, "branch's commits are preserved") {
				t.Fatal(got, es)
			}
		} else if got.Status != statuses[i] || len(es) != 0 {
			t.Fatal("unrelated state changed", got, es)
		}
	}
	seen := map[string]bool{}
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	for len(seen) < 2 {
		ev, e := sub.Recv(wait)
		if e != nil {
			t.Fatal(e)
		}
		if changed, ok := ev.(events.OttoRunUpdated); ok {
			if changed.Status != "failed" || (changed.RunID != runs[0].ID && changed.RunID != runs[1].ID) {
				t.Fatal(ev)
			}
			seen[changed.RunID] = true
		}
	}
	if e := r.RecoverInterrupted(ctx); e != nil {
		t.Fatal(e)
	}
	for _, v := range runs[:2] {
		es, e := r.o.Service.repo.ListEvents(ctx, v.ID)
		if e != nil || len(es) != 1 {
			t.Fatal("recovery replay duplicated", es, e)
		}
	}
}

func TestSourceSupervisorStopInterruptsBorrowedDatabaseScan(t *testing.T) {
	r, run, _ := controlFixture(t)
	reader := r.o.Service.o.Store.Reader
	reader.SetMaxOpenConns(1)
	held, e := reader.Conn(context.Background())
	if e != nil {
		t.Fatal(e)
	}
	supervisor, e := r.StartSupervisor()
	if e != nil {
		held.Close()
		t.Fatal(e)
	}
	time.Sleep(20 * time.Millisecond)
	done := make(chan struct{})
	go func() { supervisor.Close(); close(done) }()
	select {
	case <-done:
	case <-time.After(time.Second):
		held.Close()
		t.Fatal("stop waited for borrowed database")
	}
	held.Close()
	got, e := r.o.Service.repo.Get(context.Background(), run.ID)
	if e != nil || got.Status != StatusQueued {
		t.Fatal("scan launched work after stop", got, e)
	}
	supervisor.Close()
}
