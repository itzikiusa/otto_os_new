package assistant_test

import (
	"encoding/json"
	"otto/internal/assistant"
	"otto/internal/chronotime"
	"strings"
	"testing"
)

func ptr(v string) *string { return &v }
func at(v string) chronotime.Time {
	t, e := chronotime.ParseRFC3339(v)
	if e != nil {
		panic(e)
	}
	return t
}
func TestSourceRouterMentionPinStickyAndExplicitFailover(t *testing.T) {
	settings := assistant.DefaultRoutingSettings()
	for _, tc := range []struct{ text, kind, provider string }{{"plan a Lisbon trip", "chat", "claude"}, {"fix this python script exception", "code", "codex"}, {"think hard about the parser bug", "hard", "claude"}, {"read data.csv", "code", "codex"}, {"what is the codename of the digital launch?", "chat", "claude"}} {
		d := assistant.Decide(assistant.RouteInput{Text: tc.text, Settings: settings})
		if d.Kind != tc.kind || d.Provider != tc.provider {
			t.Fatal(tc, d)
		}
	}
	pin := assistant.RouteTarget{Provider: "claude", Model: ptr("opus")}
	d := assistant.Decide(assistant.RouteInput{Text: "@CoDeX: summarize this email", Settings: settings, Pin: &pin})
	if d.Provider != "codex" || d.Reason != "mention" || d.Text != "summarize this email" {
		t.Fatal("actual code mention precedes pin", d)
	}
	d = assistant.Decide(assistant.RouteInput{Text: "any regex tutorials?", Settings: settings, Current: &pin})
	if d.Provider != "claude" || d.Reason != "default" {
		t.Fatal("weak hint switched", d)
	}
	d = assistant.Decide(assistant.RouteInput{Text: "look at deploy.sh", Settings: settings, Current: &pin})
	if d.Provider != "codex" {
		t.Fatal("file hint not strong", d)
	}
	d = assistant.Decide(assistant.RouteInput{Text: "hello", Settings: settings, Limited: []string{"claude"}})
	if d.Provider != "claude" {
		t.Fatal("silent failover", d)
	}
	d = assistant.Decide(assistant.RouteInput{Text: "hello", Settings: settings, Limited: []string{"claude"}, Failover: true})
	if d.Provider != "codex" || d.Reason != "failover" {
		t.Fatal(d)
	}
	d = assistant.Decide(assistant.RouteInput{Text: strings.Repeat("😀", 6001), Settings: settings})
	if d.Kind != "hard" {
		t.Fatal("source scalar length", d.Kind)
	}
}
func TestSourcePartialRoutingContentAndUnknownKinds(t *testing.T) {
	current := assistant.DefaultRoutingSettings()
	changed, e := assistant.MergeSettings(current, json.RawMessage(`{"auto_failover":true,"targets":{"code":{"provider":"claude","model":"opus"}},"extra_keywords":{"code":["","terraform"]}}`))
	if e != nil || !changed.AutoFailover || changed.Targets.Code.Provider != "claude" || changed.Targets.Chat.Provider != "claude" || len(changed.ExtraKeywords.Code) != 1 {
		t.Fatal(changed, e)
	}
	if _, e = assistant.MergeSettings(current, json.RawMessage(`{"targets":{"bogus":{"provider":"x"}}}`)); e == nil {
		t.Fatal("unknown route accepted")
	}
	if _, e = assistant.MergeSettings(current, json.RawMessage(`{"targets":{"chat":{"provider":"bad name!"}}}`)); e == nil {
		t.Fatal("bad provider accepted")
	}
	unchanged, e := assistant.MergeSettings(current, json.RawMessage(`{"targets":false,"auto_failover":"ignored"}`))
	if e != nil || unchanged.AutoFailover || unchanged.Targets.Chat.Provider != "claude" {
		t.Fatal("source nonobject targets no-op", e)
	}
}
func TestSourceLimitsTailBannerEpochAndExpiry(t *testing.T) {
	hit := assistant.DetectLimit("tool quotes usage limit reached\n ⎿ Claude AI usage limit reached|1800000000")
	if hit == nil || hit.Until == nil || hit.Until.Unix() != 1800000000 {
		t.Fatal("source banner", hit)
	}
	if assistant.DetectLimit("the tool said usage limit reached") != nil {
		t.Fatal("quoted tool output became provider banner")
	}
	if assistant.DetectLimit("usage limit reached\n"+strings.Repeat("nonempty line\n", 20)) != nil {
		t.Fatal("old banner retriggered")
	}
	now := at("2026-10-01T00:00:00+00:00")
	state := assistant.StateFor("claude", nil, assistant.LimitHit{Message: "limit"}, "screen", now)
	if len(assistant.LimitedProviders([]assistant.LimitState{state}, at("2026-10-01T04:59:59+00:00"))) != 1 || len(assistant.LimitedProviders([]assistant.LimitState{state}, at("2026-10-01T05:00:00+00:00"))) != 0 {
		t.Fatal("unknown-reset five hour boundary")
	}
}
func TestSourceTaskDecisionAndApprovalBoundaries(t *testing.T) {
	if _, e := assistant.NextTaskState("delegation", "running", nil, "takeover"); e == nil {
		t.Fatal("delegation paused")
	}
	state, e := assistant.NextTaskState("task", "needs_you", ptr("question"), "approve")
	if e != nil || state != "running" {
		t.Fatal(state, e)
	}
	card, e := assistant.ApprovalCardFrom(json.RawMessage(`{"where":"private","what":"Buy tests","who_sees":"owner","reason":"request","category":"purchase","tool":"buy","destination":"private"}`))
	if e != nil || card.AlwaysAllowAllowed {
		t.Fatal("purchase always allow", e)
	}
	if assistant.AlwaysAllowResource(card) == nil {
		t.Fatal("source key absent")
	}
	if _, e = assistant.ApprovalCardFrom(json.RawMessage(`{"where":"x","what":"y","who_sees":"z"}`)); e == nil {
		t.Fatal("missing reason accepted")
	}
}

func TestSourceRoutingCollectsAllKindsBeforeTypedTargetVisit(t *testing.T) {
	current := assistant.DefaultRoutingSettings()
	_, err := assistant.MergeSettings(current, json.RawMessage(`{"targets":{"code":null,"bogus":null}}`))
	if err == nil || err.Error() != "unknown route kind 'bogus'" {
		t.Fatal("source inserts target Values before typed visitation", err)
	}
}
