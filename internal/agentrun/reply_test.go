package agentrun

import (
	"os"
	"strings"
	"testing"
)

func TestSourceReplyPreservesFormattingAndRejectsPartial(t *testing.T) {
	for _, s := range []string{"", "{", "{}", "[]", `{"reply":null}`, `{"reply":"  "}`} {
		if _, ok := DecodeReply(s); ok {
			t.Fatal(s)
		}
	}
	if got, ok := DecodeReply(`{"reply":"**Done**\n\nAll steps complete."}`); !ok || got != "**Done**\n\nAll steps complete." {
		t.Fatalf("%q %v", got, ok)
	}
	if got, ok := FinalReplyText(`{"reply":"from file"}`); !ok || got != "from file" {
		t.Fatal(got, ok)
	}
	if got, ok := FinalReplyText("  Here is the answer.\n"); !ok || got != "Here is the answer." {
		t.Fatal(got, ok)
	}
	if _, ok := FinalReplyText("   "); ok {
		t.Fatal("empty final text")
	}
}
func TestSourceReplyFilePolicyAndUniqueCleanup(t *testing.T) {
	for _, p := range []string{"claude", "codex", "agy", "opencode"} {
		if !WantsReplyFile(p, true) {
			t.Fatal(p)
		}
	}
	if WantsReplyFile("claude", false) || WantsReplyFile("codex", false) || !WantsReplyFile("agy", false) {
		t.Fatal("native provider policy")
	}
	first, e := NewReplyArtifact(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	second, e := NewReplyArtifact(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	defer second.Close()
	if first.Path() == second.Path() {
		t.Fatal("shared result path")
	}
	for _, r := range []*ReplyArtifact{first, second} {
		if e := os.WriteFile(r.Path(), []byte(`{"reply":"complete"}`), 0600); e != nil {
			t.Fatal(e)
		}
	}
	prompt := first.Prompt("do work")
	if !strings.Contains(prompt, "reply.json.tmp") || !strings.Contains(prompt, "atomically rename") || !strings.Contains(prompt, first.Path()) {
		t.Fatal(prompt)
	}
	if e := first.Close(); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(first.Path()); !os.IsNotExist(e) {
		t.Fatal(e)
	}
	if _, e := os.Stat(second.Path()); e != nil {
		t.Fatal(e)
	}
}

// These options are used by the actual managed chat path, not test-only defaults.
func TestSourceReplyTurnOptionsAndStrictProtocol(t *testing.T) {
	path := "/tmp/reply.json"
	opts := replyTurnOptions(path)
	if opts.DoneFile == nil || *opts.DoneFile != path {
		t.Fatal(opts)
	}
	if !opts.TranscriptFallback {
		t.Fatal("native final fallback disabled")
	}
	if opts.DoneFileValidator == nil {
		t.Fatal("partial reply validator absent")
	}
	for _, bad := range []string{"", "{", "{}", `{"reply":""}`} {
		if opts.DoneFileValidator(bad) {
			t.Fatal(bad)
		}
	}
	if !opts.DoneFileValidator(`{"reply":"The finished answer"}`) {
		t.Fatal("complete reply rejected")
	}
	if opts.QuietDone != nil {
		t.Fatal("silence must not complete")
	}
	if requiresValidatedResult(opts) {
		t.Fatal("chat protocol became strict")
	}
	engine := TurnOptions{DoneFile: str("/tmp/handoff.md"), DoneFileValidator: func(s string) bool { return strings.TrimSpace(s) != "" }}
	if !requiresValidatedResult(engine) {
		t.Fatal("engine protocol not strict")
	}
	if requiresValidatedResult(TurnOptions{}) {
		t.Fatal("default protocol became strict")
	}
	chat := chatTurnOptions()
	if chat.DoneFile != nil || !chat.Oracle {
		t.Fatal(chat)
	}
	if !opts.KillOnStall || !opts.Oracle || !chat.KillOnStall {
		t.Fatal("source lifecycle options lost")
	}
}
