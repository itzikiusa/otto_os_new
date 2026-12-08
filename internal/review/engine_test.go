package review

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"

	"otto/internal/core"
)

func ref[T any](v T) *T { return &v }
func TestSourceRenderDiffMarksOmittedFilesAndReportsPartial(t *testing.T) {
	file := func(path string, binary, large bool, n int) FileDiff {
		f := FileDiff{Path: path, IsBinary: binary, TooLarge: &large, Hunks: []DiffHunk{}}
		if !binary && !large {
			h := DiffHunk{Header: "@@ -0,0 +1 @@"}
			for range n {
				h.Lines = append(h.Lines, DiffLine{Origin: "add", Content: "line 1\n"})
			}
			f.Hunks = append(f.Hunks, h)
		}
		return f
	}
	diff := DiffResponse{Files: []FileDiff{file("a.rs", false, false, 2), file("img.png", true, false, 0), file("huge.rs", false, true, 0), file("b.rs", false, false, 400)}}
	text, partial := RenderDiff(diff, 1000)
	if !partial || !strings.Contains(text, "+line 1") {
		t.Fatal(text, partial)
	}
	for _, p := range []string{"img.png", "huge.rs", "b.rs"} {
		if !strings.Contains(text, "+++ b/"+p) {
			t.Fatal(text, p)
		}
	}
	for _, marker := range []string{"(diff omitted: binary file", "(diff omitted: review size cap reached"} {
		if !strings.Contains(text, marker) {
			t.Fatal(text)
		}
	}
	if !DiffIsPartial(text) || ResolveBlocker(0, nil, text) == nil {
		t.Fatal(text)
	}
	text, partial = RenderDiff(DiffResponse{Files: diff.Files[:1]}, 1000)
	if partial || DiffIsPartial(text) || ResolveBlocker(0, nil, text) != nil {
		t.Fatal(text)
	}
}
func TestSourceResolveBlockerRequiresPRCheckout(t *testing.T) {
	if ResolveBlocker(1, nil, "") == nil || ResolveBlocker(1, &Branches{}, "") == nil || ResolveBlocker(1, &Branches{CheckedOut: true}, "") != nil || ResolveBlocker(0, nil, "") != nil {
		t.Fatal("checkout authority")
	}
}
func TestSourceParseDraftSurvivesInvertedBracketsAndTypedFields(t *testing.T) {
	for _, raw := range []string{"see item ] … [draft]", "plain prose", `[{"body":null}]`, `[{"body":"x","severity":null}]`, `[{"body":"x","line":1.0}]`, `[{"body":"x","body":"y"}]`} {
		if got := ParseDraftComments("r", raw); len(got) != 0 {
			t.Fatal(raw, got)
		}
	}
	got := ParseDraftComments("r", "before\n```json\n[{\"body\":\"x\",\"unknown\":1e999}]\n```\nafter")
	if len(got) != 1 || got[0].Severity != "info" || got[0].Body != "x" {
		t.Fatal(got)
	}
	if got := ParseDraftComments("r", `[[null,null,null,"warn","positional"]]`); len(got) != 1 || got[0].Body != "positional" {
		t.Fatal(got)
	}
}
func TestSourceDecidedCommentsNotRedrafted(t *testing.T) {
	k := Comment{Path: ref("a.rs"), Line: ref(uint32(10)), Body: "Unchecked unwrap"}
	if !SameDraftComment(k, DraftComment{Path: ref("a.rs"), Line: ref(uint32(10)), Body: "unwrap may panic"}) {
		t.Fatal("same anchor")
	}
	for _, d := range []DraftComment{{Path: ref("a.rs"), Line: ref(uint32(11)), Body: "unwrap may panic"}, {Path: ref("b.rs"), Line: ref(uint32(10)), Body: k.Body}} {
		if SameDraftComment(k, d) {
			t.Fatal(d)
		}
	}
	if !SameDraftComment(Comment{Body: "Overall:  add tests"}, DraftComment{Body: "Overall: add tests"}) {
		t.Fatal("whitespace")
	}
}
func TestSourceOnlyAnchorRejectionFallsBack(t *testing.T) {
	for _, c := range []struct {
		k    core.Kind
		msg  string
		want bool
	}{{core.Conflict, "github 422: not in diff", true}, {core.Upstream, "gitlab 400: position invalid", true}, {core.Forbidden, "github 403: token", false}, {core.Upstream, "github 502: gateway", false}} {
		if InlineAnchorRejected(core.Error{Kind: c.k, Detail: c.msg}) != c.want {
			t.Fatal(c)
		}
	}
	if got := GeneralCommentBody(Comment{Path: ref("a.rs"), Line: ref(uint32(3)), Body: "x"}); got != "**`a.rs:3`**\n\nx" {
		t.Fatal(got)
	}
}
func TestSourceOnlyCleanRunsComplete(t *testing.T) {
	ok := []AgentState{{Status: "done", Note: "3 findings"}, {Status: "skipped", Note: "skipped — x"}}
	if !RunComplete(ok, false) || RunComplete(ok, true) || RunComplete([]AgentState{{Status: "error"}}, false) || RunComplete([]AgentState{{Status: "done", Note: "partial — 1 lens still running"}}, false) {
		t.Fatal("completeness")
	}
}
func TestSourceSeverityVocabularyAndOrdering(t *testing.T) {
	for _, s := range []string{"critical", "high", "bug", "blocker"} {
		if !IsBlockingSeverity(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"medium", "low", "info", "warn"} {
		if IsBlockingSeverity(s) {
			t.Fatal(s)
		}
	}
	if !(SeverityRank("critical") < SeverityRank("high") && SeverityRank("high") < SeverityRank("medium") && SeverityRank("medium") < SeverityRank("info")) || SeverityRank("bug") != SeverityRank("high") {
		t.Fatal("rank")
	}
}
func TestSourceDiffPathsBothSidesSkipContent(t *testing.T) {
	diff := "--- a/src/a.rs\n+++ b/src/a.rs\n--- -- content\n--- a/gone.rs\n+++ /dev/null\nrename from old name.rs\nrename to new name.rs\n"
	if got := DiffFilePaths(diff); !reflect.DeepEqual(got, []string{"src/a.rs", "gone.rs", "old name.rs", "new name.rs"}) {
		t.Fatal(got)
	}
}
func TestSourceBudgetsAndConcurrency(t *testing.T) {
	for _, c := range []struct {
		in   *string
		want uint64
	}{{nil, 4}, {ref("2"), 2}, {ref(" 7 "), 7}, {ref("0"), 4}, {ref("lots"), 4}} {
		if ReviewerConcurrency(c.in) != c.want {
			t.Fatal(c)
		}
	}
	for _, c := range []struct {
		n    int
		want uint64
	}{{0, 600}, {4000, 1200}, {20000, 1800}, {100000, 3600}, {400000, 7200}} {
		if ReviewAgentTimeoutSeconds(c.n, nil) != c.want {
			t.Fatal(c)
		}
	}
	if ReviewAgentTimeoutSeconds(0, ref(uint64(math.MaxUint64))) != math.MaxUint64 {
		t.Fatal("u64 duration narrowed")
	}
	if OrchestratorBudgetSeconds(600, 0) != 600 || OrchestratorBudgetSeconds(600, 5) != 1800 || OrchestratorBudgetSeconds(math.MaxUint64, 99) != 18000 {
		t.Fatal("orchestrator saturation")
	}
	cfg := DefaultConfig("codex")
	if len(cfg.Agents) != 2 || cfg.Agents[0].Provider != "codex" || cfg.Summarizer.Provider != "claude" {
		t.Fatal(cfg)
	}
	secs, err := ReviewWaitBudgetSeconds(cfg, 400000)
	if err != nil || secs <= 7200+1800 {
		t.Fatal(secs, err)
	}
}
func TestSourceFallbackDedupRanksAndNeverTruncates(t *testing.T) {
	f := func(path string, line uint32, severity, body string) Finding {
		return Finding{Path: &path, Line: &line, Severity: severity, Body: body}
	}
	raw := DeterministicSummary([][]Finding{{f("a.rs", 13, "warn", "Unchecked unwrap here")}, {f("a.rs", 17, "bug", "Unchecked unwrap here")}})
	var rows []map[string]any
	if err := json.Unmarshal([]byte(raw), &rows); err != nil || len(rows) != 1 || rows[0]["severity"] != "bug" || rows[0]["reasoning"] != "deterministic fallback — reported by 2 agents" || rows[0]["category"] != nil {
		t.Fatal(raw, err)
	}
	lots := []Finding{}
	for i := range 150 {
		path := strings.Repeat("g", i+1)
		lots = append(lots, f(path, uint32(i), "info", path))
	}
	if err := json.Unmarshal([]byte(DeterministicSummary([][]Finding{lots})), &rows); err != nil || len(rows) != 150 {
		t.Fatal(len(rows), err)
	}
}
func TestDiffHeadersWithSingleQuoteDoNotPanic(t *testing.T) {
	got := DiffFilePaths("--- \"\n+++ \"\n")
	if len(got) != 1 || got[0] != "\"" {
		t.Fatal(got)
	}
}
func TestSourceModeAndFanOutAssertions(t *testing.T) {
	cfg := DefaultConfig("claude")
	if m, s := ModeSource(cfg); m != FanOut || s != "default" {
		t.Fatal(m, s)
	}
	cfg.Mode = ref(Orchestrator)
	if m, s := ModeSource(cfg); m != Orchestrator || s != "stored config" {
		t.Fatal(m, s)
	}
	cfg.Mode = ref(FanOut)
	if m, s := ModeSource(cfg); m != FanOut || s != "stored config" {
		t.Fatal(m, s)
	}
	cfg.Agents = []AgentConfig{{Name: "Alpha lens", Provider: "claude", Providers: []string{"claude", "codex"}, Model: "sonnet", Prompt: "Alpha lens instructions"}, {Name: "Beta lens", Provider: "claude", Prompt: "Beta lens instructions"}}
	runs := ExpandAgentRuns(cfg, FanOut, nil, "")
	if len(runs) != 3 {
		t.Fatal(runs)
	}
	for i, name := range []string{"Alpha lens · claude", "Alpha lens · codex", "Beta lens"} {
		if runs[i].DisplayName != name || len(runs[i].Lenses) != 0 || len(runs[i].LensSlugs()) != 0 {
			t.Fatal(runs)
		}
	}
	if runs[0].Lens != "Alpha lens" || runs[1].Lens != "Alpha lens" || runs[0].Model != "sonnet" || runs[2].Model != "" || runs[2].PromptLens != "Beta lens instructions" {
		t.Fatal(runs)
	}
}
