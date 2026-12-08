package channels

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestSourceMirrorLiteralFormattingAssertions(t *testing.T) {
	if g := mirrorReplyDelay(errors.New("Too Many Requests: retry after 90")); g != 90*time.Second {
		t.Fatal(g)
	}
	if g := mirrorRenderFeed("🧠 working…", []string{"one", "two"}); g != "🧠 working…\none\ntwo" {
		t.Fatal(g)
	}
	if mirrorStatusHeader(0) != "🧠 "+mirrorStatusPhrases[0] || mirrorStatusHeader(uint64(len(mirrorStatusPhrases))) != "🧠 "+mirrorStatusPhrases[0] || mirrorStatusHeader(uint64(len(mirrorStatusPhrases))+1) != "🧠 "+mirrorStatusPhrases[1] {
		t.Fatal("cycle")
	}
	if mirrorRenderTool("📖 read: ~/x.md", nil, true) != "📖 read: ~/x.md" {
		t.Fatal("plain")
	}
	a, b := "python ~/app.py", "cd ~/app\nmake build"
	if mirrorRenderTool("💻 terminal", &a, true) != "💻 terminal\n```\npython ~/app.py\n```" || mirrorRenderTool("💻 terminal", &b, false) != "💻 terminal\n    cd ~/app\n    make build" {
		t.Fatal("preview")
	}
	text := "thinking…\n⟦otto-send⟧ Hello! ⟦/otto-send⟧ more\n⟦otto-send⟧line one\nline two⟦/otto-send⟧"
	if g := mirrorMarked(text, "send"); !reflect.DeepEqual(g, []string{"Hello!", "line one\nline two"}) {
		t.Fatal(g)
	}
	for _, s := range []string{"just a normal reply", "⟦otto-send⟧ oops no close", "⟦otto-send⟧   ⟦/otto-send⟧"} {
		if len(mirrorMarked(s, "send")) != 0 {
			t.Fatal(s)
		}
	}
	text = "summary ⟦otto-send⟧hi⟦/otto-send⟧\n⟦otto-file⟧ /tmp/a.md ⟦/otto-file⟧ and ⟦otto-file⟧/tmp/b.md⟦/otto-file⟧"
	if g := mirrorMarked(text, "file"); !reflect.DeepEqual(g, []string{"/tmp/a.md", "/tmp/b.md"}) {
		t.Fatal(g)
	}
	for _, s := range []string{"no attachments here", "⟦otto-file⟧   ⟦/otto-file⟧", "⟦otto-file⟧/tmp/x.md no close"} {
		if len(mirrorMarked(s, "file")) != 0 {
			t.Fatal(s)
		}
	}
	for _, tc := range [][2]string{{"Done. ⟦otto-file⟧/tmp/r.md⟦/otto-file⟧ See report.", "Done.  See report."}, {"just text", "just text"}, {"oops ⟦otto-file⟧/tmp/x", "oops ⟦otto-file⟧/tmp/x"}} {
		if g := mirrorStripFiles(tc[0]); g != tc[1] {
			t.Fatal(g)
		}
	}
	lines := []string{}
	for i := 0; i < 200; i++ {
		lines = append(lines, fmt.Sprintf("step %d: %s", i, strings.Repeat("x", 88)))
	}
	out := mirrorRenderFeed("🧠 done — 200 steps", lines)
	if len([]rune(out)) > 3564 || !strings.Contains(out, "earlier step") || !strings.Contains(out, "step 199:") || strings.Contains(out, "step 0:") {
		t.Fatal(out)
	}
}
func TestSourceMirrorLiteralClassifierAssertions(t *testing.T) {
	for _, code := range []string{"cannot_reply_to_message", "thread_not_found", "channel_not_found", "is_archived"} {
		if classifySendError(errors.New("slack chat.postMessage: "+code)) != feedPermanent {
			t.Error(code)
		}
	}
	for _, desc := range []string{"Bad Request: chat not found", "Forbidden: bot was blocked by the user", "Forbidden: bot was kicked from the group chat", "Bad Request: message to be replied not found", "Unauthorized"} {
		if classifySendError(errors.New("Telegram sendMessage failed: "+desc)) != feedPermanent {
			t.Error(desc)
		}
	}
	for _, s := range []string{"HTTP status client error (429 Too Many Requests) for url (https://slack.com/api/chat.postMessage)", "slack chat.postMessage: ratelimited", "Telegram editMessageText failed: Too Many Requests: retry after 5"} {
		if classifySendError(errors.New(s)) != feedRateLimited {
			t.Error(s)
		}
	}
	if classifySendError(errors.New("error sending request: connection reset by peer")) != feedTransient || classifySendError(errors.New("Telegram editMessageText failed: Bad Request: message is not modified: specified new message content and reply markup are exactly the same")) != feedOK {
		t.Fatal("transient/unchanged")
	}
	hint := retryAfterHint(errors.New("slack chat.postMessage: ratelimited (retry after 7s)"))
	if hint == nil || *hint != 7*time.Second {
		t.Fatal(hint)
	}
	e := errors.New("HTTP status client error (429 Too Many Requests)")
	if retryAfterHint(e) != nil || classifySendError(e) != feedRateLimited {
		t.Fatal(e)
	}
	now := time.Now()
	h := mirrorFeedHealth{}
	for i := 0; i < 4; i++ {
		h.apply(feedTransient, now)
	}
	h.apply(feedOK, now)
	if !h.canSend(now) {
		t.Fatal("reset")
	}
	for i := 0; i < 5; i++ {
		h.apply(feedTransient, now)
	}
	if h.canSend(now) {
		t.Fatal("failure cap")
	}
	h = mirrorFeedHealth{}
	h.apply(feedRateLimited, now)
	if h.canSend(now) || h.dead {
		t.Fatal("cooldown prematurely dead")
	}
	h.cooldown = now.Add(-time.Second)
	if !h.canSend(now) {
		t.Fatal("cooldown not cleared")
	}
}
