package vaultdocs

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

const promptOKFSkill = "# OKF — Open Knowledge Format authoring\nfrontmatter rules…"

func promptString(s string) *string { return &s }
func requireContains(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if !strings.Contains(text, part) {
			t.Fatalf("missing %q in %s", part, text)
		}
	}
}
func requireAbsent(t *testing.T, text string, parts ...string) {
	t.Helper()
	for _, part := range parts {
		if strings.Contains(text, part) {
			t.Fatalf("unexpected %q", part)
		}
	}
}
func TestSourceMultiWriterPromptConfinesItsDraft(t *testing.T) {
	p := BuildWriterPrompt("document the auth flow", 7, 2, 3, "abc12345", "docs", false, nil, nil)
	requireContains(t, p, "OTTO_TASK: vault_docs_write", "WRITER AGENT 2 of 3", "`_drafts/docs-run-abc12345/agent-2/`", "otto_vault_write", "document the auth flow")
	if !(strings.Contains(p, "vault_id 7") || strings.Contains(p, "vault \n7") || strings.Contains(p, "{7}") || strings.Contains(p, "7")) {
		t.Fatal(p)
	}
	requireAbsent(t, p, "results file", "`docs/`", "OKF")
}
func TestSourceSingleWriterTargetsFinalsAndResults(t *testing.T) {
	p := BuildWriterPrompt("document the auth flow", 7, 1, 1, "abc12345", "docs/auth", true, nil, promptString("/tmp/otto-vaultdocs-r1.json"))
	requireContains(t, p, "FINAL documentation", "`docs/auth/`", "/tmp/otto-vaultdocs-r1.json", `"written"`, "OKF — this vault is OKF-conformant", "okf-authoring", "index.md")
	requireAbsent(t, p, "_drafts/")
}
func TestSourceOKFAndSkillsBlocks(t *testing.T) {
	p := BuildWriterPrompt("x", 1, 1, 2, "run8run8", "", true, promptString(promptOKFSkill), nil)
	requireContains(t, p, "AUTHORING SKILLS", promptOKFSkill)
	c := BuildWriterPrompt("x", 1, 1, 2, "run8run8", "", true, nil, nil)
	requireContains(t, c, "okf-authoring")
	requireAbsent(t, c, promptOKFSkill)
	p = BuildWriterPrompt("x", 1, 1, 2, "run8run8", "", false, promptString("SKILL BODY"), nil)
	requireContains(t, p, "AUTHORING SKILLS", "SKILL BODY")
	requireAbsent(t, p, "OKF — this vault is OKF-conformant")
	n := BuildWriterPrompt("x", 1, 1, 2, "run8run8", "", false, nil, nil)
	requireAbsent(t, n, "AUTHORING SKILLS")
}
func TestSourceSummarizerInlinesDraftBudget(t *testing.T) {
	drafts := []Draft{{"_drafts/docs-run-r/agent-1/a.md", "short draft A"}, {"_drafts/docs-run-r/agent-2/b.md", strings.Repeat("b", DraftInlineCap)}, {"_drafts/docs-run-r/agent-2/c.md", "unreachable"}}
	p := BuildSummarizerPrompt("req", 3, 2, "docs", drafts, true, promptString(promptOKFSkill), "/tmp/r.json")
	requireContains(t, p, "OTTO_TASK: vault_docs_summarize", "### _drafts/docs-run-r/agent-1/a.md", "short draft A", "[truncated]", "### _drafts/docs-run-r/agent-2/c.md", "[not inlined — read via otto_vault_read]", "otto_vault_okf_validate", promptOKFSkill, "/tmp/r.json", "`docs/`", "60000")
	requireAbsent(t, p, "unreachable")
}
func TestSourceRefineFirstAndResume(t *testing.T) {
	long := strings.Repeat("x", RefineInlineCap+10)
	p := BuildRefinePrompt("tighten the intro", 5, "docs/a.md", "hash123", &long, true, nil)
	requireContains(t, p, "OTTO_TASK: vault_docs_refine", "if_hash `hash123`", "TRUNCATED", "AUGMENT, don't rewrite")
	if len(p) >= len(long)+3000 {
		t.Fatal(len(p))
	}
	f := BuildRefinePrompt("more", 5, "docs/a.md", "hash456", nil, true, nil)
	requireContains(t, f, "hash456", "SAME note")
	requireAbsent(t, f, "CURRENT CONTENT")
}
func TestSourceCharCapUnicodeBoundary(t *testing.T) {
	s, truncated := CapChars("héllo wörld", 4)
	if s != "héll" || !truncated {
		t.Fatal(s, truncated)
	}
	s, truncated = CapChars("short", 100)
	if s != "short" || truncated {
		t.Fatal(s, truncated)
	}
	if s, truncated = CapChars("é", 1); s != "é" || truncated {
		t.Fatal(s, truncated)
	}
}
func TestSourceTolerantResults(t *testing.T) {
	for _, v := range []struct {
		raw  string
		want []string
	}{{`{"written": ["a.md", "b/c.md"]}`, []string{"a.md", "b/c.md"}}, {`["a.md"]`, []string{"a.md"}}, {"Done!\n```json\n{\"written\": [\"./x.md\", \"/y.md\", \"\", \"x.md\"]}\n```", []string{"x.md", "y.md"}}} {
		got, ok := ParseResults(v.raw)
		if !ok || !reflect.DeepEqual(got, v.want) {
			t.Fatal(v.raw, got, ok)
		}
	}
	for _, bad := range []string{"no json here", `{"other":1}`, ""} {
		if got, ok := ParseResults(bad); ok {
			t.Fatal(bad, got)
		}
	}
}
func TestSourceWrittenFallbackScopeAndOrder(t *testing.T) {
	before := map[string]struct{}{"docs/old.md": {}}
	after := map[string]struct{}{"docs/old.md": {}, "docs/new-b.md": {}, "docs/new-a.md": {}, "elsewhere/x.md": {}, "_drafts/docs-run-r/agent-1/d.md": {}}
	if got := WrittenFallback(before, after, "docs"); !reflect.DeepEqual(got, []string{"docs/new-a.md", "docs/new-b.md"}) {
		t.Fatal(got)
	}
	if got := WrittenFallback(before, after, ""); !reflect.DeepEqual(got, []string{"docs/new-a.md", "docs/new-b.md", "elsewhere/x.md"}) {
		t.Fatal(got)
	}
}
func TestSourceTargetDirValidation(t *testing.T) {
	for _, v := range []struct{ raw, want string }{{"", ""}, {" /docs/api/ ", "docs/api"}} {
		got, e := NormalizeTargetDir(v.raw)
		if e != nil || got != v.want {
			t.Fatal(got, e)
		}
	}
	for _, v := range []string{"../up", "a/../b", ".trash/x", `a\b`} {
		if _, e := NormalizeTargetDir(v); e == nil {
			t.Fatal(v)
		}
	}
}
func TestSourceReviewRequestValidation(t *testing.T) {
	reviewer := ReviewerRequest{Provider: "claude", Skill: "vault-docs-review"}
	for _, v := range []struct {
		r    ReviewRequest
		part string
	}{{ReviewRequest{MaxIterations: 3}, "reviewers must be 1..=4"}, {ReviewRequest{Reviewers: []ReviewerRequest{reviewer, reviewer, reviewer, reviewer, reviewer}, MaxIterations: 3}, "reviewers must be 1..=4"}, {ReviewRequest{Reviewers: []ReviewerRequest{reviewer}, MaxIterations: 0}, "max_iterations must be 1..=10"}, {ReviewRequest{Reviewers: []ReviewerRequest{reviewer}, MaxIterations: 11}, "max_iterations must be 1..=10"}, {ReviewRequest{Reviewers: []ReviewerRequest{{Provider: "claude", Skill: "unknown-review"}}, MaxIterations: 3}, "unknown reviewer skill 'unknown-review'"}} {
		e := ValidateReviewRequest(v.r)
		if e == nil || !strings.Contains(e.Error(), v.part) {
			t.Fatal(e)
		}
	}
	e := ValidateReviewRequest(ReviewRequest{Reviewers: []ReviewerRequest{{Skill: "unknown-review"}}, MaxIterations: 3})
	if e == nil || !strings.Contains(e.Error(), "vault-docs-review") {
		t.Fatal(e)
	}
}

const promptValidFinding = `[{"severity":"blocking","category":"api","summary":"POST /widgets omits its 422 response body","evidence":[{"repo_path":"src/routes/widgets.rs","line":91},{"doc_path":"widgets/api.md","section":"POST /widgets"}],"missed_item":"ValidationError response schema and example","required_fix":"Document the 422 schema/example and add it to OpenAPI"}]`

func TestSourceReviewFindingsAccepted(t *testing.T) {
	got, e := ParseReviewFindings("[]")
	if e != nil || len(got) != 0 {
		t.Fatal(got, e)
	}
	got, e = ParseReviewFindings(promptValidFinding)
	if e != nil || len(got) != 1 {
		t.Fatal(got, e)
	}
	if got[0].Severity != "blocking" || got[0].Evidence[0].Line == nil || *got[0].Evidence[0].Line != 91 || got[0].Evidence[1].DocPath == nil || *got[0].Evidence[1].DocPath != "widgets/api.md" {
		t.Fatal(got)
	}
}
func TestSourceReviewFindingsRejectMalformedAndUnproven(t *testing.T) {
	for _, bad := range []string{"not json", `{"findings":[]}`, `[{"severity":"blocking"}]`, strings.Replace(promptValidFinding, `"blocking"`, `"urgent"`, 1), strings.Replace(promptValidFinding, `"api"`, `"banana"`, 1), `[{"severity":"major","category":"api","summary":"x","evidence":[],"missed_item":"x","required_fix":"x"}]`, `[{"severity":"major","category":"api","summary":"x","evidence":[{}],"missed_item":"x","required_fix":"x"}]`} {
		if _, e := ParseReviewFindings(bad); e == nil {
			t.Fatal(bad)
		}
	}
}
func TestSourceReviewRoundDecision(t *testing.T) {
	clean := Reviewer{State: "done", Findings: []Finding{}}
	dirty := Reviewer{State: "done", Findings: []Finding{{Severity: "major"}}}
	moving := Reviewer{State: "running"}
	if !AllReviewersClean([]Reviewer{clean, clean}) || AllReviewersClean(nil) || AllReviewersClean([]Reviewer{clean, dirty}) || AllReviewersClean([]Reviewer{clean, moving}) {
		t.Fatal("clean predicate")
	}
	for _, v := range []struct {
		rs     []Reviewer
		i, max uint8
		want   ReviewAction
	}{{[]Reviewer{clean}, 1, 3, ReviewClean}, {[]Reviewer{dirty}, 1, 3, ReviewRevise}, {[]Reviewer{dirty}, 3, 3, ReviewExhausted}, {nil, 1, 3, ReviewError}} {
		if got := NextReviewAction(v.rs, v.i, v.max); got != v.want {
			t.Fatal(got, v.want)
		}
	}
	for _, state := range []string{"pending", "running"} {
		for _, i := range []uint8{1, 3} {
			if got := NextReviewAction([]Reviewer{{State: state}}, i, 3); got != ReviewPending {
				t.Fatal(state, got)
			}
		}
	}
	for _, state := range []string{"error", "cancelled", "interrupted"} {
		for _, i := range []uint8{1, 3} {
			if got := NextReviewAction([]Reviewer{{State: state}}, i, 3); got != ReviewError {
				t.Fatal(state, got)
			}
		}
	}
}
func TestSourceFreshRoundDropsRuntimeState(t *testing.T) {
	r := Reviewer{Index: 2, Provider: "codex", Model: promptString("m"), Skill: "vault-api-review", Focus: promptString("f"), State: "done", SessionID: promptString("old"), Findings: []Finding{{Severity: "major"}}, Error: promptString("old error")}
	got := FreshReviewRound(2, []Reviewer{r})
	if got.Iteration != 2 || got.State != "reviewing" || got.Revision.State != "skipped" || len(got.Reviewers) != 1 {
		t.Fatal(got)
	}
	g := got.Reviewers[0]
	if g.State != "pending" || g.SessionID != nil || len(g.Findings) != 0 || g.Error != nil || g.Provider != "codex" || g.Skill != "vault-api-review" || g.Model == nil || *g.Model != "m" || g.Focus == nil || *g.Focus != "f" {
		t.Fatal(g)
	}
	*r.Model = "mutated"
	if *g.Model != "m" {
		t.Fatal("mutable input aliases new round")
	}
}
func TestSourceReviewPromptContract(t *testing.T) {
	p := BuildReviewerPrompt("Document the widget service", 9, "widgets", 2, "vault-api-review", promptString("Prioritize externally consumed contracts"), "/tmp/staged/skills/vault-api-review/SKILL.md", "/tmp/review-round-2-agent-1.json")
	requireContains(t, p, "OTTO_TASK: vault_docs_review", "round 2", "vault-api-review", "/tmp/staged/skills/vault-api-review/SKILL.md", "Prioritize externally consumed contracts", "real repository path and line", "speculative", "read-only", "missed_item", "required_fix", "coverage|api|data|runtime|evidence|quality", "/tmp/review-round-2-agent-1.json", "Document the widget service")
}
func TestSourceRevisionPromptContract(t *testing.T) {
	line := uint32(8)
	f := Finding{Severity: "major", Category: "api", Summary: "Missing response body", Evidence: []FindingEvidence{{RepoPath: promptString("src/routes.rs"), Line: &line, DocPath: promptString("api/widgets.md"), Section: promptString("POST /widgets")}}, MissedItem: "422 schema", RequiredFix: "Add schema and example"}
	p := BuildRevisionPrompt("Document the widget service", 9, "widgets", 2, []Finding{f}, "/tmp/revision-round-2.json")
	requireContains(t, p, "OTTO_TASK: vault_docs_revise", "Missing response body", "Add schema and example", "coverage.md", "index.md", "otto_vault_okf_validate", `{"written": ["path/to/changed.md", ...]}`, "/tmp/revision-round-2.json")
}
func TestSourceCompletionAndAuthorResults(t *testing.T) {
	requireContains(t, DoneMarkerPrompt("/tmp/done.json"), `"status":"done"`)
	for _, text := range []string{"", "done", "{}", `{"status":"done"}`, `{"status":"done","summary":`} {
		if ValidDoneMarker(text) {
			t.Fatal(text)
		}
	}
	if !ValidDoneMarker(`{"status":"done","summary":"Documented"}`) {
		t.Fatal("valid completion rejected")
	}
	path := filepath.Join(t.TempDir(), "result.json")
	if RequireAuthorResults(path) == nil {
		t.Fatal("missing artifact accepted")
	}
	for _, text := range []string{"", "{}", `{"written":[null]}`, `{"written":[]}`} {
		if e := os.WriteFile(path, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
		if (RequireAuthorResults(path) == nil) != (text == `{"written":[]}`) {
			t.Fatal(text)
		}
	}
}
func TestAdditionalStrictUnicodeAndDoneMarkerShapes(t *testing.T) {
	for _, s := range []string{`{"status":"done","summary":"\ud800"}`, `{"status":"done","summary":1}`, `{"status":"done","summary":" "}`} {
		if ValidDoneMarker(s) {
			t.Fatal(s)
		}
	}
	if _, ok := ParseResults(`{"written":["\ud800"]}`); ok {
		t.Fatal("invalid Unicode accepted")
	}
	if got, ok := ParseResults(`["././a.md",1,"/b.md","a.md"]`); !ok || !reflect.DeepEqual(got, []string{"a.md", "b.md"}) {
		t.Fatal(got, ok)
	}
}

func TestReviewerCatalogCopiesCannotChangePolicy(t *testing.T) {
	oldSkill, oldCategory := vaultReviewerSkills[0], vaultReviewCategories[0]
	defer func() { vaultReviewerSkills[0] = oldSkill; vaultReviewCategories[0] = oldCategory }()
	skills := ReviewerSkills()
	skills[0] = "not-a-reviewer"
	if ValidateReviewRequest(ReviewRequest{Reviewers: []ReviewerRequest{{Skill: "not-a-reviewer"}}, MaxIterations: 3}) == nil {
		t.Fatal("caller mutation changed fixed source reviewer catalog")
	}
	categories := ReviewCategories()
	categories[0] = "alien"
	if _, e := ParseReviewFindings(strings.Replace(promptValidFinding, `"api"`, `"alien"`, 1)); e == nil {
		t.Fatal("caller mutation changed fixed source finding categories")
	}
}

func TestAdditionalPromptInterpolationIsSinglePass(t *testing.T) {
	p := BuildWriterPrompt("{vault_id} <&>", 7, 1, 1, "id", "", false, nil, promptString("/tmp/{user_prompt}.json"))
	requireContains(t, p, "Request:\n{vault_id} <&>\n", "`/tmp/{user_prompt}.json`", `{"written": ["path/to/note.md", ...]}`)
}
func TestAdditionalRevisionJSONRetainsSourceUnicodeAndFieldOrder(t *testing.T) {
	line := uint32(1)
	f := Finding{Severity: "major", Category: "api", Summary: "<&>\u2028", Evidence: []FindingEvidence{{RepoPath: promptString("src/a.rs"), Line: &line}}, MissedItem: "x", RequiredFix: "y"}
	p := BuildRevisionPrompt("r", 1, "", 1, []Finding{f}, "/tmp/r.json")
	requireContains(t, p, "<&>\u2028", `"repo_path": "src/a.rs"`, `"doc_path": null`, `"section": null`)
	requireAbsent(t, p, `\u003c`, `\u003e`, `\u0026`, `\u2028`)
	if strings.Index(p, `"severity":`) >= strings.Index(p, `"category":`) {
		t.Fatal("source struct field order changed")
	}
}
