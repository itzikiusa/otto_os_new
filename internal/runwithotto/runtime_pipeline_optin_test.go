//go:build runwithotto_runtime && (darwin || linux) && !otto_git_plugin_only

package runwithotto

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"io"
	"os"
	"otto/internal/events"
	"otto/internal/gitservice"
	"otto/internal/identity"
	"otto/internal/proof"
	"otto/internal/review"
	"otto/internal/settings"
	"otto/internal/textutil"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Root-only complete concrete stage engine. Every execution/reviewer/summary/
// draft result is published by the actual owned CLI via its real PTY protocol.
// No stage callback, synthetic proof verdict or installed provider is used.
func TestActualRunPipelineManagedReviewApprovalAndDraft(t *testing.T) {
	script := filepath.Join(t.TempDir(), "owned-run-pipeline")
	draftObject, err := json.Marshal(map[string]string{"title": "Owned generated PR title", "description": "Actual owned pipeline draft"})
	if err != nil {
		t.Fatal(err)
	}
	draftEnvelope, err := json.Marshal(map[string]string{"reply": string(draftObject)})
	if err != nil {
		t.Fatal(err)
	}
	// printf's format is constant: nested JSON backslashes must remain bytes.
	quotedEnvelope := strings.ReplaceAll(string(draftEnvelope), "'", `'"'"'`)
	body := `#!/bin/sh
stty -icanon min 1 time 0
printf 'owned full run pipeline ready\n'
draft=0
while IFS= read -r line; do
 case "$line" in *'You are preparing a pull request'*) draft=1 ;; esac
 case "$line" in
 /*otto-review-*.json)
  printf '[]' > "$line.tmp"
  /bin/mv "$line.tmp" "$line" || exit 21
 ;;
 *'Write the COMPLETE JSON array to the temporary file '*)
  target=${line#*temporary file }
  target=${target%% first,*}
  printf '[]' > "$target"
  /bin/mv "$target" "${target%.tmp}" || exit 22
 ;;
 *'OTTO FINAL REPLY:'*)
  target=${line#*then atomically rename it to }
  target=${target%% as your FINAL*}
  if [ "$draft" = 1 ]; then
   printf 'owned draft target=%s\n' "$target"
   printf '%s' '` + quotedEnvelope + `' > "$target.tmp"
  else
   /bin/mkdir -p .owned-review
   printf 'owned complete pipeline change\n' > app.txt
   /usr/bin/git -c user.name=Private -c user.email=private@example.invalid add app.txt || exit 23
   /usr/bin/git -c user.name=Private -c user.email=private@example.invalid commit -qm 'owned full pipeline change' || exit 24
   printf '{"reply":"Owned complete pipeline committed app.txt."}' > "$target.tmp"
  fi
  /bin/mv "$target.tmp" "$target" || exit 25
  printf 'owned pipeline artifact published\n'
 ;;
 esac
done
`
	if e := os.WriteFile(script, []byte(body), 0700); e != nil {
		t.Fatal(e)
	}
	r, run := completeRunFixture(t, script)
	defer diagnoseOwnedPipelineFailure(t, r, run.ID)
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	root := runGitRepo(t)
	runWrite(t, root, "app.txt", "base\n")
	runGit(t, root, "add", "app.txt")
	runGit(t, root, "commit", "-qm", "owned source base")
	user, e := identity.New(r.o.Service.o.Store).Create(ctx, "pipeline-owner", "owned-unused", "Pipeline owner", true)
	if e != nil {
		t.Fatal(e)
	}
	repo, e := r.o.Service.gitStore.CreateRepo(ctx, gitservice.NewRepo{WorkspaceID: "ws", Name: "pipeline", Path: root})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.o.Service.o.Store.Writer.Exec(`UPDATE workspaces SET root_path=? WHERE id='ws';UPDATE otto_runs SET source_kind='channel',source_ref='owned-thread',context_summary='Owned captured task',goal='Commit the owned change',repo_id=?,provider='fixture',created_by=?,approval_decision=NULL,proof_status=NULL,pr_draft_json=NULL WHERE id=?`, root, repo.ID, user.ID, run.ID); e != nil {
		t.Fatal(e)
	}
	cfg := review.WorkflowReviewConfig("fixture", []string{"fixture"}, []string{"owned"})
	seconds, attempts := uint64(10), uint32(1)
	cfg.TimeoutSeconds = &seconds
	cfg.MaxAttempts = &attempts
	cfg.Summarizer.Provider = "fixture"
	raw, e := json.Marshal(cfg)
	if e != nil {
		t.Fatal(e)
	}
	if e = settings.New(r.o.Service.o.Store).Put(ctx, "pr_review", raw); e != nil {
		t.Fatal(e)
	}
	r.Advance(ctx, run.ID)
	waiting, e := r.o.Service.repo.Get(ctx, run.ID)
	if e != nil || ctx.Err() != nil || waiting.Status != StatusAwaitingApproval || waiting.WorktreePath == nil || waiting.BaseCommit == nil || waiting.ReviewID == nil || waiting.ProofPackID == nil || waiting.ResultSummary == nil || *waiting.ResultSummary != "Owned complete pipeline committed app.txt." {
		t.Fatalf("actual pipeline before approval %+v err=%v ctx=%v", waiting, e, ctx.Err())
	}
	reviewed, e := r.reviews.GetReview(ctx, *waiting.ReviewID)
	if e != nil || reviewed.Status != review.ReviewDone || len(reviewed.Agents) < 2 || reviewed.Agents[0].Status != "done" {
		t.Fatal(reviewed, e)
	}
	artifacts, e := r.o.Service.o.Proof.Repository().ListArtifacts(ctx, *waiting.ProofPackID)
	if e != nil {
		t.Fatal(e)
	}
	hasDiff := false
	for _, a := range artifacts {
		hasDiff = hasDiff || a.Kind == proof.ArtifactDiff
	}
	if !hasDiff {
		t.Fatal("missing actual proof diff", artifacts)
	}
	if got := runGit(t, *waiting.WorktreePath, "log", "-1", "--format=%s"); got != "owned full pipeline change" {
		t.Fatal(got)
	}
	approvalEvents := r.o.Events.Subscribe()
	defer approvalEvents.Close()
	if _, e = r.Approve(ctx, run.ID, ApproveRequest{Decision: "yes"}, user.DisplayName); e != nil {
		t.Fatal(e)
	}
	var final Run
	for {
		final, e = r.o.Service.repo.Get(ctx, run.ID)
		if e != nil {
			t.Fatal(e)
		}
		if final.Status.Terminal() {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("actual draft did not finish", final, ctx.Err())
		case <-time.After(10 * time.Millisecond):
		}
	}
	if final.Status != StatusCompleted || final.ApprovalDecision == nil || *final.ApprovalDecision != "approved" || final.PRDraftJSON == nil {
		t.Fatal(final)
	}
	draft, e := decodeDraft(*final.PRDraftJSON)
	if e != nil || draft.Title != "Owned generated PR title" || draft.Description != "Actual owned pipeline draft" || draft.SourceBranch != *final.Branch || draft.TargetBranch != *final.BaseBranch {
		t.Fatal(draft, e, *final.PRDraftJSON)
	}
	rows, e := r.o.Manager.ListLiveByMeta(ctx, "ws", nil, "run_id", run.ID)
	if e != nil {
		t.Fatal(e)
	}
	execute, drafted := false, false
	for _, row := range rows {
		var meta map[string]any
		if e = json.Unmarshal(row.Meta, &meta); e != nil {
			t.Fatal(e)
		}
		execute = execute || meta["source"] == "run_with_otto"
		drafted = drafted || meta["source"] == "pr-draft"
		if e = r.o.Manager.KillSession(ctx, row.ID); e != nil {
			t.Fatal(e)
		}
	}
	if !execute || !drafted {
		t.Fatal("missing actual executor/draft ownership", execute, drafted)
	}
	timeline, e := r.o.Service.repo.ListEvents(ctx, run.ID)
	if e != nil {
		t.Fatal(e)
	}
	seen := map[Status]bool{}
	// Source approve logs kind=approval with OLD awaiting_approval status, then
	// emits the fresh drafting_pr OttoRunUpdated before starting the draft.
	// Drafting visibility is therefore a real bus update, not stage_enter.
	for !seen[StatusDraftingPR] {
		event, err := approvalEvents.Recv(ctx)
		if err != nil {
			t.Fatal("missing drafting state visibility", err)
		}
		if changed, ok := event.(events.OttoRunUpdated); ok && changed.RunID == run.ID && changed.Status == string(StatusDraftingPR) {
			seen[StatusDraftingPR] = true
		}
	}
	approvalCount := 0
	for _, ev := range timeline {
		if ev.Kind == "approval" {
			approvalCount++
			if ev.Status == nil || *ev.Status != string(StatusAwaitingApproval) || ev.Message != "Run approved" {
				t.Fatal("source approval event changed", ev)
			}
		}
		if ev.Kind == "stage_enter" && ev.Status != nil {
			seen[Status(*ev.Status)] = true
		}
	}
	if approvalCount != 1 {
		t.Fatal("source approval count", approvalCount, timeline)
	}
	for _, stage := range []Status{StatusResolvingSource, StatusBuildingContext, StatusProvisioning, StatusExecuting, StatusProving, StatusReviewing, StatusAwaitingApproval, StatusDraftingPR, StatusCompleted} {
		if !seen[stage] {
			t.Fatal("missing actual stage event", stage, timeline)
		}
	}
}

// Diagnostics read only the actual fixture's owned sessions and constrained
// reply artifact, before t.TempDir teardown. Captured test output retains the
// evidence even when the private working directories are removed.
func diagnoseOwnedPipelineFailure(t *testing.T, r *Runtime, id string) {
	if !t.Failed() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	run, e := r.o.Service.repo.Get(ctx, id)
	if raw, x := json.Marshal(run); x == nil {
		t.Logf("private durable run=%s err=%v", raw, e)
	}
	rows, e := r.o.Manager.ListLiveByMeta(ctx, "ws", nil, "run_id", id)
	if e != nil {
		t.Logf("private session lookup=%v", e)
		return
	}
	for _, row := range rows {
		t.Logf("private owned session id=%s provider=%s metadata=%s", row.ID, row.Provider, row.Meta)
		h := r.o.Manager.LiveHandle(row.ID)
		if h == nil {
			continue
		}
		tail := textutil.StripANSI(string(h.Scrollback(100)))
		if len(tail) > 8192 {
			tail = tail[len(tail)-8192:]
		}
		t.Logf("private retained PTY tail=%q", tail)
		const marker = "owned draft target="
		for _, line := range strings.Split(tail, "\n") {
			at := strings.Index(line, marker)
			if at < 0 {
				continue
			}
			path := strings.TrimSpace(line[at+len(marker):])
			cleaned := filepath.Clean(path)
			parent := filepath.Base(filepath.Dir(cleaned))
			if !filepath.IsAbs(cleaned) || filepath.Base(cleaned) != "reply.json" || !strings.HasPrefix(parent, "otto-turn-") || !strings.HasPrefix(cleaned, filepath.Clean(os.TempDir())+string(filepath.Separator)) {
				continue
			}
			f, e := os.Open(cleaned)
			if e != nil {
				t.Logf("private reply open=%v", e)
				continue
			}
			raw, e := io.ReadAll(io.LimitReader(f, 4097))
			f.Close()
			if len(raw) > 4096 {
				t.Log("private reply exceeds diagnostic cap")
				continue
			}
			var decoded any
			parse := json.Unmarshal(raw, &decoded)
			t.Logf("private reply bytes=%q SHA256=%x read=%v parse=%v", raw, sha256.Sum256(raw), e, parse)
		}
	}
}
