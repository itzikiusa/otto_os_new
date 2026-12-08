package workflows

import (
	"encoding/json"
	"otto/internal/agentrun"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestAgentSourceSkillsCWDAndCompletionRules(t *testing.T) {
	names := NodeSkillNames(json.RawMessage(`{"skill":" first ","skills":["second","first",null,""],"lenses":["third","second"],"providers":["ignored"]}`))
	if !reflect.DeepEqual(names, []string{"first", "second", "third"}) {
		t.Fatal(names)
	}
	for _, tc := range []struct{ params, input, want string }{
		{`{"cwd":"~/private"}`, `{"working_directory":"/input"}`, "/captured/private"},
		{`{"cwd":"","working_directory":"/ignored"}`, `{"working_directory":"/input"}`, "/run"},
		{`{"cwd":4,"working_directory":"/ignored"}`, `{"working_directory":"/input"}`, "/input"},
		{`{"cwd":null,"working_directory":"/ignored"}`, `{"working_directory":"/input"}`, "/input"},
		{`{"working_directory":" /kept "}`, `{}`, " /kept "},
		{`{}`, `{}`, "/run"},
	} {
		got := NodeCWD(Node{Params: json.RawMessage(tc.params)}, json.RawMessage(tc.input), "/run", "/captured")
		if got != tc.want {
			t.Fatal(tc, got)
		}
	}
	if strings.Contains(WorkflowStepRules, "Do NOT spawn") || !strings.Contains(WorkflowStepRules, "Write your handoff file LAST") || !strings.Contains(WorkflowStepRules, "You MAY delegate to sub-agents") {
		t.Fatal(WorkflowStepRules)
	}
}
func TestAgentTurnSourceInvocationAndSharedPhaseIdentity(t *testing.T) {
	f := CreateRunContext(t.TempDir(), "run-甲乙丙丁戊己庚")
	spec, e := BuildAgentTurn(AgentTurnInput{WorkflowName: "Actual", RunID: "run-甲乙丙丁戊己庚", Node: Node{ID: "write", Kind: "agent_prompt", Name: "Write", Params: json.RawMessage(`{"prompt":"do work","provider":"codex","model":" model-x "}`)}, Input: json.RawMessage(`{"actual":true}`), RunCWD: "/run", Home: "/captured", DefaultProvider: "claude", Files: f, Step: 2, StuckAfter: 5 * time.Minute})
	if e != nil {
		t.Fatal(e)
	}
	if spec.Request.Title != "WF Actual · Write · run 乙丙丁戊己庚" || spec.Request.Provider != "codex" || spec.Request.CWD != "/run" || spec.Request.StuckAfter != 5*time.Minute {
		t.Fatal(spec.Request)
	}
	var meta map[string]any
	if e = json.Unmarshal(spec.Request.Meta, &meta); e != nil {
		t.Fatal(e)
	}
	for k, want := range map[string]string{"source": "workflow", "run_id": "run-甲乙丙丁戊己庚", "wf_name": "Actual", "node_id": "write", "node_kind": "agent_prompt", "cwd": "/run", "model": "model-x"} {
		if meta[k] != want {
			t.Fatal(k, meta[k])
		}
	}
	if !strings.Contains(spec.Request.Prompt, "do work\n\n[input data]\n{\"actual\":true}") || !strings.HasSuffix(spec.Request.Prompt, WorkflowStepRules) || spec.Options.DoneFile == nil || !strings.HasSuffix(*spec.Options.DoneFile, "step2-write.md") {
		t.Fatal(spec.Request.Prompt, spec.Options.DoneFile)
	}
	if !spec.Options.Oracle || !spec.Options.KillOnStall || spec.Options.TranscriptFallback || spec.Options.QuietDone != nil {
		t.Fatal(spec.Options)
	}
	a := agentrun.Phase{Kind: agentrun.PhaseIdleConfirming, Left: 20 * time.Second}
	b := a
	b.Left = time.Second
	if agentrun.PhaseKey(a) != agentrun.PhaseKey(b) {
		t.Fatal("countdown entered phase identity")
	}
}
func TestAgentSourceBlankPromptAndStallSetting(t *testing.T) {
	if _, e := BuildAgentTurn(AgentTurnInput{Node: Node{Kind: "agent_prompt", Params: json.RawMessage(`{"prompt":" \n"}`)}}); e == nil || !strings.Contains(e.Error(), "agent node: empty prompt") {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{{`null`, 5 * time.Minute}, {`"10"`, 5 * time.Minute}, {`-1`, 5 * time.Minute}, {`2.0`, 5 * time.Minute}, {`0`, agentrun.StuckIdle}, {`10`, 10 * time.Second}} {
		if got := AgentStallDuration(json.RawMessage(tc.raw)); got != tc.want {
			t.Fatal(tc, got)
		}
	}
}

func TestSourceNodeAgentWithoutHandoffAndWhitespaceName(t *testing.T) {
	n := Node{ID: "draft", Kind: "git_pr", Name: "   ", Params: json.RawMessage(`{"model":" model "}`)}
	spec := BuildNodeAgentTurn(NodeAgentTurnInput{WorkflowName: "W", RunID: "123456789", Node: n, Provider: "claude", Prompt: "actual PR draft prompt", CWD: "/private", StuckAfter: time.Minute})
	if spec.Options.DoneFile != nil || !spec.Options.Oracle || !spec.Options.KillOnStall || spec.Request.Prompt != "actual PR draft prompt"+WorkflowStepRules || spec.Request.Title != "WF W ·     · run 456789" {
		t.Fatal(spec)
	}
	if displayName(n) != "git_pr" {
		t.Fatal("source file/log label must trim blank name", displayName(n))
	}
	files := CreateRunContext(t.TempDir(), "run")
	spec, e := BuildAgentTurn(AgentTurnInput{WorkflowName: "W", RunID: "run", Node: Node{Kind: "agent_prompt", Name: "   ", Params: json.RawMessage(`{"prompt":"real prompt"}`)}, Input: json.RawMessage(`{}`), Files: files, Step: 1, DefaultProvider: "claude"})
	if e != nil || spec.Options.DoneFile == nil || !strings.HasSuffix(*spec.Options.DoneFile, "step1-agent-prompt.md") {
		t.Fatal(spec, e)
	}
}
