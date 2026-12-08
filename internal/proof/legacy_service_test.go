package proof

import (
	"context"
	"encoding/json"
	"otto/internal/events"
	"otto/internal/findingmodel"
	"otto/internal/findingsrepo"
	"otto/internal/memory"
	"otto/internal/reporules"
	"strings"
	"testing"
)

func legacyFinding(id string, status findingmodel.FindingStatus, commit, test *string) findingmodel.Finding {
	return findingmodel.Finding{ID: id, Severity: findingmodel.SeverityHigh, Status: status, Title: "SQLi", Body: "body", Evidence: "format!()", AgentReasoningSummary: "tainted", Category: sp("security"), LinkedCommit: commit, LinkedTest: test}
}
func sp(s string) *string { return &s }
func TestSourceLegacySummaryMarkdownAndMemoryLinks(t *testing.T) {
	pack := BuildReviewProofPack("rev", "ws", "t", []findingmodel.Finding{legacyFinding("a", findingmodel.StatusVerified, sp("abc"), sp("t.rs")), legacyFinding("b", findingmodel.StatusOpen, nil, nil), legacyFinding("c", findingmodel.StatusFixed, sp("def"), nil)}, nil, nil)
	s := pack.Summary
	if s.Total != 3 || s.Verified != 1 || s.Fixed != 1 || s.Open != 1 || s.WithCommit != 2 || s.WithTest != 1 {
		t.Fatal(s)
	}
	md := RenderLegacyMarkdown(pack)
	for _, part := range []string{"Proof Pack — review rev", "Fixed by commit: `abc`", "Guarded by test: `t.rs`"} {
		if !strings.Contains(md, part) {
			t.Fatal(md)
		}
	}
	input := ReviewFindingMemory(legacyFinding("a", findingmodel.StatusVerified, sp("abc123"), sp("t.rs")))
	if input.Kind != "finding" || len(input.Refs) != 2 {
		t.Fatal(input)
	}
	commit, test, security := false, false, false
	for _, ref := range input.Refs {
		commit = commit || ref.Kind == "commit" && ref.Ref == "abc123"
		test = test || ref.Kind == "test"
	}
	for _, tag := range input.Tags {
		security = security || tag == "security"
	}
	if !commit || !test || !security {
		t.Fatal(input)
	}
}
func TestLegacyExportActualRepositoriesMemoryAndEvent(t *testing.T) {
	s, store, bus := proofFixture(t)
	ctx := context.Background()
	for _, query := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws','private','/owned','2026-10-01T00:00:00Z')`, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo','ws','private','/owned/repo','2026-10-01T00:00:00Z')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('rev','repo',7,'2026-10-01T00:00:00Z')`} {
		if _, err := store.Writer.ExecContext(ctx, query); err != nil {
			t.Fatal(err)
		}
	}
	repo := findingsrepo.New(store)
	f, _, err := repo.Upsert(ctx, findingsrepo.NewFinding{ReviewID: "rev", WorkspaceID: "ws", RepoID: "repo", Severity: "high", Fingerprint: "private-fingerprint", Title: "SQLi", Body: "private body", Evidence: "format!()", AgentReasoningSummary: "tainted", Category: sp("security")})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = repo.SetFields(ctx, f.ID, findingsrepo.FindingPatch{LinkedCommit: sp("abc123"), LinkedTest: sp("t.rs")}); err != nil {
		t.Fatal(err)
	}
	for _, status := range []findingmodel.FindingStatus{findingmodel.StatusAccepted, findingmodel.StatusVerified} {
		if _, err = repo.SetStatus(ctx, f.ID, status, "alice"); err != nil {
			t.Fatal(err)
		}
		to := string(status)
		if _, err = findingsrepo.NewEvents(store).Append(ctx, f.ID, "ws", "status_changed", "alice", nil, &to, json.RawMessage(`{}`)); err != nil {
			t.Fatal(err)
		}
	}
	rules := reporules.New(store)
	if _, err = rules.Create(ctx, "ws", "alice", reporules.NewRule{Title: "Use parameters", Body: "Bind inputs"}); err != nil {
		t.Fatal(err)
	}
	mem, err := memory.New(store)
	if err != nil {
		t.Fatal(err)
	}
	legacy, err := NewLegacy(LegacyOptions{Store: store, Events: bus, Memory: mem})
	if err != nil {
		t.Fatal(err)
	}
	workspace, err := legacy.WorkspaceForReview(ctx, "rev")
	if err != nil || workspace != "ws" {
		t.Fatal(workspace, err)
	}
	pack, err := legacy.Assemble(ctx, "rev", workspace)
	if err != nil || pack.Summary.Verified != 1 || len(pack.RepoRules) != 1 || len(pack.Findings) != 1 || len(pack.Findings[0].Events) < 2 {
		t.Fatal(pack, err)
	}
	sub := bus.Subscribe()
	defer sub.Close()
	exported, err := legacy.Export(ctx, "rev", workspace, "alice", nil)
	if err != nil || !strings.Contains(exported.Markdown, "abc123") {
		t.Fatal(exported, err)
	}
	event, err := sub.TryRecv()
	typed, ok := event.(events.ProofPackExported)
	if err != nil || !ok || typed.ProofPackID != exported.ID || typed.ReviewID != "rev" {
		t.Fatal(event, err)
	}
	var refs, kind, by string
	if err = store.Reader.QueryRowContext(ctx, `SELECT refs_json,kind,created_by FROM memories WHERE workspace_id='ws'`).Scan(&refs, &kind, &by); err != nil || kind != "finding" || by != "alice" {
		t.Fatal(refs, kind, by, err)
	}
	var decoded []memory.MemoryRef
	if err = json.Unmarshal([]byte(refs), &decoded); err != nil || len(decoded) != 2 {
		t.Fatal(refs, err)
	}
	exports, err := s.Repository().ListReviewExports(ctx, "rev")
	if err != nil || len(exports) != 1 {
		t.Fatal(exports, err)
	}
	if _, err = legacy.Export(ctx, "rev", workspace, "alice", nil); err != nil {
		t.Fatal(err)
	}
	var count int
	if err = store.Reader.QueryRowContext(ctx, `SELECT count(*) FROM memories`).Scan(&count); err != nil || count != 1 {
		t.Fatal("verified replay not deduplicated", count, err)
	}
}
