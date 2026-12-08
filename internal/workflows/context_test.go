package workflows

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestContextPureSourceSemantics(t *testing.T) {
	t.Parallel()
	if Slug("  HéLLo / WORLD !!! ") != "h-llo-world" || Slug("🔥") == "" || StepBaseName(3, "Review", uintPtr(2), intPtr(1)) != "step3-review-1-iter2" {
		t.Fatal("step names")
	}
	repos := ParseRepoEntries(json.RawMessage(`[null,{}, {"repo":" a ","name":" x ","source":" main ","error":"ignored"}]`))
	if len(repos) != 1 || repos[0].Repo != "a" || repos[0].Kind != "worktree" || repos[0].Error != nil {
		t.Fatalf("%#v", repos)
	}
	md := RenderBrief("A", "desc", "r", json.RawMessage(`{"msg":"same","prompt":"same","goals":["g",1]}`), repos, []ContextStep{{"Review", "agent"}}, true, true)
	if strings.Contains(md, "**Message:**") || !strings.Contains(md, "**Prompt:** same") || !strings.Contains(md, "instructions.md") || !strings.Contains(md, "1. Review (agent)") {
		t.Fatal(md)
	}
	reply := strings.Repeat("reply", 10000)
	out, _ := json.Marshal(map[string]any{"reply": reply, "n": 1})
	md = RenderStepMD("agent", "Step", out, nil, nil)
	if !strings.Contains(md, reply) || strings.Contains(md, `"reply"`) {
		t.Fatal("full reply")
	}
	if IsUtilityKind("self_improve") || !IsUtilityKind("human_approval") {
		t.Fatal("deliverable kinds")
	}
}
func uintPtr(v uint64) *uint64 { return &v }
func intPtr(v int) *int        { return &v }
func TestContextFilesWinningAttemptAndReload(t *testing.T) {
	t.Parallel()
	f := CreateRunContext(t.TempDir(), "r")
	f.WriteInstructionsMD("rules")
	f.WritePromptMD("ask")
	f.SetRepos([]RepoEntry{{Repo: "r", RepoID: strPtr("id"), Kind: "worktree", Name: "w", Base: strPtr("old")}})
	dir := f.Dir()
	data := `[{"repo":"r","repo_id":"id","type":"worktree","name":"w","base":"corrected","source":"declared"}]`
	if err := os.WriteFile(filepath.Join(*dir, "repos.json"), []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	f.MergePublished("id", strPtr("wrong"), strPtr("/new"))
	r := f.Repos()
	if len(r) != 1 || *r[0].Base != "corrected" || *r[0].Worktree != "/new" {
		t.Fatalf("%#v", r)
	}
	f.WriteNamed("step1-agent.md", "agent handoff")
	now := time.Now().Add(-time.Hour)
	f.PersistStep("step1-agent", "agent", "Agent", json.RawMessage(`{"reply":"fallback"}`), nil, nil, &now)
	f.PersistStep("step2-log", "log", "Log", json.RawMessage(`1`), nil, nil, nil)
	if string(f.WriteFinalOutput()) != "agent handoff" {
		t.Fatal("winning handoff/deliverable")
	}
	future := time.Now().Add(time.Hour)
	f.PersistStep("step1-agent", "agent", "Agent", json.RawMessage(`{"reply":"replacement"}`), nil, nil, &future)
	if !strings.Contains(*f.ReadNamed("step1-agent.md"), "replacement") {
		t.Fatal("stale attempt retained")
	}
	if !strings.Contains(f.PreambleFor(3, "Next", nil, nil), "instructions.md") {
		t.Fatal("preamble")
	}
	for _, name := range []string{"step10-z.md", "step2-a.md"} {
		f.WriteNamed(name, "x")
	}
	names := f.ListStepMDs()
	if names[len(names)-1] != "step10-z.md" {
		t.Fatal(names)
	}
	disabled := DisabledRunContext("x")
	if disabled.WriteNamed("x", "x") || disabled.Dir() != nil || disabled.WriteFinalOutput() != nil {
		t.Fatal("disabled")
	}
}
func strPtr(v string) *string { return &v }
func TestContextCapAdoptionErrorsAndRegistryFallback(t *testing.T) {
	t.Parallel()
	f := CreateRunContext(t.TempDir(), "r")
	raw, _ := json.Marshal(map[string]string{"blob": strings.Repeat("界", 2*1024*1024)})
	f.PersistStep("step1-a", "transform", "A", raw, nil, nil, nil)
	capped := f.ReadNamed("step1-a.output.json")
	if capped == nil || len(*capped) > OutputJSONCap+1024 || !strings.Contains(*capped, "truncated") {
		t.Fatal("cap marker")
	}
	f.WriteNamed("step2-adopt.md", "retained")
	f.AdoptStep("step2-adopt", "agent")
	if string(f.WriteFinalOutput()) != "retained" {
		t.Fatal("adopt overwrote")
	}
	errText := "failed"
	f.PersistStep("step3-failed", "agent", "Fail", json.RawMessage(`{}`), nil, &errText, nil)
	if string(f.WriteFinalOutput()) != "retained" {
		t.Fatal("errored became deliverable")
	}
	f.SetRepos([]RepoEntry{{Repo: "r", Kind: "branch", Name: "b"}})
	for _, s := range []string{`[]`, `[`, `[{"repo":null,"type":"x","name":"n"}]`} {
		f.WriteNamed("repos.json", s)
		if got := f.Repos(); len(got) != 1 || got[0].Repo != "r" {
			t.Fatal("transient invalid registry erased entries")
		}
	}
	f.WriteNamed("jira-Z.md", "z")
	f.WriteNamed("jira-A.md", "a")
	if p := f.ReadJiraMD(); p == nil || *p != "a" {
		t.Fatal("ticket order")
	}
	if AllDeclaredErrored(nil) != nil || AllDeclaredErrored([]RepoEntry{{Repo: "good"}, {Repo: "bad", Error: &errText}}) != nil {
		t.Fatal("partial repo resolution")
	}
	if p := AllDeclaredErrored([]RepoEntry{{Repo: "bad", Error: &errText}}); p == nil || *p != "bad: failed" {
		t.Fatal("all errored")
	}
	if got := string(EntryToTarget(RepoEntry{RepoID: strPtr("R"), Worktree: strPtr("/w"), Base: strPtr("main")})); got != `{"repo_id":"R","worktree":"/w","base":"main"}` {
		t.Fatal(got)
	}
}
func TestContextNullOutputDoesNotCreatePayloadSection(t *testing.T) {
	t.Parallel()
	if strings.Contains(RenderStepMD("log", "A", json.RawMessage(" null "), nil, nil), "## Output") {
		t.Fatal("Value null rendered as content")
	}
}
