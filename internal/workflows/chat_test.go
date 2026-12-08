package workflows

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestChatStructuredSourceSemantics(t *testing.T) {
	t.Parallel()
	raw := "<@U1>\nAction: Workflow\nName: A &amp; B\nJira ticket: <https://a/browse/ABC-123|Issue title>\nBranch: feature/ABC-123, make wt\nSource: explicit\nPR: repo-a#15, repo-b#340\nGoals: one; two\n - three\nMsg: hi\nmessage: ignored"
	c := ParseWorkflowCommand(raw)
	if c == nil || c.Name != "A & B" || c.JiraTicket == nil || *c.JiraTicket != "ABC-123" || c.Branch != nil || c.PRBranch == nil || *c.PRBranch != "explicit" || c.BranchNote == nil || len(c.Goals) != 3 || c.Msg != "hi" || c.Raw != raw {
		t.Fatalf("command: %#v", c)
	}
	if ParseWorkflowCommand("Action : Workflow\nName: A") != nil {
		t.Fatal("early action: guard changed")
	}
	c = ParseWorkflowCommand("Action: Workflow\nName: A\nMsg:\nMessage: fallback")
	if c == nil || c.Msg != "" {
		t.Fatal("first existing blank alias must block fallback")
	}
	if got := StripSlackTokens("<@U> &lt;foo&gt; <url|A &amp; B> &amp;lt; &nbsp;"); got != " <foo> A & B &lt; &nbsp;" {
		t.Fatal(got)
	}
}
func TestChatControlsRunAndReplies(t *testing.T) {
	t.Parallel()
	for s, want := range map[string]WfControl{"<@U> STATUS please": ControlStatus, "move on now": ControlSkip, "cancel run": ControlAbort, "?help": ControlHelp} {
		got, ok := ParseWFControl(s)
		if !ok || got != want {
			t.Fatalf("%q %q %v", s, got, ok)
		}
	}
	for _, s := range []string{"we should skip this", strings.Repeat("x", 49), ""} {
		if _, ok := ParseWFControl(s); ok {
			t.Fatal(s)
		}
	}
	c := ParseRunCommand("<@U> RUN WORKFLOW A &amp; B: first\n second")
	if c == nil || c.Name != "A & B" || c.Prompt != "first\n second" || !c.Explicit {
		t.Fatalf("%#v", c)
	}
	if ParseRunCommand("runner A: no") != nil || ParseRunCommand("run A\n: no") != nil {
		t.Fatal("keyword/first-line boundary")
	}
	if !IsOwnAck("🚀 Started workflow A") || IsOwnAck(" 🚀 Started workflow") || ShortID("ab世界12345") != "界12345" {
		t.Fatal("ack/id")
	}
	if !strings.Contains(WFControlsHelp(), "*Working Directory*") || !strings.Contains(WFControlsHelp(), "*abort*") {
		t.Fatal("guide")
	}
	rev := int64(0)
	if AbortReply("abc", &rev, nil) != "🛑 Aborting run `abc` — stopping its agents." || AbortReply("abc", nil, nil) != "Run `abc` already finished — nothing to abort." || AbortReply("abc", nil, errors.New("denied")) != "⚠️ Couldn’t abort run `abc`: denied. Use Cancel in Otto." {
		t.Fatal("abort replies")
	}
}
func TestChatBindingSelectionIsPureAndStable(t *testing.T) {
	t.Parallel()
	p := func(s string) json.RawMessage { return json.RawMessage(s) }
	th := "t"
	ts := []WorkflowTrigger{{ID: "wide", Spec: p(`{"channel":"slack","chat":"c"}`)}, {ID: "pin1", Spec: p(`{"channel":"slack","chat":"c","thread":"t"}`)}, {ID: "pin2", Spec: p(`{"channel":"slack","chat":"c","thread":"t"}`)}}
	got := BindingCandidates(ts, "slack", "c", &th, false)
	if len(got) != 3 || got[0].ID != "pin1" || got[1].ID != "pin2" || got[2].ID != "wide" {
		t.Fatalf("%#v", got)
	}
	if BindingMatches(p(`{"channel":"slack","chat":"c","mention_only":true}`), "slack", "c", nil, false) || SameThreadRun(nil, nil, true) || !SameThreadRun(&th, &th, true) || SameThreadRun(&th, &th, false) {
		t.Fatal("binding/dedupe")
	}
}
