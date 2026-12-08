//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/agentrun"
	"otto/internal/contextengine"
	"otto/internal/gitservice"
	"otto/internal/meta"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/skillinline"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

// Closing the actual supplied turn service provides a concrete admission result
// before any provider startup. A replacement or omitted runner cannot reproduce
// its refusal through the real persisted workflow driver.
func TestWorkflowHostBorrowsExactManagedTurnsWithoutStartingProvider(t *testing.T) {
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	usage := f.compose(t)
	turns := agentrun.NewService(f.manager)
	if e := turns.Close(context.Background()); e != nil {
		t.Fatal(e)
	}
	skills, e := skillinline.New(contextengine.NewLibrary(t.TempDir()), f.opts.Home)
	if e != nil {
		t.Fatal(e)
	}
	host := &workflows.AgentHost{Turns: turns, Manager: f.manager, Providers: providers, Skills: skills, Home: f.opts.Home}
	r, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, usage, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: gitservice.NewStore(f.store), Agents: host})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	wf, e := r.store.Create(f.ctx, f.session.WorkspaceID, "Borrowed managed turns", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "agent", Kind: "agent_prompt", Params: json.RawMessage(`{"prompt":"Never start an installed provider"}`), Retry: &workflows.RetryPolicy{MaxAttempts: 0, Factor: 2}}}}, f.owner.ID)
	if e != nil {
		t.Fatal(e)
	}
	run, e := r.service.Start(f.ctx, workflows.StartRequest{WorkflowID: wf.ID, WorkspaceID: wf.WorkspaceID, CreatedBy: &f.owner.ID, Input: json.RawMessage(`{}`)})
	if e != nil {
		t.Fatal(e)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		row, e := r.store.GetRun(f.ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if row.Status == workflows.RunError {
			if len(row.Nodes) != 1 || row.Nodes[0].Error == nil || !strings.Contains(*row.Nodes[0].Error, "agent turn service is closed") {
				t.Fatal("actual borrowed closed-turn refusal lost", row)
			}
			if len(row.Nodes[0].Sessions) != 0 || f.manager.LiveCount() != 0 {
				t.Fatal("closed runner started or associated a provider", row)
			}
			break
		}
		if time.Now().After(deadline) {
			t.Fatal(row)
		}
		time.Sleep(time.Millisecond)
	}
}
