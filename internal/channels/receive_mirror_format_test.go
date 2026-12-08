package channels

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestSourceMirrorRenderAndMarkers(t *testing.T) {
	if g := mirrorRenderFeed("🧠 working…", []string{"📖 read: foo.rs", "💻 terminal: cargo test"}); g != "🧠 working…\n📖 read: foo.rs\n💻 terminal: cargo test" {
		t.Fatal(g)
	}
	if mirrorStatusHeader(0) != "🧠 Analyzing…" || mirrorStatusHeader(1) != "🧠 Looking into it…" || mirrorStatusHeader(8) != mirrorStatusHeader(0) {
		t.Fatal("status cycle")
	}
	cmd := "printf hi\necho ok"
	if g := mirrorRenderTool("💻 terminal", &cmd, true); g != "💻 terminal\n```\nprintf hi\necho ok\n```" {
		t.Fatal(g)
	}
	if g := mirrorRenderTool("💻 terminal", &cmd, false); g != "💻 terminal\n    printf hi\n    echo ok" {
		t.Fatal(g)
	}
	if mirrorRenderTool("📖 read: x", nil, true) != "📖 read: x" {
		t.Fatal("plain")
	}
	if g := mirrorMarked("p ⟦otto-send⟧ first ⟦/otto-send⟧ m ⟦otto-send⟧second⟦/otto-send⟧", "send"); len(g) != 2 || g[0] != "first" || g[1] != "second" {
		t.Fatal(g)
	}
	if len(mirrorMarked("⟦otto-send⟧ ⟦/otto-send⟧ ⟦otto-send⟧unfinished", "send")) != 0 {
		t.Fatal("empty/partial")
	}
	if g := mirrorMarked("⟦otto-file⟧ /tmp/x ⟦/otto-file⟧", "file"); len(g) != 1 || g[0] != "/tmp/x" {
		t.Fatal(g)
	}
	if mirrorStripFiles("before ⟦otto-file⟧/tmp/x⟦/otto-file⟧ after") != "before  after" || mirrorStripFiles("before ⟦otto-file⟧unfinished") != "before ⟦otto-file⟧unfinished" {
		t.Fatal("strip")
	}
	lines := []string{}
	for i := 0; i < 100; i++ {
		lines = append(lines, strings.Repeat("x", 80))
	}
	g := mirrorRenderFeed("🧠 working…", lines)
	if !strings.Contains(g, "earlier steps hidden") || !strings.HasSuffix(g, lines[99]) {
		t.Fatal(g)
	}
}
func TestSourceMirrorFeedHealthAndCooldown(t *testing.T) {
	now := time.Now()
	h := mirrorFeedHealth{}
	if !h.canSend(now) {
		t.Fatal("initial")
	}
	h.apply(feedPermanent, now)
	if h.canSend(now.Add(time.Hour)) {
		t.Fatal("permanent")
	}
	h = mirrorFeedHealth{}
	for i := 0; i < 5; i++ {
		h.apply(feedTransient, now)
	}
	if !h.dead {
		t.Fatal("failure budget")
	}
	h = mirrorFeedHealth{}
	h.apply(feedRateLimited, now)
	if h.canSend(now.Add(59*time.Second)) || !h.canSend(now.Add(time.Minute)) {
		t.Fatal("cooldown")
	}
	h.apply(feedOK, now)
	if h.failures != 0 {
		t.Fatal("reset")
	}
	if mirrorReplyDelay(errors.New("ratelimited (retry after 120s)")) != 120*time.Second || mirrorReplyDelay(errors.New("ratelimited")) != 5*time.Second {
		t.Fatal("minimum server cooldown")
	}
}
