package channels

import (
	"bytes"
	"context"
	"io"
	"os"
	"otto/internal/chronotime"
	"otto/internal/orderedjson"
	"otto/internal/transcript"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// RelayEvent is a channel progress/final event, not a session-idle oracle.
type RelayEvent struct {
	Kind, Name, Display, Text string
	Code                      *string
}
type relayParser struct {
	codex          bool
	turn           *string
	lastText, home string
}

func newRelayParser(provider, home string) *relayParser {
	return &relayParser{codex: provider == "codex", home: home}
}
func relayObject(v any) map[string]any {
	if obj, ok := v.(*orderedjson.Object); ok {
		m := map[string]any{}
		obj.Range(func(k string, value any) bool { m[k] = value; return true })
		return m
	}
	m, _ := v.(map[string]any)
	return m
}
func relayString(v any) string { s, _ := v.(string); return s }
func relayArray(v any) []any   { a, _ := v.([]any); return a }
func (p *relayParser) parse(line string) []RelayEvent {
	if !p.codex {
		// The daemon enables Serde preserve_order: MCP's first input parameter
		// comes from raw insertion order, including duplicate first-position/last-value.
		value, err := orderedjson.Decode([]byte(line))
		if err != nil {
			return nil
		}
		if event := relayClaude(relayObject(value), p.home); event != nil {
			return []RelayEvent{*event}
		}
		return nil
	}
	v := transcript.ParseLine(line)
	m := relayObject(v)
	if m == nil {
		return nil
	}
	payload := relayObject(m["payload"])
	ev := ""
	if m["type"] == "event_msg" {
		ev = relayString(payload["type"])
	}
	tid, hasID := payload["turn_id"].(string)
	if ev == "task_started" {
		p.turn = nil
		if hasID {
			p.turn = &tid
		}
		p.lastText = ""
		return nil
	}
	if ev == "task_complete" || ev == "turn_aborted" {
		if !hasID || p.turn == nil || tid != *p.turn {
			return nil
		}
		p.turn = nil
		text := relayString(payload["last_agent_message"])
		if strings.TrimSpace(text) == "" {
			text = p.lastText
		}
		text = strings.TrimSpace(text)
		p.lastText = ""
		if ev == "task_complete" && text != "" {
			return []RelayEvent{{Kind: "final", Text: text}}
		}
		return nil
	}
	if p.turn == nil || (hasID && tid != *p.turn) {
		return nil
	}
	folded := transcript.Fold(transcript.ProviderCodex, []any{v}, transcript.FoldOpts{})
	out := []RelayEvent{}
	texts := []string{}
	for _, turn := range folded.Turns {
		if turn.Turn.Role != transcript.RoleAssistant {
			continue
		}
		for _, b := range turn.Turn.Blocks {
			switch b.Kind {
			case "text":
				texts = append(texts, b.MD)
			case "tool_call":
				out = append(out, RelayEvent{Kind: "tool", Name: b.Name, Display: redactSecrets(b.Title, false)})
			}
		}
	}
	if len(texts) > 0 {
		p.lastText = strings.Join(texts, "\n")
	}
	return out
}
func relayClaude(v map[string]any, home string) *RelayEvent {
	msg := relayObject(v["message"])
	if msg["role"] != "assistant" {
		return nil
	}
	content, ok := msg["content"].([]any)
	if !ok {
		return nil
	}
	if msg["stop_reason"] == "end_turn" {
		parts := []string{}
		for _, b := range content {
			b := relayObject(b)
			if b["type"] == "text" {
				if s := relayString(b["text"]); s != "" {
					parts = append(parts, s)
				}
			}
		}
		text := strings.TrimSpace(strings.Join(parts, "\n"))
		if text != "" {
			return &RelayEvent{Kind: "final", Text: text}
		}
		return nil
	}
	for _, b := range content {
		b := relayObject(b)
		if b["type"] != "tool_use" {
			continue
		}
		name, ok := b["name"].(string)
		if !ok {
			name = "unknown_tool"
		}
		rawInput := b["input"]
		input := relayObject(rawInput)
		emoji, label := relayEmoji(name)
		if name == "Bash" {
			if cmd, ok := input["command"].(string); ok {
				code := relayTerminalPreview(redactSecrets(cmd, false), home)
				return &RelayEvent{Kind: "tool", Name: name, Display: emoji + " " + label, Code: &code}
			}
		}
		summary := redactSecrets(relaySummary(name, rawInput, home), false)
		return &RelayEvent{Kind: "tool", Name: name, Display: emoji + " " + label + ": " + relayClip(summary, 70)}
	}
	return nil
}
func relayPrefix(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n])
	}
	return s
}
func relayClip(s string, n int) string {
	p := relayPrefix(s, n)
	if len(p) < len(s) {
		return p + "…"
	}
	return p
}
func relayAbbreviateHome(s, home string) string {
	if home == "" {
		return s
	}
	if s == home {
		return "~"
	}
	return strings.ReplaceAll(s, home+"/", "~/")
}
func relayLines(s string) []string {
	if s == "" {
		return nil
	}
	out := strings.Split(s, "\n")
	ended := strings.HasSuffix(s, "\n")
	if ended {
		out = out[:len(out)-1]
	}
	for i := range out {
		if i < len(out)-1 || ended {
			out[i] = strings.TrimSuffix(out[i], "\r")
		}
	}
	return out
}
func relayTerminalPreview(cmd, home string) string {
	lines := relayLines(relayAbbreviateHome(strings.TrimSpace(cmd), home))
	truncated := len(lines) > 8
	if truncated {
		lines = lines[:8]
	}
	out := strings.Join(lines, "\n")
	if len([]rune(out)) > 500 {
		out = relayPrefix(out, 500)
		truncated = true
	}
	if truncated {
		out += "…"
	}
	return out
}
func relayEmoji(name string) (string, string) {
	switch name {
	case "Read", "Glob":
		return "📖", "read"
	case "Write":
		return "✍️", "write"
	case "Edit", "MultiEdit":
		return "✏️", "edit"
	case "Bash", "KillShell":
		return "💻", "terminal"
	case "Grep":
		return "🔍", "search"
	case "WebSearch", "WebFetch":
		return "🌐", "web"
	case "Task":
		return "🤖", "agent"
	case "TodoWrite":
		return "📝", "plan"
	}
	if rest, ok := strings.CutPrefix(name, "mcp__"); ok {
		parts := strings.Split(rest, "__")
		return "⚙️", parts[len(parts)-1] + " (mcp)"
	}
	return "🔧", name
}
func relaySummary(name string, rawInput any, home string) string {
	input := relayObject(rawInput)
	get := func(key, fallback string) string {
		if s, ok := input[key].(string); ok {
			return s
		}
		return fallback
	}
	switch name {
	case "Bash", "KillShell":
		return "$ " + relayAbbreviateHome(strings.TrimSpace(get("command", "")), home)
	case "Read", "Write", "Edit", "MultiEdit":
		return relayAbbreviateHome(get("file_path", "?"), home)
	case "Glob":
		return relayAbbreviateHome(get("pattern", "?"), home)
	case "Grep":
		p := get("pattern", "?")
		path := get("path", "")
		if path != "" {
			p += " in " + relayAbbreviateHome(path, home)
		}
		return p
	case "WebSearch":
		return get("query", "?")
	case "WebFetch":
		return get("url", "?")
	case "Task":
		return get("description", "sub-agent")
	case "TodoWrite":
		return "update todos"
	}
	if strings.HasPrefix(name, "mcp__") {
		if obj, ok := rawInput.(*orderedjson.Object); ok {
			first := ""
			isString := false
			obj.Range(func(_ string, value any) bool { first, isString = value.(string); return false })
			if isString {
				return first
			}
		}
	}

	return name
}

type relayLine struct {
	Offset uint64
	Text   string
}

func relayCompleteLines(buf []byte, start uint64) (uint64, []relayLine) {
	last := bytes.LastIndexByte(buf, '\n')
	if last < 0 {
		return 0, nil
	}
	out := []relayLine{}
	pos := start
	for _, raw := range bytes.Split(buf[:last], []byte{'\n'}) {
		offset := pos
		pos += uint64(len(raw) + 1)
		if utf8.Valid(raw) {
			line := strings.TrimSpace(string(raw))
			if line != "" {
				out = append(out, relayLine{offset, line})
			}
		}
	}
	return uint64(last + 1), out
}
func relayTimestamp(line string) *chronotime.Time {
	m := relayObject(transcript.ParseLine(strings.TrimSpace(line)))
	s, ok := m["timestamp"].(string)
	if !ok {
		return nil
	}
	t, e := chronotime.ParseRFC3339(s)
	if e != nil {
		return nil
	}
	return &t
}
func relayAtOrAfter(line string, since *chronotime.Time) bool {
	if since == nil {
		return true
	}
	t := relayTimestamp(line)
	return t != nil && !t.Before(*since)
}
func relayHistoryStart(path string, end uint64, since chronotime.Time) uint64 {
	f, e := os.Open(path)
	if e != nil {
		return 0
	}
	defer f.Close()
	hi := end
	// Use the existing source Chrono arithmetic: retaining leap nanoseconds
	// while subtracting Unix seconds invents a different leap timestamp.
	margin, _ := chronotime.DeltaSeconds(-120)
	cutoff, e := since.CheckedAdd(margin)
	if e != nil {
		return 0
	}
	for hi > 0 {
		lo := uint64(0)
		if hi > 256*1024 {
			lo = hi - 256*1024
		}
		buf := make([]byte, hi-lo)
		n, e := f.ReadAt(buf, int64(lo))
		if e != nil && e != io.EOF {
			return 0
		}
		buf = buf[:n]
		first := 0
		if lo > 0 {
			nl := bytes.IndexByte(buf, '\n')
			if nl < 0 {
				hi = lo
				continue
			}
			first = nl + 1
		}
		for _, raw := range bytes.Split(buf[first:], []byte{'\n'}) {
			if utf8.Valid(raw) {
				if ts := relayTimestamp(string(raw)); ts != nil && ts.Before(cutoff) {
					return lo + uint64(first)
				}
			}
		}
		if lo == 0 {
			break
		}
		next := lo + uint64(first)
		if next > hi-1 {
			next = hi - 1
		}
		if next < lo {
			next = lo
		}
		hi = next
	}
	return 0
}

type relayCadence struct{ active, idleMax time.Duration }

func (c relayCadence) delay(active bool, idle uint32) time.Duration {
	if active {
		return c.active
	}
	if idle > 8 {
		idle = 8
	}
	d := c.active * time.Duration(uint64(1)<<idle)
	if d > c.idleMax {
		return c.idleMax
	}
	return d
}

// relayActivity is an owned latest-value signal. Publishing never blocks a
// transcript reader; each subscriber receives wakeups through its own channel.
type relayActivity struct {
	value   func() bool
	changed <-chan struct{}
}

func relayTail(ctx context.Context, path string, since *chronotime.Time, provider, home string, active *relayActivity, onEvent func(RelayEvent), cadence relayCadence, polls *atomic.Uint64) {
	parser := newRelayParser(provider, home)
	var historyEnd, offset uint64
	if since != nil {
		if st, e := os.Stat(path); e == nil {
			historyEnd = uint64(st.Size())
		}
		if historyEnd > 0 {
			offset = relayHistoryStart(path, historyEnd, *since)
		}
	}
	var f *os.File
	defer func() {
		if f != nil {
			f.Close()
		}
	}()
	var idle uint32
	for ctx.Err() == nil {
		if polls != nil {
			polls.Add(1)
		}
		got := false
		if f == nil {
			f, _ = os.Open(path)
		}
		if f != nil {
			st, e := f.Stat()
			if e != nil {
				f.Close()
				f = nil
			} else if uint64(st.Size()) < offset {
				f.Close()
				f = nil
				offset = 0
				parser = newRelayParser(provider, home)
			} else if uint64(st.Size()) > offset {
				if _, e = f.Seek(int64(offset), io.SeekStart); e != nil {
					f.Close()
					f = nil
				} else if buf, e := io.ReadAll(f); e != nil {
					f.Close()
					f = nil
				} else if len(buf) > 0 {
					got = true
					n, lines := relayCompleteLines(buf, offset)
					offset += n
					for _, l := range lines {
						if l.Offset < historyEnd && !relayAtOrAfter(l.Text, since) {
							continue
						}
						for _, evt := range parser.parse(l.Text) {
							if ctx.Err() != nil {
								return
							}
							onEvent(evt)
						}
					}
				}
			}
		}
		if got {
			idle = 0
		} else if idle < ^uint32(0) {
			idle++
		}
		delay := cadence.active
		var changed <-chan struct{}
		if active != nil {
			delay = cadence.delay(active.value(), idle)
			changed = active.changed
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-changed:
			timer.Stop()
			idle = 0
		case <-timer.C:
		}
	}
}
