package review

import (
	"context"
	"os"
	"otto/internal/agentrun"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestSourceParseFindingsLenientPerElement(t *testing.T) {
	text := `[{"path":"a.rs","line":3,"severity":"bug","body":"ok"},{"path":"b.rs","line":"42-45","severity":null,"body":"range"},{"path":"c.rs","line":"L7","line_end":"9","severity":2,"body":"str"},"not a finding",{"file":"d.rs","line":{"x":1},"body":["nested"],"title":"t"}]`
	f := ParseFindings(text)
	if len(f) != 4 || f[0].Line == nil || *f[0].Line != 3 || f[0].Severity != "bug" || f[1].Line == nil || *f[1].Line != 42 || f[1].LineEnd == nil || *f[1].LineEnd != 45 || f[1].Severity != "info" || f[2].Line == nil || *f[2].Line != 7 || f[2].LineEnd == nil || *f[2].LineEnd != 9 || f[3].Path == nil || *f[3].Path != "d.rs" || f[3].Line != nil || f[3].Body != "t" {
		t.Fatal(f)
	}
	f, ok := ParseFindingsArray("[]")
	if !ok || len(f) != 0 {
		t.Fatal(f, ok)
	}
}
func TestSourceParseFindingsCompletionAndFences(t *testing.T) {
	for _, s := range []string{"[]", "```json\n[]\n```", `[{"body":"n"}]`} {
		f, ok := ParseFindingsArray(s)
		if !ok || len(f) > 1 {
			t.Fatal(s, f, ok)
		}
	}
	for _, s := range []string{"still reading the diff…", "[not json", "", "see ] then [ nothing"} {
		if _, ok := ParseFindingsArray(s); ok {
			t.Fatal(s)
		}
	}
	f := ParseFindings("ok:\n```json\n[{\"path\":\"a.rs\",\"line\":3,\"severity\":\"bug\",\"body\":\"x\"}]\n```")
	if len(f) != 1 || f[0].Path == nil || *f[0].Path != "a.rs" || f[0].Severity != "bug" {
		t.Fatal(f)
	}
	if ParseFindings(`[{"body":"n"}]`)[0].Severity != "info" || len(ParseFindings("not json")) != 0 || len(ParseFindings("")) != 0 {
		t.Fatal("defaults")
	}
}
func TestSourceParseFindingSkillStyleAndCanonicalKeys(t *testing.T) {
	f := ParseFindings(`[{"file":"libs/a/b.component.ts","line":208,"severity":"major","confidence":"confirmed","category":"correctness","summary":"Add-mode pricing table never refills","failure_scenario":"Open dialog twice; second open is empty."}]`)
	if len(f) != 1 || f[0].Path == nil || *f[0].Path != "libs/a/b.component.ts" || f[0].Line == nil || *f[0].Line != 208 || f[0].Severity != "warn" || !strings.HasPrefix(f[0].Body, "Add-mode pricing table never refills") || !strings.Contains(f[0].Body, "Failure scenario: Open dialog twice") {
		t.Fatal(f)
	}
	f = ParseFindings(`[{"path":"x.rs","file":"y.rs","line":1,"severity":"blocker","body":"real body","summary":"ignored"},{"file":"z.rs","severity":"nit","description":"via description"}]`)
	if len(f) != 2 || f[0].Path == nil || *f[0].Path != "x.rs" || f[0].Severity != "bug" || f[0].Body != "real body" || f[1].Path == nil || *f[1].Path != "z.rs" || f[1].Severity != "info" || f[1].Body != "via description" {
		t.Fatal(f)
	}
}
func TestSourceParseFindingLensAndSanitizer(t *testing.T) {
	f := ParseFindings(`[{"path":"a.rs","severity":"bug","body":"x","lens":"Correctness Review"},{"path":"b.rs","severity":"info","body":"y","lens":"  "},{"path":"c.rs","severity":"info","body":"z"}]`)
	if len(f) != 3 || f[0].Lens == nil || *f[0].Lens != "correctness-review" || f[1].Lens != nil || f[2].Lens != nil {
		t.Fatal(f)
	}
	for _, c := range []struct{ in, out string }{{"Correctness/../review", "correctness-review"}, {"  Go  Code   Review ", "go-code-review"}, {"--grill--", "grill"}, {"***", ""}, {"Ünïcödé", "n-c-d"}} {
		if SanitizeLensSlug(c.in) != c.out {
			t.Fatal(c)
		}
	}
	if len(SanitizeLensSlug(strings.Repeat("a", 80))) > 40 {
		t.Fatal("cap")
	}
}
func TestSourceSessionMetaSkillsPathsAndPrompt(t *testing.T) {
	fan := ReviewSessionMeta("r1", 0, false)
	for k, w := range map[string]any{"read_only": true, "project_settings": false, "source": "review"} {
		v, _ := fan.Get(k)
		if v != w {
			t.Fatal(k, v)
		}
	}
	if _, ok := fan.Get("allow_subagents"); ok {
		t.Fatal(fan)
	}
	orch := ReviewSessionMeta("r1", 1, true)
	if v, _ := orch.Get("allow_subagents"); v != true {
		t.Fatal(orch)
	}
	if !reflect.DeepEqual(ReviewSkillsExtraDirs("claude", ptr("/bundle")), []string{"/bundle"}) {
		t.Fatal("claude bundle")
	}
	for _, p := range []string{"codex", "agy"} {
		if ReviewSkillsExtraDirs(p, ptr("/bundle")) != nil {
			t.Fatal(p)
		}
	}
	if ReviewSkillsExtraDirs("claude", nil) != nil || ReviewSkillsExtraDirs("claude", ptr("")) != nil {
		t.Fatal("empty bundle")
	}
	d := t.TempDir()
	if FindingsPathIn(d, "r", 0) == FindingsPathIn(d, "r", 1) || !strings.HasSuffix(FindingsPathIn(d, "r", 2), "otto-review-r-2.json") {
		t.Fatal("identity")
	}
	out := AugmentPrompt("Review it.", "/tmp/x.json")
	if !strings.Contains(out, "Review it.") || !strings.Contains(out, "/tmp/x.json") || !strings.Contains(strings.ToLower(out), "json array") {
		t.Fatal(out)
	}
}
func TestSourcePerLensFilesAreIsolatedAndMerged(t *testing.T) {
	d := t.TempDir()
	p := func(s string) string { return filepath.Join(d, s+".json") }
	must(t, os.WriteFile(p("security"), []byte(`[{"path":"a.rs","line":3,"severity":"high","body":"late one"},{"path":"b.rs","line":1,"severity":"low","body":"dup"}]`), 0600))
	must(t, os.WriteFile(p("correctness"), []byte(`[{"path":"c.rs","line":9,"severity":"high","body":"merged"}]`), 0600))
	f := ParseFindings(`[{"path":"c.rs","line":9,"severity":"high","body":"merged","lens":"correctness"},{"path":"b.rs","line":1,"severity":"low","body":"dup","lens":"other"}]`)
	missing := MergeLensFiles(&f, []agentrun.LensFile{{Slug: "correctness", Path: p("correctness")}, {Slug: "security", Path: p("security")}, {Slug: "perf", Path: p("perf")}})
	if !reflect.DeepEqual(missing, []string{"perf"}) || len(f) != 3 || f[2].Lens == nil || *f[2].Lens != "security" || f[2].Body != "late one" || !strings.HasPrefix(PartialOrCountNote(3, missing), "partial") || PartialOrCountNote(1, nil) != "1 finding" {
		t.Fatal(f, missing)
	}
	merged := FindingsPathIn(d, "R1", 0)
	mine := []string{LensFindingsPathIn(d, "R1", 0, "correctness"), LensFindingsPathIn(d, "R1", 0, "security")}
	others := []string{merged, LensFindingsPathIn(d, "R1", 1, "correctness"), LensFindingsPathIn(d, "R2", 0, "correctness")}
	for _, p := range append(append([]string{}, mine...), others...) {
		must(t, os.WriteFile(p, []byte("[]"), 0600))
	}
	RemoveLensFindingsFilesIn(d, "R1", 0)
	for _, p := range mine {
		if _, e := os.Stat(p); !os.IsNotExist(e) {
			t.Fatal(p, e)
		}
	}
	for _, p := range others {
		if _, e := os.Stat(p); e != nil {
			t.Fatal(p, e)
		}
	}
	RemoveLensFindingsFilesIn(d, "R1", 0)
}
func TestSourceSiblingCoverageAndStopNotes(t *testing.T) {
	state := func(n, l, p, s string) AgentState { return AgentState{Name: n, Lens: l, Provider: p, Status: s} }
	rows := []AgentState{state("Correctness claude", "Correctness", "claude", "error"), state("Correctness codex", "Correctness", "codex", "done"), state("Perf claude", "Perf", "claude", "done"), state("Perf codex", "Perf", "codex", "running"), state("summary", "", "claude", "done")}
	if got := LensCoveredBy(rows, 0); got == nil || *got != "codex" {
		t.Fatal(got)
	}
	if LensCoveredBy(rows, 2) != nil || LensCoveredBy(rows, 4) != nil || LensCoveredBy(rows, 99) != nil {
		t.Fatal("foreign/invalid coverage")
	}
	if got := LensCoveredBy(rows, 3); got == nil || *got != "claude" {
		t.Fatal(got)
	}
	rows = []AgentState{state("A", "A", "claude", "error"), state("B", "B", "codex", "done")}
	if LensCoveredBy(rows, 0) != nil {
		t.Fatal("foreign lens")
	}
	rows = []AgentState{state("claude · orchestrator (3 lenses)", "", "claude", "error"), state("codex · orchestrator (3 lenses)", "", "codex", "done"), state("Summarizer", "", "claude", "pending")}
	if LensCoveredBy(rows, 0) != nil || LensCoveredBy(rows, 1) != nil {
		t.Fatal("orchestrator retired")
	}
	if ReviewErrorNote(agentrun.Stopped) != "stopped by user" || ReviewErrorNote(agentrun.Stuck) != "stuck — no output for 15m" || StopAction(true) != "suspend" || StopAction(false) != "kill" {
		t.Fatal("source lifecycle notes")
	}
	_ = context.Background()
}
func TestSourceUserRecordScansPastOffset(t *testing.T) {
	p := filepath.Join(t.TempDir(), "s.jsonl")
	old := "{\"type\":\"user\",\"message\":{}}\n"
	must(t, os.WriteFile(p, []byte(old), 0600))
	off := uint64(len(old))
	if UserRecordAfter(p, off) || !UserRecordAfter(p, 0) {
		t.Fatal("old turn")
	}
	s := old + "{\"type\":\"assistant\"}\n"
	must(t, os.WriteFile(p, []byte(s), 0600))
	if UserRecordAfter(p, off) {
		t.Fatal("assistant")
	}
	s += "{\"type\":\"user\",\"message\":{}}\n"
	must(t, os.WriteFile(p, []byte(s), 0600))
	if !UserRecordAfter(p, off) || UserRecordAfter(p, 10000) || UserRecordAfter(p+"missing", 0) {
		t.Fatal("tail")
	}
}
func TestLensSweepPreservesDirectoriesAndUnlinksOnlyMatchingSymlink(t *testing.T) {
	d := t.TempDir()
	directory := LensFindingsPathIn(d, "R1", 0, "directory")
	must(t, os.Mkdir(directory, 0700))
	target := filepath.Join(t.TempDir(), "owned.json")
	must(t, os.WriteFile(target, []byte("[]"), 0600))
	link := LensFindingsPathIn(d, "R1", 0, "linked")
	must(t, os.Symlink(target, link))
	RemoveLensFindingsFilesIn(d, "R1", 0)
	if info, e := os.Stat(directory); e != nil || !info.IsDir() {
		t.Fatal("source remove_file must retain directories", e)
	}
	if _, e := os.Lstat(link); !os.IsNotExist(e) {
		t.Fatal("matching symlink not unlinked", e)
	}
	if _, e := os.Stat(target); e != nil {
		t.Fatal("symlink target touched", e)
	}
}
