//go:build otto_review_engine_tests && !otto_git_plugin_only

package review

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/events"
	"otto/internal/orderedjson"
	"otto/internal/proof"
	"otto/internal/sessionmodel"
	"otto/internal/sessionsrepo"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRuntimePersistSummaryUsesRealFindingsAuditAndProof(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	must(t, os.WriteFile(filepath.Join(q.RepoPath, "a.rs"), []byte("let repeated_anchor = unsafe_call();\n"), 0600))
	d := DraftComment{Path: ptr("a.rs"), Line: ptr(uint32(1)), LineEnd: ptr(uint32(0)), Severity: "high", Body: "First\nverified body", Category: ptr("correctness")}
	seen, e := r.persistSummary(ctx, q, mustWorkspace(t, r, q.WorkspaceID), []DraftComment{d})
	must(t, e)
	if len(seen) != 1 {
		t.Fatal(seen)
	}
	findings, e := r.o.Findings.ListForReview(ctx, q.ReviewID)
	must(t, e)
	if len(findings) != 1 || findings[0].Fingerprint != seen[0] {
		t.Fatal(findings)
	}
	full, e := r.o.Findings.GetFull(ctx, findings[0].ID)
	must(t, e)
	if full.LineEnd != nil || full.Title != "First" || full.Evidence != d.Body {
		t.Fatal(full)
	}
	audit, e := r.o.FindingEvents.ListForFinding(ctx, findings[0].ID)
	must(t, e)
	if len(audit) != 1 || audit[0].Kind != "created" {
		t.Fatal(audit)
	}
	prior, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	must(t, e)
	if len(prior.Comments) != 1 {
		t.Fatal(prior)
	}
	_, e = r.o.Reviews.SetCommentState(ctx, prior.Comments[0].ID, CommentApproved, false)
	must(t, e)
	_, e = r.persistSummary(ctx, q, mustWorkspace(t, r, q.WorkspaceID), []DraftComment{d})
	must(t, e)
	after, e := r.o.Reviews.GetReview(ctx, q.ReviewID)
	must(t, e)
	if len(after.Comments) != 1 {
		t.Fatal("decided comment redrafted", after)
	}
	r.assembleProof(ctx, q.ReviewID, q.WorkspaceID)
	// The actual persisted proof service emits its derived counts, not a dummy callback.
	assertStoredReviewProof(t, r, ctx, q.ReviewID)
}
func TestRuntimeSourceConfigPrecedenceAndInvalidDefaults(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	cfg := WorkflowReviewConfig("fixture", []string{"fixture"}, []string{"local"})
	raw, e := orderedjson.Marshal(cfg)
	must(t, e)
	must(t, r.o.Settings.Put(ctx, "pr_review", raw))
	if got := r.LoadConfigForRepo(ctx, q.RepoID); got.Agents[0].Skill != "local" {
		t.Fatal(got)
	}
	binding := RepoBinding{Config: &cfg, PresetID: ptr("missing")}
	binding.Config.Agents[0].Skill = "inline"
	raw, e = orderedjson.Marshal(binding)
	must(t, e)
	must(t, r.o.Settings.Put(ctx, RepoReviewBindingKey(q.RepoID), raw))
	if got := r.LoadConfigForRepo(ctx, q.RepoID); got.Agents[0].Skill != "inline" {
		t.Fatal(got)
	}
	must(t, r.o.Settings.Put(ctx, RepoReviewBindingKey(q.RepoID), json.RawMessage(`{"preset_id":"missing"}`)))
	if got := r.LoadConfigForRepo(ctx, q.RepoID); got.Agents[0].Skill != "local" {
		t.Fatal(got)
	}
	must(t, r.o.Settings.Put(ctx, "pr_review", json.RawMessage(`{"agents":null}`)))
	if got := r.LoadConfig(ctx); len(got.Agents) == 0 {
		t.Fatal("corrupt config did not fall back", got)
	}
}
func TestRuntimeDurableCancelEventInterruptsOnlyItsSummary(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx, cancel, done := r.summaryCancellation(context.Background(), q.ReviewID)
	defer cancel()
	_, e := r.o.Events.Publish(events.ReviewChanged{WorkspaceID: q.WorkspaceID, ReviewID: "unrelated", Status: "cancelled"})
	must(t, e)
	select {
	case <-ctx.Done():
		t.Fatal("foreign review canceled this turn")
	default:
	}
	must(t, r.o.Reviews.SetStatus(context.Background(), q.ReviewID, ReviewCancelled, nil))
	_, e = r.o.Events.Publish(events.ReviewChanged{WorkspaceID: q.WorkspaceID, ReviewID: q.ReviewID, Status: "cancelled"})
	must(t, e)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("source event did not trigger durable one-column cancellation")
	}
	<-done
}
func TestRuntimeReviewerPromptPreservesSourceOnePassAndBranchContext(t *testing.T) {
	branch := branchContext(&Branches{Source: "feature", Dest: "main", CheckedOut: false})
	got := RuntimeReviewerPrompt(branch, 3, 25, "lens {} {branch_ctx}", "guide {}", "jira {}", "/tmp/owned.diff")
	for _, part := range []string{"CODE REVIEW — READ-ONLY", "3 -file diff (25 changed lines)", "lens {} {branch_ctx}", "guide {}jira {}Diff file", branch, "/tmp/owned.diff"} {
		if !strings.Contains(got, part) {
			t.Fatal("missing source prompt segment", part)
		}
	}
	if summaryNote(ptr("source failure"), 1) != "deterministic fallback (summarizer: source failure) — 1 final comment" || summaryBudget(0) != 300*time.Second || summaryBudget(501) != 1800*time.Second {
		t.Fatal("source summary scaling/note")
	}
}

func mustWorkspace(t *testing.T, r *Runtime, id string) workspaces.Workspace {
	t.Helper()
	ws, e := r.o.Workspaces.Get(context.Background(), id)
	must(t, e)
	return ws
}

func TestRuntimeWholeCancelKillsResumableReviewerRatherThanSuspending(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	users, e := r.o.Users.List(ctx)
	must(t, e)
	session, e := sessionsrepo.New(r.o.Reviews.store).Create(ctx, sessionsrepo.NewSession{WorkspaceID: q.WorkspaceID, Kind: sessionmodel.Agent, Provider: "claude", Title: "Stored reviewer", CWD: q.RepoPath, CreatedBy: users[0].ID})
	must(t, e)
	a := stateAgent("reviewer", "running")
	a.SessionID = &session.ID
	must(t, r.o.Reviews.SetAgents(ctx, q.ReviewID, []AgentState{a}))
	must(t, r.Cancel(ctx, q.ReviewID))
	after, e := r.o.Manager.Get(ctx, session.ID)
	must(t, e)
	if after.Status != sessionmodel.Exited {
		t.Fatal("source whole-review cancel kills even resumable sessions", after.Status)
	}
}

func TestRuntimeStoredConfigUsesSourceFromValueLastWins(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	cfg := WorkflowReviewConfig("fixture", []string{"fixture"}, []string{"last-value"})
	agents, e := orderedjson.Marshal(cfg.Agents)
	must(t, e)
	summary, e := orderedjson.Marshal(cfg.Summarizer)
	must(t, e)
	raw := json.RawMessage(`{"agents":[],"agents":` + string(agents) + `,"summarizer":` + string(summary) + `}`)
	must(t, r.o.Settings.Put(ctx, "pr_review", raw))
	got := r.LoadConfig(ctx)
	if len(got.Agents) != 1 || got.Agents[0].Skill != "last-value" {
		t.Fatal("stored Value must collapse duplicate keys before typed from_value", got)
	}
	encoded, e := orderedjson.Marshal(cfg)
	must(t, e)
	must(t, r.o.Settings.Put(ctx, "pr_review_presets", json.RawMessage(`[{"id":"old","id":"new","name":"Same","config":`+string(encoded)+`}]`)))
	presets := r.LoadPresets(ctx)
	if len(presets) != 1 || presets[0].ID != "new" {
		t.Fatal(presets)
	}
	must(t, r.o.Settings.Put(ctx, RepoReviewBindingKey(q.RepoID), json.RawMessage(`{"preset_id":"old","preset_id":"new"}`)))
	binding := r.LoadRepoBinding(ctx, q.RepoID)
	if binding == nil || binding.PresetID == nil || *binding.PresetID != "new" {
		t.Fatal(binding)
	}
}
func TestRuntimeDefaultConfigResolvesSourceGlobalFallback(t *testing.T) {
	r, _, _ := newReviewRuntimeFixture(t)
	ctx := context.Background()
	if got := r.LoadConfig(ctx); got.Agents[0].Provider != "claude" {
		t.Fatalf("source unset global default resolves claude: %q", got.Agents[0].Provider)
	}
	must(t, r.o.Settings.Put(ctx, "default_provider", json.RawMessage(`" codex "`)))
	if got := r.LoadConfig(ctx); got.Agents[0].Provider != "codex" {
		t.Fatal(got.Agents)
	}
}

func assertStoredReviewProof(t *testing.T, r *Runtime, ctx context.Context, id string) {
	t.Helper()
	pack, e := r.o.Proof.Repository().FindByWorkItem(ctx, proof.WorkItemReview, id)
	must(t, e)
	if pack == nil {
		t.Fatal("real review proof was not assembled")
	}
	artifacts, e := r.o.Proof.Repository().ListArtifacts(ctx, pack.ID)
	must(t, e)
	if len(artifacts) != 1 {
		t.Fatal("actual review artifact absent", artifacts)
	}
	artifact := artifacts[0]
	if artifact.Kind != proof.ArtifactReview || artifact.Status != proof.ArtifactFailed || artifact.ContentRef == nil || *artifact.ContentRef != "Review findings: 1 unresolved (1 blocker), 0 resolved, 1 total." {
		t.Fatal(artifact)
	}
	for key, want := range map[string]string{"open": "1", "resolved": "0", "total": "1", "blocker_count": "1"} {
		value, ok := valueField(artifact.Metadata, key)
		if !ok || fmt.Sprint(value) != want {
			t.Fatal("real proof count mismatch", key, value)
		}
	}
}

func TestRuntimeTransitionAnnouncesEvenWhenActualPersistenceFails(t *testing.T) {
	r, q, _ := newReviewRuntimeFixture(t)
	subscription := r.o.Events.Subscribe()
	defer subscription.Close()
	must(t, r.o.Reviews.store.Writer.Close())
	if e := r.transition(context.Background(), q.WorkspaceID, q.ReviewID, ReviewError, ptr("private")); e == nil {
		t.Fatal("closed DB write unexpectedly succeeded")
	}
	event, e := subscription.TryRecv()
	if e != nil {
		t.Fatal("source failed-write transition still announces refresh", e)
	}
	changed, ok := event.(events.ReviewChanged)
	if !ok || changed.ReviewID != q.ReviewID || changed.Status != "error" {
		t.Fatal(event)
	}
}
