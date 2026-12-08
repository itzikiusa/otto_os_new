//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/apiclient"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workflows"
	"testing"
	"time"
)

func TestWorkflowHostBorrowsExactAPIExecutorAndRejectsAnotherEventBus(t *testing.T) {
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	usage := f.compose(t)
	executor, e := apiclient.NewExecutor(apiclient.NewRepository(f.store), secrets.NewFileStore(t.TempDir()), f.bus)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := executor.Close(); e != nil {
			t.Error(e)
		}
	})
	options := workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: gitservice.NewStore(f.store), API: executor}
	r, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, usage, options)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	if e = executor.Close(); e != nil {
		t.Fatal(e)
	}
	// The actual borrowed executor's admission refusal must reach this real run.
	// No SQL/secret/network work is admitted by an already closed executor.
	wf, e := r.store.Create(f.ctx, f.session.WorkspaceID, "Borrowed API", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "api", Kind: "api_run", Params: json.RawMessage(`{"url":"http://127.0.0.1:1/unused"}`)}}}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.service.Start(f.ctx, workflows.StartRequest{WorkflowID: wf.ID, WorkspaceID: wf.WorkspaceID, CreatedBy: &f.owner.ID, Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	end := time.Now().Add(3 * time.Second)
	for {
		row, e := r.store.GetRun(f.ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if row.Status == workflows.RunError {
			if len(row.Nodes) != 1 || row.Nodes[0].Error == nil || *row.Nodes[0].Error != apiclient.ErrExecutorClosed.Error() {
				t.Fatal(row)
			}
			break
		}
		if time.Now().After(end) {
			t.Fatal(row)
		}
		time.Sleep(time.Millisecond)
	}
	otherBus, e := events.NewBus(16)
	if e != nil {
		t.Fatal(e)
	}
	defer otherBus.Close()
	other, e := apiclient.NewExecutor(apiclient.NewRepository(f.store), secrets.NewFileStore(t.TempDir()), otherBus)
	if e != nil {
		t.Fatal(e)
	}
	defer other.Close()
	options.API = other
	bad, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, usage, options)
	if bad != nil {
		bad.Close()
	}
	if e == nil {
		t.Fatal("API executor from unrelated event bus accepted")
	}
}
