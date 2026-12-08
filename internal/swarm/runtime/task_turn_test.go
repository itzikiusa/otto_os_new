//go:build !otto_git_plugin_only

package runtime

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/swarmrepo"
	"path/filepath"
	"strings"
	"testing"
)

func TestTaskTurnStoppedQueueCleansOwnFileAndRegistrationWithoutPreparingWork(t *testing.T) {
	o, _ := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := metaRequest(t, o)
	run, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: r.Workspace.ID, SwarmID: r.SwarmID, AgentID: r.AgentID, Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	_, e = o.Repository.UpdateRun(ctx, run.ID, swarmrepo.RunPatch{Status: valuePointer("stopped")})
	if e != nil {
		t.Fatal(e)
	}
	out := filepath.Join(o.TempDir, "otto-swarm-"+run.ID+".json")
	if e = os.WriteFile(out, []byte("old result"), 0600); e != nil {
		t.Fatal(e)
	}
	if got := h.RunTurn(ctx, run); got != nil {
		t.Fatal(got)
	}
	if _, e = os.Stat(out); !os.IsNotExist(e) {
		t.Fatal("owned output retained", e)
	}
	if h.runCancels.IsLive(run.ID) {
		t.Fatal("registration retained")
	}
	if _, e = os.Stat(filepath.Join(o.DataDir, "swarm", r.SwarmID, r.AgentID)); !os.IsNotExist(e) {
		t.Fatal("stopped turn prepared work", e)
	}
}
func TestTaskTurnUnavailableSelectedAgentSettlesQueuedRun(t *testing.T) {
	o, store := hostFixture(t)
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := metaRequest(t, o)
	run, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: r.Workspace.ID, SwarmID: r.SwarmID, AgentID: r.AgentID, Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = store.Writer.Exec(`UPDATE swarm_agents SET skills_json='{' WHERE id=?`, r.AgentID); e != nil {
		t.Fatal(e)
	}
	if got := h.RunTurn(ctx, run); got != nil {
		t.Fatal(got)
	}
	row, e := o.Repository.GetRun(ctx, run.ID)
	if e != nil || row.Status != "error" || row.FinishedAt == nil || row.Error == nil || !strings.HasPrefix(*row.Error, "agent unavailable: ") {
		t.Fatal(row, e)
	}
	if h.runCancels.IsLive(run.ID) {
		t.Fatal("registration retained")
	}
}
func TestTaskTurnActualClosedManagerPersistsBriefAndNoMisleadingUsage(t *testing.T) {
	o, _ := hostFixture(t)
	o.GitOptions.GitBinary = filepath.Join(o.DataDir, "absent-private-git")
	o.GitOptions.Environment = []string{"PATH=", "HOME=" + o.Home}
	ctx := context.Background()
	h, e := NewHost(ctx, o)
	if e != nil {
		t.Fatal(e)
	}
	defer h.Close()
	r := metaRequest(t, o)
	run, e := o.Repository.CreateRun(ctx, swarmrepo.NewRun{WorkspaceID: r.Workspace.ID, SwarmID: r.SwarmID, AgentID: r.AgentID, Kind: "task", Trigger: "manual"})
	if e != nil {
		t.Fatal(e)
	}
	if _, _, e = o.Manager.ShutdownForRestart(ctx); e != nil {
		t.Fatal(e)
	}
	if got := h.RunTurn(ctx, run); got != nil {
		t.Fatal(got)
	}
	row, e := o.Repository.GetRun(ctx, run.ID)
	if e != nil || row.Status != "error" || row.Error == nil || *row.Error != "create-failed" || row.StartedAt == nil || row.FinishedAt == nil || row.SessionID != nil || row.CostUSD != nil || row.TokensInput != nil || row.TokensOutput != nil || row.Result == nil {
		t.Fatal(row, e)
	}
	var result map[string]string
	if e = json.Unmarshal(*row.Result, &result); e != nil || result["cwd"] == "" || !strings.Contains(result["brief"], "private planner") && !strings.Contains(result["brief"], "planner") {
		t.Fatal(result, e)
	}
	if _, e = os.Stat(filepath.Join(o.TempDir, "otto-swarm-"+run.ID+".json")); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if h.runCancels.IsLive(run.ID) {
		t.Fatal("registration retained")
	}
}
