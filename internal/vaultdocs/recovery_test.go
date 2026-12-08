package vaultdocs

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func recoveryRun() Run {
	return Run{ID: "run-12345678", WorkspaceID: "ws1", VaultID: 1, Kind: "docs", State: "running", Prompt: "p", Agents: []Agent{{State: "done"}, {State: "running"}, {State: "pending"}}, Summarizer: Summarizer{State: "pending"}, Review: Review{State: "reviewing", MaxIterations: 3, CurrentIteration: 1, Reviewers: []Reviewer{{State: "running"}}, Rounds: []ReviewRound{{State: "revising", Reviewers: []Reviewer{{State: "running"}}, Revision: Revision{State: "pending"}}}}, StartedAt: "t"}
}
func TestSourceInterruptedSweepNestedStatesAndIdempotence(t *testing.T) {
	v := recoveryRun()
	if !MarkRunInterrupted(&v) || v.State != "interrupted" || v.FinishedAt == nil || v.Error == nil || *v.Error != "interrupted by a daemon restart" {
		t.Fatal(v)
	}
	if v.Agents[0].State != "done" || v.Agents[1].State != "interrupted" || v.Agents[2].State != "interrupted" || v.Summarizer.State != "interrupted" || v.Review.State != "interrupted" || v.Review.Reviewers[0].State != "running" || v.Review.Rounds[0].State != "interrupted" || v.Review.Rounds[0].Reviewers[0].State != "interrupted" || v.Review.Rounds[0].Revision.State != "interrupted" {
		t.Fatal(v)
	}
	before := RunToRow(v).Payload
	if MarkRunInterrupted(&v) || RunToRow(v).Payload != before {
		t.Fatal("second recovery changed terminal run")
	}
	for _, state := range []string{"done", "done_with_findings", "error", "cancelled", "interrupted"} {
		v = recoveryRun()
		v.State = state
		before = RunToRow(v).Payload
		if MarkRunInterrupted(&v) || RunToRow(v).Payload != before {
			t.Fatal(state)
		}
	}
	v = recoveryRun()
	v.Error = strptr("existing")
	v.Summarizer.State = "skipped"
	MarkRunInterrupted(&v)
	if *v.Error != "existing" || v.Summarizer.State != "skipped" {
		t.Fatal(v)
	}
}
func TestSourceInterruptedRecoveryPersistsFlatAndNested(t *testing.T) {
	r := testRepository(t)
	ctx := context.Background()
	row := RunToRow(recoveryRun())
	if e := r.Upsert(ctx, row); e != nil {
		t.Fatal(e)
	}
	v, e := r.PersistInterruptedRow(ctx, &row)
	if e != nil || v == nil || v.State != "interrupted" || v.Review.Rounds[0].Revision.State != "interrupted" {
		t.Fatal(v, e)
	}
	got, e := r.Get(ctx, row.ID)
	if e != nil || got.State != "interrupted" || got.FinishedAt == nil {
		t.Fatal(got, e)
	}
	var decoded Run
	if e = json.Unmarshal([]byte(got.Payload), &decoded); e != nil || decoded.Review.Rounds[0].Revision.State != "interrupted" {
		t.Fatal(decoded, e)
	}
	row.ID = "malformed"
	row.Payload = "{bad"
	row.State = "reviewing"
	row.FinishedAt = nil
	if e = r.Upsert(ctx, row); e != nil {
		t.Fatal(e)
	}
	v, e = r.PersistInterruptedRow(ctx, &row)
	if e != nil || v != nil {
		t.Fatal(v, e)
	}
	got, e = r.Get(ctx, row.ID)
	if e != nil || got.State != "interrupted" || got.Payload != "{bad" || got.FinishedAt != nil {
		t.Fatal(got, e)
	}
}
func TestSourceOrphanDraftsMoveCollisionAndNeverOverwrite(t *testing.T) {
	root := t.TempDir()
	src := filepath.Join(root, "_drafts/docs-run-run-1234")
	if e := os.MkdirAll(filepath.Join(src, "agent-1"), 0700); e != nil {
		t.Fatal(e)
	}
	os.WriteFile(filepath.Join(src, "agent-1/a.md"), []byte("draft"), 0600)
	if !TrashOrphanDrafts(root, "run-12345678") {
		t.Fatal("did not move")
	}
	if b, e := os.ReadFile(filepath.Join(root, ".trash/docs-run-run-1234/agent-1/a.md")); e != nil || string(b) != "draft" {
		t.Fatal(string(b), e)
	}
	if TrashOrphanDrafts(root, "run-12345678") {
		t.Fatal("missing dir moved")
	}
	os.MkdirAll(src, 0700)
	if !TrashOrphanDrafts(root, "run-12345678") {
		t.Fatal("suffix did not move")
	}
	os.MkdirAll(src, 0700)
	if TrashOrphanDrafts(root, "run-12345678") {
		t.Fatal("existing trash overwritten")
	}
	if _, e := os.Stat(src); e != nil {
		t.Fatal("unmoved source lost", e)
	}
}
