package improve

import (
	"context"
	"errors"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func evolveEngine(t *testing.T, p ProposalProducer) (*Engine, *feedbackFixture) {
	t.Helper()
	f := feedbackSetup(t, `{}`)
	s := f.service(t, p)
	e, x := NewEngine(context.Background(), EngineOptions{Feedback: s, Roots: transcript.RootsEnv{Isolated: true}})
	if x != nil {
		t.Fatal(x)
	}
	t.Cleanup(func() { e.Close(context.Background()) })
	return e, f
}
func TestSourceLearningLatestCodexDeltaRetriesFailuresSkipsDuplicates(t *testing.T) {
	t.Parallel()
	var prompts []string
	e, f := evolveEngine(t, proposalFunc(func(_ context.Context, p, _, _ string) (Proposal, error) {
		prompts = append(prompts, p)
		if len(prompts) == 1 {
			return Proposal{}, errors.New("owned provider failed")
		}
		return Proposal{RunSummary: "learned", Edits: []ProposedEdit{}}, nil
	}))
	s := evidenceSession(t, e, f, "codex")
	path := filepath.Join(f.root, "rollout.jsonl")
	line := func(text string) string {
		return digestRecord(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "user_message", "message": text}}) + "\n"
	}
	writeEvidence(t, path, line(strings.Repeat("old context ", 1000))+line("Newest correction: preserve every verified finding"))
	if x := e.sessions.SetTranscriptPath(context.Background(), s.ID, path); x != nil {
		t.Fatal(x)
	}
	for i, want := range []RunStatus{RunFailed, RunDone, RunSkipped} {
		id, x := e.EvolveSession(context.Background(), s.ID)
		if x != nil {
			t.Fatal(x)
		}
		r, x := e.GetRun(context.Background(), id)
		if x != nil || r.Status != want {
			t.Fatalf("attempt %d %+v %v", i, r, x)
		}
	}
	if len(prompts) != 2 || !strings.Contains(prompts[0], "Newest correction") {
		t.Fatal(prompts)
	}
	file, x := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if x != nil {
		t.Fatal(x)
	}
	_, x = file.WriteString(line("Later correction: cite the exact source"))
	file.Close()
	if x != nil {
		t.Fatal(x)
	}
	if _, x = e.EvolveSession(context.Background(), s.ID); x != nil {
		t.Fatal(x)
	}
	if len(prompts) != 3 || !strings.Contains(prompts[2], "Later correction") || strings.Contains(prompts[2], "Newest correction") {
		t.Fatal(prompts)
	}
}
func TestSourceLearningLaggingTrailInvokesOnceAfterSuccessfulCheckpoint(t *testing.T) {
	t.Parallel()
	var prompts []string
	e, f := evolveEngine(t, proposalFunc(func(_ context.Context, p, _, _ string) (Proposal, error) {
		prompts = append(prompts, p)
		return Proposal{RunSummary: "learned"}, nil
	}))
	s := evidenceSession(t, e, f, "claude")
	path := filepath.Join(f.root, "claude.jsonl")
	writeEvidence(t, path, `{"type":"assistant","message":{"role":"assistant","content":"Previous assistant answer has flushed"}}`+"\n")
	if x := e.sessions.SetTranscriptPath(context.Background(), s.ID, path); x != nil {
		t.Fatal(x)
	}
	trailEvidence(t, f, s, "user", "prompt", "Latest user correction has not flushed yet")
	for i := 0; i < 2; i++ {
		if _, x := e.EvolveSession(context.Background(), s.ID); x != nil {
			t.Fatal(x)
		}
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "Latest user correction has not flushed yet") {
		t.Fatal(prompts)
	}
}
func TestSourceEvolveEarlyErrorSettlesRunAndReleasesAdmission(t *testing.T) {
	t.Parallel()
	e, f := evolveEngine(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		t.Fatal("no producer for absent session")
		return Proposal{}, nil
	}))
	r, x := e.repo.createRunForTrigger(context.Background(), f.ws, TriggerLive)
	if x != nil {
		t.Fatal(x)
	}
	if x = e.ExecuteEvolveSession(context.Background(), r.ID, f.ws, "gone"); x == nil {
		t.Fatal("deleted session accepted")
	}
	settled, x := e.GetRun(context.Background(), r.ID)
	if x != nil || settled.Status != RunFailed {
		t.Fatal(settled, x)
	}
	if _, x = e.repo.createRunForTrigger(context.Background(), f.ws, TriggerManual); x != nil {
		t.Fatal(x)
	}
}
func TestEvolveCloseJoinsAdmittedProducerAndRetiresLease(t *testing.T) {
	t.Parallel()
	entered, release, canceled := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var once sync.Once
	e, f := evolveEngine(t, proposalFunc(func(ctx context.Context, _, _, _ string) (Proposal, error) {
		once.Do(func() { close(entered) })
		<-ctx.Done()
		close(canceled)
		<-release
		return Proposal{}, ctx.Err()
	}))
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "note", "owned correction")
	finished := make(chan error, 1)
	go func() { _, x := e.EvolveSession(context.Background(), s.ID); finished <- x }()
	<-entered
	closeDone := make(chan error, 1)
	go func() { closeDone <- e.Close(context.Background()) }()
	<-canceled
	// Close must retain the provider call and lease until that actual call joins.
	select {
	case x := <-closeDone:
		t.Fatal("returned before producer joined", x)
	default:
	}
	close(release)
	if x := <-closeDone; x != nil {
		t.Fatal(x)
	}
	<-finished
	var lease *string
	if x := f.s.Reader.QueryRow(`SELECT lease_token FROM learning_checkpoints WHERE source=?`, "session:"+s.ID).Scan(&lease); x != nil || lease != nil {
		t.Fatal(lease, x)
	}
}
func TestSourceLearningProviderNeutralTrailAndReviewOptInDedup(t *testing.T) {
	t.Parallel()
	var prompts []string
	e, f := evolveEngine(t, proposalFunc(func(_ context.Context, p, _, _ string) (Proposal, error) {
		prompts = append(prompts, p)
		return Proposal{RunSummary: "learned"}, nil
	}))
	s := evidenceSession(t, e, f, "agy")
	trailEvidence(t, f, s, "user", "note", "Correction from Gemini session: keep user work intact")
	for i := 0; i < 2; i++ {
		if _, x := e.EvolveSession(context.Background(), s.ID); x != nil {
			t.Fatal(x)
		}
	}
	if len(prompts) != 1 || !strings.Contains(prompts[0], "Correction from Gemini") {
		t.Fatal(prompts)
	}
	if id, x := e.LearnReviewFeedback(context.Background(), f.ws, "comment-1", "declined", "User declined finding; reason unknown"); x != nil || id != nil {
		t.Fatal(id, x)
	}
	if _, x := f.s.Writer.Exec(`UPDATE workspaces SET settings_json='{"self_improvement":{"enabled":true,"autonomy":"propose"}}' WHERE id=?`, f.ws); x != nil {
		t.Fatal(x)
	}
	if id, x := e.LearnReviewFeedback(context.Background(), f.ws, "comment-1", "declined", "User declined finding; reason unknown"); x != nil || id == nil {
		t.Fatal(id, x)
	}
	if id, x := e.LearnReviewFeedback(context.Background(), f.ws, "comment-1", "declined", "User declined finding; reason unknown"); x != nil || id != nil {
		t.Fatal(id, x)
	}
	if len(prompts) != 2 {
		t.Fatal(prompts)
	}
}
func TestSourceLearningReadsUsedUnallowlistedSkillOnlyQueuesEdit(t *testing.T) {
	t.Parallel()
	var prompts []string
	e, f := evolveEngine(t, proposalFunc(func(_ context.Context, p, _, _ string) (Proposal, error) {
		prompts = append(prompts, p)
		return Proposal{RunSummary: "learned", Edits: []ProposedEdit{{ID: "e", TargetType: Skill, TargetRef: "ui-design", Kind: Modify, Risk: Low, DedupChecked: true, Patch: EditPatch{After: "NEW UI BODY"}}}}, nil
	}))
	skill := filepath.Join(f.lib, "skills", "ui-design", "SKILL.md")
	if x := os.MkdirAll(filepath.Dir(skill), 0700); x != nil {
		t.Fatal(x)
	}
	writeEvidence(t, skill, "---\nname: ui-design\ndescription: Improve responsive forms\n---\nUNIQUE ORIGINAL UI RULE\n")
	s := evidenceSession(t, e, f, "codex")
	path := filepath.Join(f.root, "rollout-ui.jsonl")
	line := func(text string) string {
		return digestRecord(map[string]any{"type": "event_msg", "payload": map[string]any{"type": "user_message", "message": text}}) + "\n"
	}
	writeEvidence(t, path, line("/ui-design correction: preserve keyboard focus"))
	if x := e.sessions.SetTranscriptPath(context.Background(), s.ID, path); x != nil {
		t.Fatal(x)
	}
	id, x := e.EvolveSession(context.Background(), s.ID)
	if x != nil {
		t.Fatal(x)
	}
	edits, x := e.ListEditsByRun(context.Background(), id)
	if x != nil || len(edits) != 1 || edits[0].Status != EditPending {
		t.Fatal(edits, x)
	}
	b, x := os.ReadFile(skill)
	if x != nil || !strings.Contains(string(b), "UNIQUE ORIGINAL UI RULE") || !strings.Contains(prompts[0], "UNIQUE ORIGINAL UI RULE") {
		t.Fatal(string(b), prompts, x)
	}
	file, x := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
	if x != nil {
		t.Fatal(x)
	}
	_, x = file.WriteString(line("Also preserve keyboard focus after closing the picker"))
	file.Close()
	if x != nil {
		t.Fatal(x)
	}
	if _, x = e.EvolveSession(context.Background(), s.ID); x != nil {
		t.Fatal(x)
	}
	if len(prompts) != 2 || !strings.Contains(prompts[1], "UNIQUE ORIGINAL UI RULE") {
		t.Fatal(prompts)
	}
}
