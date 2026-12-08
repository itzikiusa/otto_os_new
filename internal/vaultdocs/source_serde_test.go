package vaultdocs

import (
	"context"
	"encoding/json"
	"otto/internal/serdejson"
	"strings"
	"testing"
)

func TestSourceSerdeReadOnlyPositionalStructsMaterialize(t *testing.T) {
	var agent Agent
	if e := json.Unmarshal([]byte(`[2,"writer","claude",null,"running",null,null,[]]`), &agent); e != nil || agent.Index != 2 || agent.Provider != "claude" || agent.State != "running" || agent.Drafts == nil {
		t.Fatal(agent, e)
	}
	var summarizer Summarizer
	if e := json.Unmarshal([]byte(`["codex",null,"pending",null,null]`), &summarizer); e != nil || summarizer.Provider != "codex" || summarizer.State != "pending" {
		t.Fatal(summarizer, e)
	}
	var reviewer Reviewer
	if e := json.Unmarshal([]byte(`[1,"codex",null,"vault-api-review",null,"done",null,[],null]`), &reviewer); e != nil || reviewer.Index != 1 || reviewer.Skill != "vault-api-review" || reviewer.Findings == nil {
		t.Fatal(reviewer, e)
	}
	var revision Revision
	if e := json.Unmarshal([]byte(`["done","author",["a.md"],null]`), &revision); e != nil || revision.SessionID == nil || *revision.SessionID != "author" || len(revision.ChangedPaths) != 1 {
		t.Fatal(revision, e)
	}
	var round ReviewRound
	if e := json.Unmarshal([]byte(`[2,"reviewing",[]]`), &round); e != nil || round.Iteration != 2 || round.Revision.State != "skipped" || round.Revision.ChangedPaths == nil {
		t.Fatal(round, e)
	}
	var review Review
	if e := json.Unmarshal([]byte(`["skipped",3,0,null]`), &review); e != nil || review.State != "skipped" || review.Reviewers == nil || review.Rounds == nil {
		t.Fatal(review, e)
	}
	var run Run
	raw := `["r","ws",9,"docs","p","docs","","running",[[0,"w","claude",null,"running",null,null,[]]],["claude",null,"skipped",null,null],["skipped",3,0,null],[],null,"started",null]`
	if e := json.Unmarshal([]byte(raw), &run); e != nil || run.ID != "r" || len(run.Agents) != 1 || run.Agents[0].Provider != "claude" || run.Review.State != "skipped" || run.Review.Rounds == nil {
		t.Fatal(run, e)
	}
}
func TestSourceSerdeReadOnlyUnknownCaseIsIgnoredRecursively(t *testing.T) {
	row := row("r", 9, "docs", "running", "started")
	row.Payload = `{"id":"r","ws_id":"ws","vault_id":9,"prompt":"p","target_dir":"","state":"running","State":"done","agents":[{"index":0,"name":"w","provider":"claude","Provider":"codex","state":"running","State":"done","drafts":[]}],"summarizer":{"provider":"claude","Provider":"codex","state":"skipped"},"review":{"state":"skipped","max_iterations":3,"MAX_ITERATIONS":19,"current_iteration":0,"Rounds":[false]},"written":[],"started_at":"started"}`
	run, e := RowToRun(row)
	if e != nil || run.State != "running" || run.Agents[0].Provider != "claude" || run.Agents[0].State != "running" || run.Summarizer.Provider != "claude" || run.Review.MaxIterations != 3 || len(run.Review.Rounds) != 0 {
		t.Fatal(run, e)
	}
}
func TestSourceSerdeFindingEvidenceExplicitDefaultsAndSequences(t *testing.T) {
	raw := `[["major","api","missing",[["src/api.go",7],[null,null,"docs/api.md","Response"],[]],"body","document it"]]`
	findings, e := DecodeFindings([]byte(raw))
	if e != nil || len(findings) != 1 || len(findings[0].Evidence) != 3 || findings[0].Evidence[0].RepoPath == nil || *findings[0].Evidence[0].RepoPath != "src/api.go" || findings[0].Evidence[0].Line == nil || *findings[0].Evidence[0].Line != 7 || findings[0].Evidence[1].Section == nil || findings[0].Evidence[2].RepoPath != nil {
		t.Fatal(findings, e)
	}
	var evidence FindingEvidence
	if e = json.Unmarshal([]byte(`[]`), &evidence); e != nil || evidence.Line != nil {
		t.Fatal(evidence, e)
	}
	if _, e = DecodeFindings([]byte(`[{"severity":"major","category":"api","summary":"s","evidence":[{"Line":7}],"missed_item":"m","required_fix":"f"}]`)); e == nil || !strings.Contains(e.Error(), "unknown field `Line`") {
		t.Fatal("deny_unknown_fields must remain exact", e)
	}
}
func TestSourceSerdeNonDefaultOptionStillRequiresPositionalSlot(t *testing.T) {
	for _, tc := range []struct {
		raw    string
		target any
		want   string
	}{
		{`[0]`, &Agent{}, "expected struct VaultDocsAgent with 8 elements"},
		{`["p",null,"done"]`, &Summarizer{}, "expected struct VaultDocsSummarizer with 5 elements"},
		{`["skipped",null]`, &Revision{}, "invalid length 3, expected struct VaultDocsRevision with 4 elements"},
		{`["skipped",3,0]`, &Review{}, "expected struct VaultDocsReview with 6 elements"},
	} {
		e := json.Unmarshal([]byte(tc.raw), tc.target)
		if e == nil || !strings.Contains(e.Error(), tc.want) {
			t.Fatal(tc.raw, e, tc.want)
		}
	}
	// Missing map Option members are still None without serde(default).
	var a Agent
	if e := json.Unmarshal([]byte(`{"index":0,"name":"w","provider":"p","state":"done","drafts":[]}`), &a); e != nil || a.Model != nil || a.SessionID != nil || a.Error != nil {
		t.Fatal(a, e)
	}
}
func TestSourceSerdePreservesOriginalRequestAndPlainFindingErrors(t *testing.T) {
	for _, raw := range []string{`{"prompt":"p","agents":[{"provider":false}],"tail":`, `{"prompt":"p","agents":[{"provider":"p","provider":}]}`, `["p",null,[[false]]]`} {
		_, want := serdejson.Parse([]byte(raw), runRequestSchema)
		_, got := DecodeRunRequest([]byte(raw))
		if want == nil || got == nil || got.Error() != want.Error() {
			t.Fatal(raw, got, want)
		}
	}
	raw := []byte(`[{"severity":"major","category":"api","summary":"s","evidence":[{"line":4294967296}],"missed_item":"m","required_fix":"f"}]`)
	_, want := serdejson.ParseField(raw, serdejson.Field{Kind: serdejson.Array, Element: &serdejson.Field{Kind: serdejson.Struct, Schema: &findingSchema}})
	_, got := DecodeFindings(raw)
	if want == nil || got == nil || got.Error() != want.Plain() {
		t.Fatal(got, want)
	}
}
func TestSourceSerdeIgnoredDeepUnknownNeverReachesGoMaterializer(t *testing.T) {
	deep := strings.Repeat("[", 10020) + "0" + strings.Repeat("]", 10020)
	raw := `{"prompt":"p","agents":[{"provider":"claude","future":` + deep + `}]}`
	req, e := DecodeRunRequest([]byte(raw))
	if e != nil || len(req.Agents) != 1 || req.Agents[0].Provider != "claude" {
		t.Fatal("source IgnoredAny depth was rejected by a second JSON decoder", e)
	}
}

func TestSourceSerdeDeepPersistedRunAndRecoveryUseSourceBoundary(t *testing.T) {
	r := testRepository(t)
	ctx := context.Background()
	deep := strings.Repeat("[", 10020) + "0" + strings.Repeat("]", 10020)
	payload := `{"id":"deep-source","ws_id":"ws1","vault_id":1,"prompt":"p","target_dir":"","state":"running","agents":[{"index":0,"name":"writer","provider":"claude","state":"running","drafts":[],"future":` + deep + `}],"summarizer":{"provider":"claude","state":"skipped"},"written":[],"started_at":"t"}`
	row := row("deep-source", 1, "docs", "running", "t")
	row.Payload = payload
	if e := r.Upsert(ctx, row); e != nil {
		t.Fatal(e)
	}
	stored, e := r.Get(ctx, row.ID)
	if e != nil || stored == nil {
		t.Fatal(stored, e)
	}
	run, e := RowToRun(*stored)
	if e != nil || run.ID != "deep-source" || run.Agents[0].Provider != "claude" {
		t.Fatal("source-valid persisted payload was rejected by stdlib pre-scan", run, e)
	}
	recovered, e := r.PersistInterruptedRow(ctx, stored)
	if e != nil || recovered == nil || recovered.State != "interrupted" || recovered.Agents[0].State != "interrupted" {
		t.Fatal("source-valid restart payload treated as malformed", recovered, e)
	}
	durable, e := r.Get(ctx, row.ID)
	if e != nil || durable == nil {
		t.Fatal(durable, e)
	}
	again, e := RowToRun(*durable)
	if e != nil || again.State != "interrupted" || again.FinishedAt == nil || strings.Contains(durable.Payload, "future") {
		t.Fatal("typed source recovery must persist recognized fields and nested interruption", again, e)
	}
}

func TestSourceSerdeAllRequestOptionDefaultsAcceptAbsentSequenceSlots(t *testing.T) {
	req, e := DecodeRunRequest([]byte(`{"prompt":"p","agents":[["claude"]],"summarizer":[],"review":[[["codex"]]]}`))
	if e != nil || req.Summarizer == nil || req.Summarizer.Provider != nil || req.Summarizer.Model != nil || req.Review == nil || req.Review.MaxIterations != 3 || len(req.Review.Reviewers) != 1 || req.Review.Reviewers[0].Skill != "vault-docs-review" || req.Review.Reviewers[0].Model != nil || req.Review.Reviewers[0].Focus != nil {
		t.Fatal(req, e)
	}
}
func TestSourceSerdeFieldsSerializerStripsIgnoredNestedDataBeforeHTTPReencode(t *testing.T) {
	deep := strings.Repeat("[", 10020) + "0" + strings.Repeat("]", 10020)
	raw := []byte(`{"prompt":"p","agents":[{"provider":"claude","Provider":"codex","future":` + deep + `}],"review":{"reviewers":[["claude"]],"MAX_ITERATIONS":19}}`)
	fields, e := serdejson.Parse(raw, runRequestSchema)
	if e != nil {
		t.Fatal(e)
	}
	canonical, e2 := sourceFieldsJSON(fields, runRequestSchema)
	if e2 != nil {
		t.Fatal(e2)
	}
	if strings.Contains(string(canonical), "future") || strings.Contains(string(canonical), "Provider") || strings.Contains(string(canonical), "MAX_ITERATIONS") {
		t.Fatal("ignored fields leaked through normalized HTTP fields")
	}
	req, e2 := DecodeRunRequest(canonical)
	if e2 != nil || req.Agents[0].Provider != "claude" || req.Review.MaxIterations != 3 {
		t.Fatal(req, e2)
	}
}
