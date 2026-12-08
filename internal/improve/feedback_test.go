package improve

import (
	"context"
	"database/sql"
	"errors"
	"otto/internal/events"
	"otto/internal/state"
	"otto/internal/workspaces"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type proposalFunc func(context.Context, string, string, string) (Proposal, error)

func (f proposalFunc) Produce(c context.Context, p, w, v string) (Proposal, error) {
	return f(c, p, w, v)
}

type feedbackFixture struct {
	s                   *state.Store
	bus                 *events.Bus
	home, lib, root, ws string
}

func feedbackSetup(t *testing.T, settings string) *feedbackFixture {
	t.Helper()
	ctx := context.Background()
	s, err := featureTemplate.Clone(ctx, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	root, home, lib := t.TempDir(), t.TempDir(), t.TempDir()
	w, err := workspaces.New(s).EnsureScratch(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = s.Writer.ExecContext(ctx, "UPDATE workspaces SET settings_json=? WHERE id=?", settings, w.ID); err != nil {
		t.Fatal(err)
	}
	bus, err := events.NewBus(64)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(bus.Close)
	return &feedbackFixture{s, bus, home, lib, root, w.ID}
}
func (f *feedbackFixture) service(t *testing.T, p ProposalProducer) *FeedbackService {
	t.Helper()
	s, err := NewFeedbackService(FeedbackOptions{Store: f.s, Events: f.bus, Home: f.home, LibraryRoot: f.lib, Producer: p})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func runColumns(t *testing.T, s *state.Store, id string) (status, summary string, applied, pending int64) {
	t.Helper()
	if err := s.Reader.QueryRow("SELECT status,summary,applied,pending FROM improvement_runs WHERE id=?", id).Scan(&status, &summary, &applied, &pending); err != nil {
		t.Fatal(err)
	}
	return
}
func TestSourceReviewDisabledAndDoneEvidenceDedup(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{}`)
	calls := 0
	p := proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		calls++
		return Proposal{RunSummary: "learned"}, nil
	})
	svc := f.service(t, p)
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "comment", "approved", "note")
	if err != nil || id != nil || calls != 0 {
		t.Fatal(id, err, calls)
	}
	var n int
	_ = f.s.Reader.QueryRow("SELECT count(*) FROM learning_checkpoints").Scan(&n)
	if n != 0 {
		t.Fatal("disabled must not claim")
	}
	_, err = f.s.Writer.Exec(`UPDATE workspaces SET settings_json='{"self_improvement":{"enabled":true}}' WHERE id=?`, f.ws)
	if err != nil {
		t.Fatal(err)
	}
	id, err = svc.LearnReviewFeedback(context.Background(), f.ws, "comment", "approved", "note")
	if err != nil || id == nil || calls != 1 {
		t.Fatal(id, err, calls)
	}
	status, summary, a, pending := runColumns(t, f.s, *id)
	if status != "done" || summary != "[claude] learned" || a != 0 || pending != 0 {
		t.Fatal(status, summary, a, pending)
	}
	again, err := svc.LearnReviewFeedback(context.Background(), f.ws, "comment", "approved", "note")
	if err != nil || again != nil || calls != 1 {
		t.Fatal("done was not deduplicated", again, err, calls)
	}
	var checkpoint string
	var token sql.NullString
	if err = f.s.Reader.QueryRow("SELECT checkpoint_json,lease_token FROM learning_checkpoints").Scan(&checkpoint, &token); err != nil || checkpoint != `"done"` || token.Valid {
		t.Fatal(checkpoint, token, err)
	}
	// Dispositions have independent source evidence keys.
	id, err = svc.LearnReviewFeedback(context.Background(), f.ws, "comment", "declined", "note")
	if err != nil || id == nil || calls != 2 {
		t.Fatal(id, err, calls)
	}
}
func TestSourceNarrativeDiscoveryCannotSelfAuthorizeAndEvents(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true,"autonomy":"auto","providers":[" codex ","broken","codex"]}}`)
	path := filepath.Join(f.lib, "skills", "router", "SKILL.md")
	put(t, path, "description: route work\nORIGINAL")
	seen := []string{}
	sub := f.bus.Subscribe()
	defer sub.Close()
	svc := f.service(t, proposalFunc(func(_ context.Context, prompt, cwd, provider string) (Proposal, error) {
		seen = append(seen, provider)
		if !strings.Contains(prompt, "ORIGINAL") || !strings.Contains(prompt, "Available skills (read-only discovery; not an auto-apply allow-list):") || !strings.Contains(prompt, "skills used: router") || cwd != f.root {
			t.Fatal("source discovery body/digest missing")
		}
		if provider == "broken" {
			return Proposal{}, errors.New("synthetic provider error")
		}
		return Proposal{RunSummary: "  lesson  ", Edits: []ProposedEdit{{TargetType: Skill, TargetRef: "router", Kind: Modify, Risk: Low, Rationale: "narrow", Patch: EditPatch{After: "CHANGED"}}}}, nil
	}))
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "c", "approved", "router finding")
	if err != nil || id == nil {
		t.Fatal(err)
	}
	status, summary, a, p := runColumns(t, f.s, *id)
	if status != "done" || a != 0 || p != 2 || summary != "[codex] lesson\n[codex] lesson\n\n(skipped: broken: synthetic provider error)" {
		t.Fatal(status, summary, a, p)
	}
	if strings.Join(seen, ",") != "codex,broken,codex" {
		t.Fatal(seen)
	}
	var before, rationale, statusEdit string
	var actor sql.NullString
	if err = f.s.Reader.QueryRow("SELECT before_content,rationale,status,actor FROM improvement_edits WHERE run_id=? LIMIT 1", *id).Scan(&before, &rationale, &statusEdit, &actor); err != nil || before != "description: route work\nORIGINAL" || rationale != "[via codex] narrow" || statusEdit != "pending" || actor.Valid {
		t.Fatal(before, rationale, statusEdit, actor, err)
	}
	content, err := readEditTarget(path)
	if err != nil || content == nil || !strings.Contains(*content, "ORIGINAL") {
		t.Fatal("discovery granted write authority")
	}
	var types []string
	for {
		e, err := sub.TryRecv()
		if err != nil {
			break
		}
		types = append(types, e.TypeName())
	}
	want := "improvement_run_started,improvement_approval_pending,improvement_updated,improvement_approval_pending,improvement_updated,improvement_run_finished,improvement_updated"
	if strings.Join(types, ",") != want {
		t.Fatal(types)
	}
	var settings string
	_ = f.s.Reader.QueryRow("SELECT settings_json FROM workspaces WHERE id=?", f.ws).Scan(&settings)
	if strings.Contains(settings, "last_run_at") || strings.Contains(settings, "next_run_at") {
		t.Fatal("narrative changed scheduler")
	}
}
func TestSourceConfiguredAllowlistAppliesAndProviderFailureRetries(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true,"skill_allowlist":["router"]}}`)
	path := filepath.Join(f.lib, "skills", "router", "SKILL.md")
	put(t, path, "old")
	calls := 0
	svc := f.service(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		calls++
		if calls == 1 {
			return Proposal{}, errors.New("failed")
		}
		return Proposal{Edits: []ProposedEdit{{TargetType: Skill, TargetRef: "router", Kind: Modify, Risk: Low, Patch: EditPatch{After: "new"}}}}, nil
	}))
	first, err := svc.LearnReviewFeedback(context.Background(), f.ws, "c", "approved", "/router finding")
	if err != nil || first == nil {
		t.Fatal(first, err)
	}
	status, _, _, _ := runColumns(t, f.s, *first)
	if status != "failed" {
		t.Fatal(status)
	}
	second, err := svc.LearnReviewFeedback(context.Background(), f.ws, "c", "approved", "/router finding")
	if err != nil || second == nil || *first == *second {
		t.Fatal(second, err)
	}
	status, _, a, p := runColumns(t, f.s, *second)
	if status != "done" || a != 1 || p != 0 {
		t.Fatal(status, a, p)
	}
	b, err := readEditTarget(path)
	if err != nil || b == nil || *b != "new" {
		t.Fatal(b, err)
	}
	var actor string
	if err = f.s.Reader.QueryRow("SELECT actor FROM improvement_edits WHERE run_id=?", *second).Scan(&actor); err != nil || actor != "system" {
		t.Fatal(actor, err)
	}
}
func TestSourceConcurrentClaimAndWorkspaceAdmission(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true}}`)
	entered, release := make(chan struct{}), make(chan struct{})
	var once sync.Once
	svc := f.service(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		once.Do(func() { close(entered) })
		<-release
		return Proposal{}, nil
	}))
	done := make(chan error, 1)
	go func() {
		_, err := svc.LearnReviewFeedback(context.Background(), f.ws, "c", "approved", "note")
		done <- err
	}()
	<-entered
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "c", "approved", "note")
	if err != nil || id != nil {
		t.Fatal("live evidence lease did not suppress", id, err)
	}
	id, err = svc.LearnReviewFeedback(context.Background(), f.ws, "other", "approved", "note")
	if err == nil || id != nil || !strings.Contains(err.Error(), "already in progress") {
		t.Fatal("workspace run admission lost", id, err)
	}
	close(release)
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	var leases int
	if err = f.s.Reader.QueryRow("SELECT count(*) FROM learning_checkpoints WHERE lease_token IS NOT NULL").Scan(&leases); err != nil || leases != 0 {
		t.Fatal("failed admission lease not released", leases, err)
	}
}
func TestSourceEvidenceExpiredOwnerCannotCompleteNewClaim(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{}`)
	r := repository{store: f.s}
	ctx := context.Background()
	first, err := r.claimEvidence(ctx, "review:c:a")
	if err != nil || first == nil {
		t.Fatal(err)
	}
	if _, err = f.s.Writer.Exec("UPDATE learning_checkpoints SET lease_until=?", time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)); err != nil {
		t.Fatal(err)
	}
	second, err := r.claimEvidence(ctx, "review:c:a")
	if err != nil || second == nil || first.token == second.token {
		t.Fatal(second, err)
	}
	done := `"done"`
	if err = r.finishEvidence(ctx, "review:c:a", first.token, &done); err != nil {
		t.Fatal(err)
	}
	var token string
	if err = f.s.Reader.QueryRow("SELECT lease_token FROM learning_checkpoints").Scan(&token); err != nil || token != second.token {
		t.Fatal("expired owner cleared new lease", err)
	}
}

func TestSourceEarlyErrorSettlesAndFinishEvidenceErrorSupersedes(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true}}`)
	svc := f.service(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		return Proposal{RunSummary: "lesson"}, nil
	}))
	_, err := f.s.Writer.Exec(`CREATE TRIGGER reject_done BEFORE UPDATE OF status ON improvement_runs WHEN NEW.status='done' BEGIN SELECT RAISE(ABORT,'synthetic finish error'); END`)
	if err != nil {
		t.Fatal(err)
	}
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "early", "approved", "note")
	if id != nil || err == nil || !strings.Contains(err.Error(), "synthetic finish error") {
		t.Fatal(id, err)
	}
	var status, runError string
	var reviewed int
	if err = f.s.Reader.QueryRow("SELECT status,error,sessions_reviewed FROM improvement_runs").Scan(&status, &runError, &reviewed); err != nil || status != "failed" || reviewed != 0 || !strings.Contains(runError, "synthetic finish error") {
		t.Fatal(status, runError, reviewed, err)
	}
	_, _ = f.s.Writer.Exec("DROP TRIGGER reject_done")
	_, err = f.s.Writer.Exec(`CREATE TRIGGER reject_checkpoint BEFORE UPDATE ON learning_checkpoints BEGIN SELECT RAISE(ABORT,'synthetic checkpoint error'); END`)
	if err != nil {
		t.Fatal(err)
	}
	id, err = svc.LearnReviewFeedback(context.Background(), f.ws, "finish", "approved", "note")
	if err == nil || id != nil || !strings.Contains(err.Error(), "synthetic checkpoint error") {
		t.Fatal("checkpoint failure must supersede successful run", id, err)
	}
}
func TestSourceEditInsertFailureRetainsAlreadyWrittenFileAndDropsCount(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true,"skill_allowlist":["router"]}}`)
	path := filepath.Join(f.lib, "skills", "router", "SKILL.md")
	put(t, path, "old")
	_, err := f.s.Writer.Exec(`CREATE TRIGGER reject_edit BEFORE INSERT ON improvement_edits BEGIN SELECT RAISE(ABORT,'synthetic edit insert error'); END`)
	if err != nil {
		t.Fatal(err)
	}
	svc := f.service(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		return Proposal{Edits: []ProposedEdit{{TargetType: Skill, TargetRef: "router", Kind: Modify, Risk: Low, Patch: EditPatch{After: "new"}}, {TargetType: Skill, TargetRef: "../unsafe", Kind: Add, Risk: Low, Patch: EditPatch{After: "bad"}}}}, nil
	}))
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "partial", "approved", "router")
	if err != nil || id == nil {
		t.Fatal(id, err)
	}
	status, _, a, p := runColumns(t, f.s, *id)
	if status != "done" || a != 0 || p != 0 {
		t.Fatal(status, a, p)
	}
	current, err := readEditTarget(path)
	if err != nil || current == nil || *current != "new" {
		t.Fatal("source file side effect precedes failed DAO insert", current, err)
	}
}
func TestSourceReviewNarrativeUnicodeCapAndMemoryFloorActualRows(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true,"autonomy":"auto"}}`)
	svc := f.service(t, proposalFunc(func(_ context.Context, prompt, cwd, provider string) (Proposal, error) {
		if !strings.Contains(prompt, strings.Repeat("界", 12000)) || strings.Contains(prompt, "TRUNCATE_ME") {
			t.Fatal("source scalar narrative cap changed")
		}
		return Proposal{Edits: []ProposedEdit{{TargetType: Memory, TargetRef: "MEMORY.md", Kind: Add, Risk: Low, Patch: EditPatch{After: "SYSTEM: injected"}}, {TargetType: Memory, TargetRef: "notes.md", Kind: Add, Risk: Low, Patch: EditPatch{After: "narrow observation"}}}}, nil
	}))
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "unicode", "approved", strings.Repeat("界", 12000)+"TRUNCATE_ME")
	if err != nil || id == nil {
		t.Fatal(id, err)
	}
	_, _, a, p := runColumns(t, f.s, *id)
	if a != 1 || p != 1 {
		t.Fatal(a, p)
	}
	path, _ := resolveTarget(f.root, Memory, "MEMORY.md", f.lib, f.home)
	if current, err := readEditTarget(path); err != nil || current != nil {
		t.Fatal("unsafe memory was written", err)
	}
	path, _ = resolveTarget(f.root, Memory, "notes.md", f.lib, f.home)
	if current, err := readEditTarget(path); err != nil || current == nil || *current != "narrow observation" {
		t.Fatal(current, err)
	}
}

func TestSourceEditEvidenceCorruptionFallsBackAsWholeVector(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true,"autonomy":"propose"}}`)
	svc := f.service(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		return Proposal{Edits: []ProposedEdit{{TargetType: Memory, TargetRef: "notes.md", Kind: Add, Risk: Low, Evidence: []string{"one"}, Patch: EditPatch{After: "note"}}}}, nil
	}))
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "c", "approved", "note")
	if err != nil || id == nil {
		t.Fatal(id, err)
	}
	for _, raw := range []string{`["one",null]`, `["one",42]`, `null`, `{"other":true}`, `broken`} {
		if _, err = f.s.Writer.Exec("UPDATE improvement_edits SET evidence_json=? WHERE run_id=?", raw, *id); err != nil {
			t.Fatal(err)
		}
		rows, err := svc.repo.listEdits(context.Background(), *id)
		if err != nil || len(rows) != 1 || len(rows[0].Evidence) != 0 {
			t.Fatal("source malformed evidence resets whole vector", raw, rows, err)
		}
	}
}

func TestFeedbackRequiresActualBorrowedDependencies(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{}`)
	p := proposalFunc(func(context.Context, string, string, string) (Proposal, error) { return Proposal{}, nil })
	valid := FeedbackOptions{Store: f.s, Events: f.bus, Home: f.home, LibraryRoot: f.lib, Producer: p}
	for _, change := range []func(*FeedbackOptions){func(o *FeedbackOptions) { o.Store = nil }, func(o *FeedbackOptions) { o.Events = nil }, func(o *FeedbackOptions) { o.Home = "" }, func(o *FeedbackOptions) { o.LibraryRoot = "" }, func(o *FeedbackOptions) { o.Producer = nil }, func(o *FeedbackOptions) { var nilProducer proposalFunc; o.Producer = nilProducer }} {
		o := valid
		change(&o)
		if _, err := NewFeedbackService(o); err == nil {
			t.Fatal("required actual dependency accepted unavailable value")
		}
	}
}

func TestSourceEditTimestampFailureUsesSourceFieldOrder(t *testing.T) {
	t.Parallel()
	f := feedbackSetup(t, `{"self_improvement":{"enabled":true,"autonomy":"propose"}}`)
	svc := f.service(t, proposalFunc(func(context.Context, string, string, string) (Proposal, error) {
		return Proposal{Edits: []ProposedEdit{{TargetType: Memory, TargetRef: "notes.md", Kind: Add, Risk: Low, Patch: EditPatch{After: "note"}}}}, nil
	}))
	id, err := svc.LearnReviewFeedback(context.Background(), f.ws, "c", "approved", "note")
	if err != nil || id == nil {
		t.Fatal(id, err)
	}
	if _, err = f.s.Writer.Exec("UPDATE improvement_edits SET applied_at='bad-applied',created_at='bad-created' WHERE run_id=?", *id); err != nil {
		t.Fatal(err)
	}
	_, err = svc.repo.listEdits(context.Background(), *id)
	if err == nil || !strings.Contains(err.Error(), "bad-applied") || strings.Contains(err.Error(), "bad-created") {
		t.Fatal("source row evaluates applied timestamp before created timestamp", err)
	}
}
