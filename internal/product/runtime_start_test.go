package product

import (
	"context"
	"testing"
	"time"
)

func TestSourceProductSupervisedRunnerPanicRunsCrashHook(t *testing.T) {
	owner := newStudioTasks()
	defer owner.Close(context.Background())
	crashed := make(chan struct{})
	done, e := startProductSupervised(owner, func(context.Context) { panic("lens parser unwrap") }, func(context.Context) { close(crashed) })
	if e != nil {
		t.Fatal(e)
	}
	select {
	case <-crashed:
	case <-time.After(time.Second):
		t.Fatal("crash hook not run")
	}
	<-done
	called := false
	done, e = startProductSupervised(owner, func(context.Context) {}, func(context.Context) { called = true })
	if e != nil {
		t.Fatal(e)
	}
	<-done
	if called {
		t.Fatal("no crash hook after clean run")
	}
}
func TestRuntimeTypedStartsRejectClosedOwnerWithoutProvider(t *testing.T) {
	r := &Runtime{tasks: newStudioTasks()}
	if e := r.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	for _, run := range []func() error{func() error { return r.StartRewrite(context.Background(), RewriteRequest{}) }, func() error { return r.StartGenerateTests(context.Background(), TestGenerationRequest{}) }, func() error { return r.StartGeneratePlan(context.Background(), PlanRequest{}) }, func() error { return r.StartAnalysis(context.Background(), AnalysisRequest{}) }} {
		if e := run(); e == nil {
			t.Fatal("closed runtime admitted source launcher")
		}
	}
}
func TestProductSupervisedOwnerCancellationJoinsFinalizer(t *testing.T) {
	owner := newStudioTasks()
	started, finalized := make(chan struct{}), make(chan struct{})
	_, e := startProductSupervised(owner, func(ctx context.Context) { close(started); <-ctx.Done() }, func(ctx context.Context) {
		if ctx.Err() != nil {
			t.Error("cancelled DB finalizer context")
		}
		close(finalized)
	})
	if e != nil {
		t.Fatal(e)
	}
	<-started
	if e = owner.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	select {
	case <-finalized:
	default:
		t.Fatal("Close returned before crash finalization")
	}
}
