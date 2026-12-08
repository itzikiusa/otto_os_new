package accesshttp

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"otto/internal/access"
	"otto/internal/core"
	"otto/internal/mcp"
	"otto/internal/mcprepo"
	"otto/internal/sessionmcp"
	"otto/internal/workspaces"
)

func TestSourceFailedMCPRetirementPreservesPolicyAndReleasesActivationGate(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	ws, e := workspaces.New(f.s).Create(ctx, "Private MCP", t.TempDir(), f.root.ID)
	if e != nil {
		t.Fatal(e)
	}
	server, e := mcprepo.NewLegacy(f.s).Create(ctx, mcp.NewLegacyServer{WorkspaceID: ws.ID, Name: "private-retirement", Command: "never-executed", Args: []string{}, Env: map[string]string{}, Enabled: true, CreatedBy: f.root.ID})
	if e != nil {
		t.Fatal(e)
	}
	repo := access.NewResourceAccessRepo(f.s)
	p, e := repo.GetPolicy(ctx, access.MCPServer, server.ID)
	if e != nil {
		t.Fatal(e)
	}
	p.Mode = access.Legacy
	old, e := repo.PutPolicy(ctx, p, p.Revision, access.AccessActor{RealUserID: f.root.ID})
	if e != nil {
		t.Fatal(e)
	}
	next := old
	next.Mode = access.Enforced
	base := "/api/v1/access/mcp_server/" + server.ID
	input, _ := json.Marshal(map[string]any{"policy": next})
	f.h.o.RetireMCP = func(ctx context.Context, id string, apply bool) error {
		if id != server.ID {
			t.Error(id)
		}
		if !apply {
			return nil
		}
		return core.Error{Kind: core.Conflict, Detail: "launcher is not writable"}
	}
	w := rawCall(f, "POST", base+"/preview", string(input), "root")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var preview AccessPreview
	_ = json.Unmarshal(w.Body.Bytes(), &preview)
	input, _ = json.Marshal(map[string]any{"policy": next, "preview_token": preview.Token})
	w = rawCall(f, "PUT", base, string(input), "root")
	if w.Code != 409 || !strings.Contains(w.Body.String(), "launcher is not writable") {
		t.Fatal(w.Code, w.Body.String())
	}
	actual, e := repo.GetPolicy(ctx, access.MCPServer, server.ID)
	if e != nil || actual.Mode != old.Mode || actual.Revision != old.Revision {
		t.Fatal(actual, e)
	}
	wantPolicy, _ := json.Marshal(old)
	gotPolicy, _ := json.Marshal(actual)
	if string(wantPolicy) != string(gotPolicy) {
		t.Fatal("failed retirement mutated persisted policy", string(gotPolicy))
	}
	bounded, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	lease, e := sessionmcp.ActivationGate().Read(bounded)
	if e != nil {
		t.Fatal("activation writer leaked", e)
	}
	lease.Release()
	f.h.o.RetireMCP = nil
	w = rawCall(f, "POST", base+"/preview", string(input), "root")
	if w.Code != 200 || !strings.Contains(w.Body.String(), "MCP launcher retirement is not configured") {
		t.Fatal("missing real host must report issue", w.Code, w.Body.String())
	}
}
func TestSourceCapabilitiesBatchThousandBoundaryMatchesSingle(t *testing.T) {
	f := setup(t)
	children := make([]string, 1000)
	for i := range children {
		children[i] = "finance"
	}
	input, _ := json.Marshal(map[string]any{"children": children})
	w := f.call("POST", "/capabilities/batch", string(input), "root")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	var rows []json.RawMessage
	if e := json.Unmarshal(w.Body.Bytes(), &rows); e != nil || len(rows) != 1000 {
		t.Fatal(len(rows), e)
	}
	single := f.call("GET", "/capabilities?child=finance", "", "root")
	if single.Code != 200 {
		t.Fatal(single.Code)
	}
	for _, row := range rows {
		if string(row) != strings.TrimSpace(single.Body.String()) {
			t.Fatal("batch decision differs from single")
		}
	}
	if w.Body.Len() > 8*1024*1024 {
		t.Fatal("source response bound", w.Body.Len())
	}
	children = append(children, "extra")
	input, _ = json.Marshal(map[string]any{"children": children})
	w = f.call("POST", "/capabilities/batch", string(input), "root")
	if w.Code != 400 {
		t.Fatal(w.Code, w.Body.String())
	}
}
