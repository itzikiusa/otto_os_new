package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"otto/internal/lsp"
	"otto/internal/meta"
	"otto/internal/workflows"
	"sync/atomic"
	"testing"
	"time"
)

type capabilityFakeRunner struct{ calls atomic.Int32 }

func (f *capabilityFakeRunner) Run(context.Context, string, []string, bool) ([]byte, error) {
	f.calls.Add(1)
	return nil, errors.New("private missing executable")
}

func capServiceFixture(t *testing.T) (*capabilityService, *bootFixture, string, *capabilityFakeRunner) {
	t.Helper()
	f, token, _ := workbenchActualFixture(t)
	runner := &capabilityFakeRunner{}
	env := []string{"PATH=" + t.TempDir()}
	svc, e := newCapabilityService(f.store, meta.NewRegistry(nil, meta.Host{LookupEnv: func(key string) (string, bool) {
		if key == "SHELL" {
			return "shell", true
		}
		return "", false
	}, ResolvesOnPath: func(string) bool { return false }}), capabilityHostOptions{Environment: env, Runner: runner, LSP: lsp.NewRegistry(env), OrphanedRunsSwept: func() uint64 { return 17 }})
	if e != nil {
		t.Fatal(e)
	}
	return svc, f, token, runner
}

func mountedWorkflowDecode[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	status(t, w, 200)
	var v T
	if e := json.Unmarshal(w.Body.Bytes(), &v); e != nil {
		t.Fatal(e, w.Body.String())
	}
	return v
}

func mountedWorkflowWait(t *testing.T, f *bootFixture, id string, predicate func(workflows.WorkflowRun) bool) workflows.WorkflowRun {
	t.Helper()
	end := time.Now().Add(4 * time.Second)
	for {
		r, e := workflows.NewStore(f.store).GetRun(context.Background(), id)
		if e != nil {
			t.Fatal(e)
		}
		if predicate(r) {
			return r
		}
		if r.Status == workflows.RunError || time.Now().After(end) {
			t.Fatal("mounted run did not reach expected state", r)
		}
		time.Sleep(time.Millisecond)
	}
}
