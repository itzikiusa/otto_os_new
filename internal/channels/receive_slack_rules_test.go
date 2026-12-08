package channels

import (
	"otto/internal/orderedjson"
	"strings"
	"testing"
)

func slackEvent(t *testing.T, raw string) *orderedjson.Object {
	t.Helper()
	v, e := orderedjson.Decode([]byte(raw))
	if e != nil {
		t.Fatal(e)
	}
	return v.(*orderedjson.Object)
}
func TestSourceSlackInboundTextDecodedFromWire(t *testing.T) {
	for _, v := range []struct{ wire, want string }{{"if a &lt; b &amp;&amp; c &gt; d", "if a < b && c > d"}, {"write &amp;lt; here", "write &lt; here"}, {"see <https://x.io/a?b=1&amp;c=2|x.io/a?b=1&amp;c=2>", "see https://x.io/a?b=1&c=2"}, {"<https://x.io>", "https://x.io"}, {"<https://x.io/pr/7|the PR>", "the PR (https://x.io/pr/7)"}, {"mail <mailto:a@b.co|a@b.co>", "mail a@b.co"}, {"ask <@U1|dana> or <@U2> in <#C1|ops> <!here> <!subteam^S1|@devs>", "ask @dana or @U2 in #ops @here @devs"}, {"plain text", "plain text"}, {"odd <tail", "odd <tail"}} {
		if got := decodeSlackText(v.wire); got != v.want {
			t.Fatal(got, v.want)
		}
	}
	if got := decodeSlackText(stripSlackMention("<@UBOT> run `x &gt; 1`")); got != "run `x > 1`" {
		t.Fatal(got)
	}
}
func TestSourceSlackDedupEvictsOldestOnly(t *testing.T) {
	w := newSlackDedupWindow()
	for _, key := range []string{"a", "b", "c"} {
		if !w.insert(key, 3) {
			t.Fatal(key)
		}
	}
	if w.insert("c", 3) || !w.insert("d", 3) || w.insert("b", 3) || !w.insert("a", 3) {
		t.Fatal("FIFO changed")
	}
	if len(w.order) != 3 || len(w.set) != 3 {
		t.Fatal(w)
	}
}
func TestSourceSlackUnfurlHumanEditsAndGenerationDedup(t *testing.T) {
	unfurl := slackEvent(t, `{"channel":"C1","ts":"1785255516.000100","subtype":"message_changed","message":{"ts":"1785255511.983239","user":"U1","text":"Action: Workflow\nName: PR Reviewer","attachments":[{"title":"some link"}]}}`)
	if isSlackHumanEdit(unfurl) || slackDedupTimestamp(unfurl) != "1785255511.983239" {
		t.Fatal("unfurl changed")
	}
	edited := slackEvent(t, `{"channel":"C1","ts":"1785255520.000200","subtype":"message_changed","message":{"ts":"1785255511.983239","user":"U1","text":"fixed typo","edited":{"user":"U1","ts":"1785255520.000000"}}}`)
	if !isSlackHumanEdit(edited) {
		t.Fatal("humanedit lost")
	}
	edited.Set("ts", "1785259999.000100")
	if isSlackHumanEdit(edited) {
		t.Fatal("staleedit replayed")
	}
	edited.Set("ts", "1785255520.000200")
	content, _ := edited.Get("message")
	message := content.(*orderedjson.Object)
	message.Set("hidden", true)
	if isSlackHumanEdit(edited) {
		t.Fatal("hidden content")
	}
	message.Set("hidden", false)
	if slackDedupTimestamp(edited) != "1785255511.983239#edit:1785255520.000000" || slackDedupTimestamp(edited) == slackDedupTimestamp(unfurl) {
		t.Fatal("edit identity")
	}
	other := orderedjson.Clone(edited).(*orderedjson.Object)
	content, _ = other.Get("message")
	stamp, _ := content.(*orderedjson.Object).Get("edited")
	stamp.(*orderedjson.Object).Set("ts", "1785255530.000000")
	if slackDedupTimestamp(other) == slackDedupTimestamp(edited) {
		t.Fatal("distinct edits merged")
	}
	if sharedSlackSeen("synthetic-dedup") != sharedSlackSeen("synthetic-dedup") {
		t.Fatal("generation dedup reset")
	}
	if got := slackDedupTimestamp(slackEvent(t, `{"channel":"C1","ts":"1785255600.5","text":"hi"}`)); got != "1785255600.5" {
		t.Fatal(got)
	}
}
func TestSourceSlackDropNonUserBeforeAdmissionAndMembershipPolicy(t *testing.T) {
	for _, s := range []string{"channel_join", "channel_leave", "group_join", "group_leave"} {
		if !isSlackMembership(s) {
			t.Fatal(s)
		}
	}
	for _, s := range []string{"", "message_changed", "thread_broadcast", "file_share", "me_message"} {
		if isSlackMembership(s) {
			t.Fatal(s)
		}
	}
	for _, raw := range []string{`{"type":"reaction_added","user":"U1"}`, `{"type":"message","bot_id":"B1","text":"working…"}`, `{"type":"message","subtype":"message_changed","message":{"bot_id":"B1","text":"working…","edited":{"ts":"1"}}}`, `{"type":"message","subtype":"message_deleted"}`, `{"type":"message","subtype":"channel_join","user":"U1"}`, `{"type":"message","subtype":"message_changed","message":{"user":"U1","text":"see https://x"}}`} {
		if slackDropReason(slackEvent(t, raw)) == "" {
			t.Fatal("not dropped", raw)
		}
	}
	for _, raw := range []string{`{"type":"message","user":"U1","text":"hi"}`, `{"type":"app_mention","user":"U1","text":"<@UBOT> hi"}`, `{"type":"message","subtype":"file_share","user":"U1"}`, `{"type":"message","subtype":"message_changed","message":{"user":"U1","text":"fixed","edited":{"ts":"2","user":"U1"}}}`, `{"type":"message","subtype":"future_new_content","user":"U1"}`} {
		if got := slackDropReason(slackEvent(t, raw)); got != "" {
			t.Fatal(got, raw)
		}
	}
}
func TestSourceSlackRejectedAppTokenHintsAndPermanentClassification(t *testing.T) {
	for _, code := range []string{"invalid_auth", "token_revoked", "not_allowed_token_type"} {
		if !permanentSlackOpenError(code) {
			t.Fatal(code)
		}
	}
	for _, code := range []string{"internal_error", "ratelimited", "fatal_error", "unknown"} {
		if permanentSlackOpenError(code) {
			t.Fatal(code)
		}
	}
	for _, v := range []struct{ code, part string }{{"not_allowed_token_type", "xapp-"}, {"missing_scope", "connections:write"}, {"invalid_auth", "invalid_auth"}, {"internal_error", "internal_error"}} {
		if !strings.Contains(slackOpenErrorDetail(v.code), v.part) {
			t.Fatal(v)
		}
	}
}
