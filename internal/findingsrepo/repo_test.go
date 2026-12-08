package findingsrepo

import (
	"context"
	"encoding/json"
	"otto/internal/findingmodel"
	"otto/internal/state"
	"path/filepath"
	"strings"
	"testing"
)

func ptr[T any](v T) *T { return &v }
func fixture(t *testing.T) (*state.Store, *Repository) {
	t.Helper()
	s, err := state.Open(context.Background(), filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = s.Close() })
	for _, q := range []string{`INSERT INTO workspaces(id,name,root_path,created_at) VALUES('ws1','private','/owned','now'),('ws2','private2','/owned2','now')`, `INSERT INTO repos(id,workspace_id,name,path,created_at) VALUES('repo1','ws1','private','/owned/repo','now')`, `INSERT INTO pr_reviews(id,repo_id,pr_number,created_at) VALUES('rev1','repo1',7,'now'),('rev2','repo1',7,'now'),('revA','repo1',0,'now'),('revB','repo1',0,'now')`} {
		if _, err = s.Writer.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	return s, New(s)
}
func sample(fp string) NewFinding {
	return NewFinding{ReviewID: "rev1", WorkspaceID: "ws1", RepoID: "repo1", PRNumber: ptr(uint64(7)), Path: ptr("src/db.rs"), Line: ptr(int64(42)), LineEnd: ptr(int64(48)), Severity: "bug", Category: ptr("security"), Title: "SQL injection", Body: "format into a query", Evidence: "format(name)", AgentReasoningSummary: "user input reaches query", SuggestedFix: ptr("parameterize"), ProducedByAgent: ptr("grill"), Reviewer: "grill", Fingerprint: fp, RunID: "run1"}
}
func TestSourceUpsertWorkflowDetectionSeparationAndRegression(t *testing.T) {
	_, r := fixture(t)
	ctx := context.Background()
	f, created, err := r.Upsert(ctx, sample("fp"))
	if err != nil || !created || f.Severity != findingmodel.SeverityHigh || f.Status != findingmodel.StatusOpen || f.LineEnd == nil || *f.LineEnd != 48 {
		t.Fatal(f, created, err)
	}
	if _, err = r.SetStatus(ctx, f.ID, findingmodel.StatusVerified, "alice"); err == nil || !strings.Contains(err.Error(), "illegal finding transition open -> verified") {
		t.Fatal(err)
	}
	for _, to := range []findingmodel.FindingStatus{findingmodel.StatusAccepted, findingmodel.StatusVerified} {
		if f, err = r.SetStatus(ctx, f.ID, to, "alice"); err != nil {
			t.Fatal(err)
		}
	}
	if _, err = r.SetState(ctx, "rev1", "fp", StateResolved, ptr("fix")); err != nil {
		t.Fatal(err)
	}
	nf := sample("fp")
	nf.ReviewID = "rev2"
	nf.Line = ptr(int64(50))
	nf.LineEnd = nil
	again, created, err := r.Upsert(ctx, nf)
	if err != nil || created || again.ID != f.ID || again.Status != findingmodel.StatusVerified || again.Reviewer != "alice" || again.State != "regressed" || !again.Regressed || again.OccurrenceCount != 2 || again.LineEnd != nil || again.Line == nil || *again.Line != 50 {
		t.Fatal(again, created, err)
	}
	rows, err := r.ListForReview(ctx, "rev2")
	if err != nil || len(rows) != 1 || rows[0].State != StateRegressed {
		t.Fatal(rows, err)
	}
	full, err := r.ListFullForReview(ctx, "rev1")
	if err != nil || len(full) != 0 {
		t.Fatal(full, err)
	}
}
func TestSourceLegacyRekeyLocalDedupAndFieldsCoalesce(t *testing.T) {
	_, r := fixture(t)
	ctx := context.Background()
	nf := sample("legacy")
	nf.PRNumber = nil
	nf.ReviewID = "revA"
	a, _, err := r.Upsert(ctx, nf)
	if err != nil {
		t.Fatal(err)
	}
	nf.Fingerprint = "v2"
	nf.ReviewID = "revB"
	nf.Line = ptr(int64(50))
	nf.LineEnd = nil
	b, created, err := r.UpsertTracked(ctx, nf, ptr("legacy"))
	if err != nil || created || a.ID != b.ID || b.Fingerprint != "v2" || b.PRNumber != nil || b.ReviewID != "revB" {
		t.Fatal(b, created, err)
	}
	b, err = r.SetFields(ctx, b.ID, FindingPatch{LinkedCommit: ptr("abc"), LinkedTest: ptr("tests::regression"), RequiresHumanApproval: ptr(true)})
	if err != nil || !b.RequiresHumanApproval || b.Status != findingmodel.StatusOpen {
		t.Fatal(b, err)
	}
	b, err = r.SetFields(ctx, b.ID, FindingPatch{JiraKey: ptr("PROJ-1"), RequiresHumanApproval: ptr(false)})
	if err != nil || b.LinkedCommit == nil || *b.LinkedCommit != "abc" || b.RequiresHumanApproval {
		t.Fatal(b, err)
	}
}
func TestSourceResolveScopedPathBranchAndState(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	for _, pair := range [][2]string{{"revA", "feature/a"}, {"revB", "feature/b"}} {
		if _, err := s.Writer.Exec(`INSERT INTO review_run_context(review_id,source_branch) VALUES(?,?)`, pair[0], pair[1]); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]string{}
	for _, entry := range []struct {
		fp, review string
		path       *string
	}{{"a", "revA", ptr("src/a.rs")}, {"b", "revB", ptr("src/a.rs")}, {"out", "revB", ptr("src/other.rs")}, {"none", "revB", nil}} {
		nf := sample(entry.fp)
		nf.PRNumber = nil
		nf.ReviewID = entry.review
		nf.Path = entry.path
		f, _, err := r.Upsert(ctx, nf)
		if err != nil {
			t.Fatal(err)
		}
		ids[entry.fp] = f.ID
	}
	paths := []string{"src/a.rs"}
	n, err := r.ResolveAbsentScoped(ctx, "ws1", "repo1", 0, nil, "run2", &paths, ptr("feature/b"))
	if err != nil || n != 1 {
		t.Fatal(n, err)
	}
	for key, id := range ids {
		f, err := r.GetFull(ctx, id)
		want := "open"
		if key == "b" {
			want = "resolved"
		}
		if err != nil || f.State != want {
			t.Fatal(key, f, err)
		}
	}
	empty := []string{}
	n, err = r.ResolveAbsentScoped(ctx, "ws1", "repo1", 0, nil, "run3", &empty, nil)
	if err != nil || n != 0 {
		t.Fatal(n, err)
	}
}
func TestSourceEventsTimelineBatchesAndMalformedFallback(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	f, _, err := r.Upsert(ctx, sample("event"))
	if err != nil {
		t.Fatal(err)
	}
	events := NewEvents(s)
	first, err := events.Append(ctx, f.ID, "ws1", "created", "agent:grill", nil, ptr("open"), json.RawMessage(`{"comment_id":"c1"}`))
	if err != nil {
		t.Fatal(err)
	}
	second, err := events.Append(ctx, f.ID, "ws1", "fix_requested", "u1", ptr("open"), ptr("accepted"), json.RawMessage(`{"session_id":"s1"}`))
	if err != nil {
		t.Fatal(err)
	}
	list, err := events.ListForFinding(ctx, f.ID)
	if err != nil || len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatal(list, err)
	}
	batch, err := events.ListForFindings(ctx, []string{f.ID, "none"})
	if err != nil || len(batch[f.ID]) != 2 || batch["none"] != nil {
		t.Fatal(batch, err)
	}
	if _, err = s.Writer.Exec(`UPDATE finding_events SET detail_json='broken' WHERE id=?`, first.ID); err != nil {
		t.Fatal(err)
	}
	list, err = events.ListForFinding(ctx, f.ID)
	if err != nil || string(list[0].Detail) != "null" {
		t.Fatal(list, err)
	}
}
func TestSourceFingerprintOriginalCases(t *testing.T) {
	a := ComputeFingerprint("repo", 42, ptr("src/main.rs"), ptr("Bug"), " Use of Unsafe Block ")
	b := ComputeFingerprint("repo", 42, ptr("src/main.rs"), ptr("bug"), "use of unsafe block")
	if a != b {
		t.Fatal(a, b)
	}
	if a == ComputeFingerprint("repo", 43, ptr("src/main.rs"), ptr("bug"), "use of unsafe block") {
		t.Fatal("PR scope collapsed")
	}
	if FindingAnchor(ptr("    let q = format!(\"{}\", name);"), "t", "b") != FindingAnchor(ptr("let q = format!( \"{}\" , name )"), "other", "x") {
		t.Fatal("line unstable")
	}
	if got := FindingAnchor(ptr(" }"), "SQL Injection!", "b"); got != "title:sql injection" {
		t.Fatal(got)
	}
	if ComputeFindingFingerprint("r", 0, ptr("./a.rs"), nil, "k") != ComputeFindingFingerprint("r", 0, ptr("a.rs"), nil, "k") {
		t.Fatal("path unstable")
	}
	if ComputeFindingFingerprint("r", 0, ptr("a.rs"), nil, "body:x") == ComputeFingerprint("r", 0, ptr("a.rs"), nil, "x") {
		t.Fatal("v2 collision")
	}
}

func TestSourceFallbackDefaultsSignedCastsAndStateClear(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	nf := sample("defaults")
	nf.PRNumber = ptr(^uint64(0))
	nf.Line = ptr(int64(-1))
	f, _, err := r.Upsert(ctx, nf)
	if err != nil || f.PRNumber != nil || f.Line == nil || *f.Line != ^uint32(0) {
		t.Fatal(f, err)
	}
	if _, err = s.Writer.Exec(`UPDATE review_findings SET severity='bug',status='old-status',state='old-state' WHERE id=?`, f.ID); err != nil {
		t.Fatal(err)
	}
	f, err = r.GetFull(ctx, f.ID)
	if err != nil || f.Severity != findingmodel.SeverityHigh || f.Status != findingmodel.StatusOpen || f.State != "old-state" || f.Regressed {
		t.Fatal(f, err)
	}
	narrow, err := r.Get(ctx, f.ID)
	if err != nil || narrow.Severity != "bug" || narrow.State != StateOpen {
		t.Fatal(narrow, err)
	}
	if _, err = r.SetState(ctx, "rev1", "defaults", StateFixing, ptr("session")); err != nil {
		t.Fatal(err)
	}
	narrow, err = r.SetState(ctx, "rev1", "defaults", StateOpen, nil)
	if err != nil || narrow.FixSessionID != nil {
		t.Fatal(narrow, err)
	}
	f, err = r.SetStatus(ctx, f.ID, findingmodel.StatusOpen, "new-reviewer")
	if err != nil || f.Reviewer != "new-reviewer" {
		t.Fatal(f, err)
	}
	if _, err = r.GetFull(ctx, "missing"); err == nil || err.Error() != "not found: get full finding" {
		t.Fatal(err)
	}
}
func TestSourceAuditBatchBoundaryAndExactPreferredOverLegacy(t *testing.T) {
	s, r := fixture(t)
	ctx := context.Background()
	legacy, _, err := r.Upsert(ctx, sample("old"))
	if err != nil {
		t.Fatal(err)
	}
	exact, _, err := r.Upsert(ctx, sample("new"))
	if err != nil {
		t.Fatal(err)
	}
	matched, created, err := r.UpsertTracked(ctx, sample("new"), ptr("old"))
	if err != nil || created || matched.ID != exact.ID || matched.ID == legacy.ID {
		t.Fatal(matched, created, err)
	}
	events := NewEvents(s)
	if _, err = events.Append(ctx, exact.ID, "ws1", "created", "u", nil, nil, json.RawMessage(`{"z":2,"a":1}`)); err != nil {
		t.Fatal(err)
	}
	ids := make([]string, 501)
	for i := range ids {
		ids[i] = "missing"
	}
	ids[0] = exact.ID
	ids[500] = exact.ID
	by, err := events.ListForFindings(ctx, ids)
	if err != nil || len(by[exact.ID]) != 2 {
		t.Fatal(by, err)
	}
	empty, err := events.ListForFindings(ctx, nil)
	if err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
}

func TestConcurrentReDetectionUsesOwnedWriterAndDoesNotDuplicate(t *testing.T) {
	_, r := fixture(t)
	ctx := context.Background()
	const count = 8
	done := make(chan error, count)
	for i := 0; i < count; i++ {
		go func() { _, _, err := r.Upsert(ctx, sample("same-stable-fingerprint")); done <- err }()
	}
	for i := 0; i < count; i++ {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	list, err := r.ListFullForReview(ctx, "rev1")
	if err != nil || len(list) != 1 || list[0].OccurrenceCount != count {
		t.Fatal(list, err)
	}
}

func TestSourceFingerprintCapAndStateRoundTrips(t *testing.T) {
	for _, state := range []FindingState{StateOpen, StateFixing, StateResolved, StateRegressed, StateDeclined} {
		got, ok := ParseState(string(state))
		if !ok || got != state {
			t.Fatal(state)
		}
	}
	if _, ok := ParseState("garbage"); ok {
		t.Fatal("unknown lifecycle accepted")
	}
	fp := ComputeFingerprint("repo", 1, ptr("a.rs"), nil, "issue")
	if fp != ComputeFingerprint("repo", 1, ptr("a.rs"), nil, "issue") || fp == ComputeFingerprint("repo", 1, ptr("b.rs"), nil, "issue") {
		t.Fatal("unstable/path-insensitive fingerprint")
	}
	body := strings.Repeat("é", 512)
	if ComputeFingerprint("r", 0, nil, nil, body+"ignored") != ComputeFingerprint("r", 0, nil, nil, body) {
		t.Fatal("source unicode512 cap changed")
	}
	if got := FindingAnchor(nil, " ", " Body text "); got != "body:body text" {
		t.Fatal(got)
	}
	if got := NormalizeAnchorText("İ ΑΣ Ⅻ ² ᵃ"); got != "i̇ ασ ⅻ ² ᵃ" {
		t.Fatal(got)
	}
}
