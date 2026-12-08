package channels

import (
	"strconv"
	"strings"
	"time"
)

var mirrorStatusPhrases = []string{"Analyzing…", "Looking into it…", "Working through it…", "Gathering context…", "Reviewing the details…", "Summarizing findings…", "Finding answers…", "Putting it together…"}

func mirrorStatusHeader(idx uint64) string {
	return "🧠 " + mirrorStatusPhrases[idx%uint64(len(mirrorStatusPhrases))]
}
func mirrorRenderTool(display string, code *string, blocks bool) string {
	if code == nil {
		return display
	}
	if blocks {
		return display + "\n```\n" + *code + "\n```"
	}
	lines := relayLines(*code)
	for i := range lines {
		lines[i] = "    " + lines[i]
	}
	return display + "\n" + strings.Join(lines, "\n")
}
func mirrorRenderFeed(header string, lines []string) string {
	full := header + "\n" + strings.Join(lines, "\n")
	if len([]rune(full)) <= 3500 {
		return full
	}
	used := len([]rune(header)) + 1
	start := len(lines)
	for i := len(lines) - 1; i >= 0; i-- {
		cost := len([]rune(lines[i])) + 1
		if used+cost > 3500 {
			break
		}
		used += cost
		start = i
	}
	hidden := start
	suffix := "s"
	if hidden == 1 {
		suffix = ""
	}
	return header + "\n…(" + strconv.FormatUint(uint64(hidden), 10) + " earlier step" + suffix + " hidden)\n" + strings.Join(lines[start:], "\n")
}
func mirrorMarked(text, kind string) []string {
	open, close := "⟦otto-"+kind+"⟧", "⟦/otto-"+kind+"⟧"
	out := []string{}
	for {
		at := strings.Index(text, open)
		if at < 0 {
			return out
		}
		text = text[at+len(open):]
		at = strings.Index(text, close)
		if at < 0 {
			return out
		}
		if body := strings.TrimSpace(text[:at]); body != "" {
			out = append(out, body)
		}
		text = text[at+len(close):]
	}
}
func mirrorStripFiles(text string) string {
	const open = "⟦otto-file⟧"
	const close = "⟦/otto-file⟧"
	var out strings.Builder
	for {
		at := strings.Index(text, open)
		if at < 0 {
			out.WriteString(text)
			return out.String()
		}
		out.WriteString(text[:at])
		rest := text[at+len(open):]
		end := strings.Index(rest, close)
		if end < 0 {
			out.WriteString(open)
			out.WriteString(rest)
			return out.String()
		}
		text = rest[end+len(close):]
	}
}

type mirrorFeedHealth struct {
	dead     bool
	failures uint32
	cooldown time.Time
}

func (h *mirrorFeedHealth) canSend(now time.Time) bool { return !h.dead && !now.Before(h.cooldown) }
func (h *mirrorFeedHealth) apply(outcome feedSend, now time.Time) {
	switch outcome {
	case feedOK:
		h.failures = 0
	case feedPermanent:
		h.dead = true
	case feedRateLimited:
		h.failures++
		h.cooldown = now.Add(time.Minute)
	case feedTransient:
		h.failures++
	}
	if h.failures >= 5 {
		h.dead = true
	}
}
func mirrorReplyDelay(e error) time.Duration {
	if d := retryAfterHint(e); d != nil {
		return *d
	}
	return 5 * time.Second
}

// mirrorWatchdog preserves the source distinction between a guessed stall and
// an actual Final: only later Tool activity resurrects a stalled turn.
type mirrorWatchdog struct {
	timeout time.Duration
	last    time.Time
	stalled bool
}

func (w *mirrorWatchdog) begin(now time.Time) { w.last = now; w.stalled = false }
func (w *mirrorWatchdog) activity(now time.Time, final bool) bool {
	w.last = now
	was := w.stalled
	w.stalled = false
	return was && !final
}
func (w *mirrorWatchdog) check(now time.Time) bool {
	if now.Sub(w.last) < w.timeout {
		return false
	}
	w.stalled = true
	return true
}
