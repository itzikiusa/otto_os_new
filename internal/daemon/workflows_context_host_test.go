//go:build !otto_git_plugin_only

package daemon

import (
	"context"
	"encoding/json"
	"otto/internal/gitservice"
	"otto/internal/issues"
	"otto/internal/meta"
	"otto/internal/secrets"
	"otto/internal/sessionmanager"
	"otto/internal/sessionsrepo"
	"otto/internal/workflows"
	"strings"
	"testing"
	"time"
)

func TestWorkflowHostUsesActualIssueContextWithoutNetworkOrAgent(t *testing.T) {
	f := newUsageHostFixture(t)
	providers := meta.NewRegistry(nil, meta.Host{LookupEnv: func(string) (string, bool) { return "", false }, ResolvesOnPath: func(string) bool { return false }})
	f.manager = sessionmanager.New(sessionsrepo.New(f.store), f.bus, providers, sessionmanager.Options{Home: f.opts.Home, DataDir: t.TempDir(), IngestBase: f.opts.APIOrigin, Isolated: true})
	t.Cleanup(func() { f.manager.ShutdownAll(context.Background()) })
	usage := f.compose(t)
	host := &workflows.WorkflowContextHost{Issues: issues.NewRepository(f.store), Clients: issues.NewClientPool(), Secrets: secrets.NewFileStore(t.TempDir())}
	t.Cleanup(host.Clients.CloseIdleConnections)
	a, e := host.Issues.CreateAccount(f.ctx, issues.NewIssueAccount{UserID: f.owner.ID, Provider: issues.Jira, TokenRef: "deliberately-missing-private-fixture-ref", BaseURL: "http://127.0.0.1:1/never-contact"})
	if e != nil {
		t.Fatal(e)
	}
	r, e := composeWorkflows(f.ctx, f.store, f.tokens, f.policy, f.manager, providers, f.bus, usage, workflowHostOptions{Home: f.opts.Home, APIOrigin: f.opts.APIOrigin, Git: gitservice.NewStore(f.store), Context: host})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(r.Close)
	params, _ := json.Marshal(map[string]any{"key": "AB-1", "account_id": a.ID})
	wf, e := r.store.Create(f.ctx, f.session.WorkspaceID, "Actual issue context", "", "", workflows.Graph{Nodes: []workflows.Node{{ID: "prepare", Kind: "prepare_context", Params: params}}}, f.owner.ID)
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
		if row.Status == workflows.RunSuccess {
			if len(row.Nodes) != 1 || !strings.Contains(string(row.Nodes[0].Output), "missing token for issue account "+a.ID) || len(row.Nodes[0].Sessions) != 0 || f.manager.LiveCount() != 0 {
				t.Fatal(row)
			}
			break
		}
		if row.Status == workflows.RunError || time.Now().After(end) {
			t.Fatal("actual issue host was not delegated", row)
		}
		time.Sleep(time.Millisecond)
	}
}
