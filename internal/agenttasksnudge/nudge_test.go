package agenttasksnudge

import (
	"encoding/json"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnested"
	"testing"
	"time"
)

func TestSourcePureContracts(t *testing.T) {
	desc := " see ticket 7 "
	if got := NudgeText("Fix login", &desc); got != "Otto board: new task — \"Fix login\". see ticket 7 Add it to your task list and do it next." {
		t.Fatal(got)
	}
	blank := "  "
	if NudgeText("x", nil) != NudgeText("x", &blank) {
		t.Fatal("blank description")
	}
	if got := SanitizePromptText("a\x1b[201~b\nc\td\r\n e\x00\x07\u0085f\u2003g"); got != "a[201~b c d ef g" {
		t.Fatal(got)
	}
	if Tick != 15*time.Second || IdleTick != 300*time.Second || MaxDefer != 120*time.Second || UptimeFloor != 10*time.Second || TUISettle != 600*time.Millisecond || tickAfter(true) != Tick || tickAfter(false) != IdleTick {
		t.Fatal("source timing")
	}
	for _, n := range []string{"do you want to proceed", "do you want to allow", "allow this command", "yes, allow", "yes, and don't ask again", "approve this command", "allow codex to", "(y/n)", "[y/n]", "esc to cancel"} {
		if !LooksLikePermissionPrompt("prefix " + n + " suffix") {
			t.Fatal(n)
		}
	}
	if LooksLikePermissionPrompt("compiling otto-server v0.1.0") {
		t.Fatal("ordinary output")
	}
}
func TestSourceProviderSafetyAndNestedLifetime(t *testing.T) {
	s := sessionmodel.Session{Kind: sessionmodel.Agent, Provider: "claude"}
	if !Nudgeable(s) {
		t.Fatal("claude")
	}
	s.Provider = "shell"
	if Nudgeable(s) {
		t.Fatal("bare shell executable input")
	}
	s.Meta = json.RawMessage(`{"nested_provider":"claude"}`)
	if !Nudgeable(s) {
		t.Fatal("captured shell")
	}
	pid := uint32(100)
	now := time.Now()
	alive := []sessionnested.ProcInfo{{PID: 100, PPID: 1, Started: now, Args: "zsh"}, {PID: 200, PPID: 100, Started: now, Args: "zsh"}, {PID: 300, PPID: 200, Started: now, Args: "node /x/claude-code/cli.js"}}
	if !NestedAgentAlive(s, &pid, alive) || NestedAgentAlive(s, &pid, alive[:2]) || NestedAgentAlive(s, nil, alive) {
		t.Fatal("nested CLI lifetime")
	}
	s.Meta = json.RawMessage(`{"nested_provider":"codex"}`)
	if NestedAgentAlive(s, &pid, alive) {
		t.Fatal("wrong captured agent")
	}
	s.Provider = "claude"
	if !NestedAgentAlive(s, nil, nil) {
		t.Fatal("direct provider scans")
	}
	s.Kind = sessionmodel.Connection
	if Nudgeable(s) {
		t.Fatal("connection")
	}
	s.Kind = sessionmodel.Agent
	s.Provider = "shell"
	s.Meta = json.RawMessage(`{"nested_provider":"python"}`)
	if Nudgeable(s) {
		t.Fatal("unsupported nestedprovider")
	}
}
