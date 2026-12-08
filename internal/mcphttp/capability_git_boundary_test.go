package mcphttp

import (
	"context"
	"encoding/json"
	"strings"
	"sync/atomic"
	"testing"

	"otto/internal/core"
)

type stubCapabilityGitHost struct {
	repos map[string]CapabilityRepo
	calls atomic.Int32
}

func (s *stubCapabilityGitHost) GetRepo(_ context.Context, id string) (CapabilityRepo, error) {
	repo, ok := s.repos[id]
	if !ok {
		return CapabilityRepo{}, core.Error{Kind: core.NotFound, Detail: "repo not found: " + id}
	}
	return repo, nil
}

func (s *stubCapabilityGitHost) ReadCapabilityGit(_ context.Context, _ string, args []string) (string, error) {
	s.calls.Add(1)
	if len(args) > 0 && args[0] == "log" {
		return "abc1234 alice 2026-12-06 feat: boundary", nil
	}
	if len(args) > 0 && args[0] == "status" {
		return " M main.go", nil
	}
	return " main.go | 2 +-", nil
}

func TestMCPProofPackInstalledAndNeutralGitRuntimeBoundary(t *testing.T) {
	t.Parallel()

	// 1. Neutral / absent Git runtime (default when Options.CapabilityGit is omitted)
	// preserves non-repo proof-pack and saved MCP servers while refusing repo_id with typed 409.
	fNeutral := newFixture(t)
	saved := createServer(t, fNeutral)
	if saved.ID == "" {
		t.Fatal("expected saved MCP server under neutral Git runtime")
	}
	bare := fNeutral.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/proof-pack", "")
	if bare.Code != 200 || bare.Body.String() != `{"assembled_by":"otto.get_proof_pack"}` {
		t.Fatalf("bare proof-pack under neutral host=%d %s", bare.Code, bare.Body.String())
	}
	refused := fNeutral.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/proof-pack?repo_id=repo-1", "")
	if refused.Code != 409 || !strings.Contains(refused.Body.String(), "git runtime is not installed") {
		t.Fatalf("expected typed 409 refusal for repo_id under neutral host, got %d %s", refused.Code, refused.Body.String())
	}
	// Verify saved MCP server settings remain intact after neutral refusal.
	list := fNeutral.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/servers", "")
	if list.Code != 200 || !strings.Contains(list.Body.String(), saved.ID) {
		t.Fatalf("saved MCP server lost after neutral refusal: %d %s", list.Code, list.Body.String())
	}

	// 2. Installed CapabilityGitHost resolves workspace repo and runs all three capability reads,
	// while cross-workspace repo_id is rejected with 404 before invoking ReadCapabilityGit.
	fInstalled := newFixture(t)
	stub := &stubCapabilityGitHost{
		repos: map[string]CapabilityRepo{
			"repo-ws":    {ID: "repo-ws", WorkspaceID: "ws", Name: "demo", Path: t.TempDir()},
			"repo-other": {ID: "repo-other", WorkspaceID: "other-ws", Name: "foreign", Path: t.TempDir()},
		},
	}
	fInstalled.handler.options.CapabilityGit = stub

	okRes := fInstalled.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/proof-pack?repo_id=repo-ws&branch=main", "")
	if okRes.Code != 200 {
		t.Fatalf("installed proof-pack=%d %s", okRes.Code, okRes.Body.String())
	}
	var payload struct {
		AssembledBy string `json:"assembled_by"`
		Repo        struct {
			ID, Name, Branch string
			Commits          *string `json:"recent_commits"`
			Status           *string `json:"working_tree_status"`
			Diff             *string `json:"uncommitted_diffstat"`
		} `json:"repo"`
	}
	if err := json.Unmarshal(okRes.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Repo.ID != "repo-ws" || payload.Repo.Branch != "main" || payload.Repo.Commits == nil || payload.Repo.Status == nil || payload.Repo.Diff == nil {
		t.Fatalf("unexpected installed proof-pack payload: %+v", payload)
	}
	if stub.calls.Load() != 3 {
		t.Fatalf("expected 3 capability git reads, got %d", stub.calls.Load())
	}

	foreignRes := fInstalled.request(t, "root", "GET", "/api/v1/workspaces/ws/mcp/proof-pack?repo_id=repo-other", "")
	if foreignRes.Code != 404 {
		t.Fatalf("cross-workspace repo expected 404, got %d %s", foreignRes.Code, foreignRes.Body.String())
	}
	if stub.calls.Load() != 3 {
		t.Fatalf("cross-workspace request unexpectedly invoked ReadCapabilityGit: calls=%d", stub.calls.Load())
	}
}
