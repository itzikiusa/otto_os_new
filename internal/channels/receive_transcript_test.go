package channels

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func relayTool(t *testing.T, name string, input any) RelayEvent {
	t.Helper()
	raw, e := json.Marshal(map[string]any{"message": map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "tool_use", "name": name, "input": input}}}})
	if e != nil {
		t.Fatal(e)
	}
	out := newRelayParser("claude", "/Users/otto-dev").parse(string(raw))
	if len(out) != 1 {
		t.Fatal(out)
	}
	return out[0]
}
func TestSourceRelayHomeAbbreviation(t *testing.T) {
	for _, tc := range [][3]string{{"/Users/otto-dev/.hermes/cache/doc.md", "/Users/otto-dev", "~/.hermes/cache/doc.md"}, {"/Users/otto-dev", "/Users/otto-dev", "~"}, {"/etc/hosts", "/Users/otto-dev", "/etc/hosts"}, {"/Users/otto-dev/x", "", "/Users/otto-dev/x"}, {"/Users/otto-dev2/secret", "/Users/otto-dev", "/Users/otto-dev2/secret"}, {"cp /Users/otto-dev/a.txt /Users/otto-dev/b.txt", "/Users/otto-dev", "cp ~/a.txt ~/b.txt"}} {
		if g := relayAbbreviateHome(tc[0], tc[1]); g != tc[2] {
			t.Error(g, tc[2])
		}
	}
}
func TestSourceRelayReadBashAndNonpathTools(t *testing.T) {
	if g := relayTool(t, "Read", map[string]any{"file_path": "/Users/otto-dev/.hermes/x.md"}); g.Name != "Read" || g.Display != "📖 read: ~/.hermes/x.md" || g.Code != nil {
		t.Fatal(g)
	}
	g := relayTool(t, "Bash", map[string]any{"command": "python /Users/otto-dev/.hermes/support.py --flag"})
	if g.Name != "Bash" || g.Display != "💻 terminal" || g.Code == nil || *g.Code != "python ~/.hermes/support.py --flag" {
		t.Fatal(g)
	}
	if g := relayTool(t, "WebSearch", map[string]any{"query": "rust tokio select"}); g.Display != "🌐 web: rust tokio select" || g.Code != nil {
		t.Fatal(g)
	}
	lines := []string{}
	for i := 0; i < 40; i++ {
		lines = append(lines, fmt.Sprintf("echo line %d", i))
	}
	p := relayTerminalPreview(strings.Join(lines, "\n"), "")
	if !strings.HasSuffix(p, "…") || len(strings.Split(p, "\n")) > 9 || !strings.Contains(p, "echo line 0") || strings.Contains(p, "echo line 39") {
		t.Fatal(p)
	}
}
func TestSourceRelayCompleteLinesAndFinal(t *testing.T) {
	n, l := relayCompleteLines([]byte("{\"a\":1}\n\n{\"b\":2}\n{\"c\":"), 100)
	if n != 17 || !reflect.DeepEqual(l, []relayLine{{100, `{"a":1}`}, {109, `{"b":2}`}}) {
		t.Fatal(n, l)
	}
	n, l = relayCompleteLines([]byte(`{"half`), 0)
	if n != 0 || len(l) != 0 {
		t.Fatal(n, l)
	}
	out := newRelayParser("claude", "").parse(`{"message":{"role":"assistant","stop_reason":"end_turn","content":[{"type":"text","text":"all done"}]}}`)
	if len(out) != 1 || out[0].Kind != "final" || out[0].Text != "all done" {
		t.Fatal(out)
	}
}
func TestSourceRelayCodexCompletionAndAbort(t *testing.T) {
	p := newRelayParser("codex", "")
	for _, s := range []string{`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`, `{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"a1","content":[{"type":"Text","text":"Answer"}]}}}`} {
		if out := p.parse(s); len(out) != 0 {
			t.Fatal(out)
		}
	}
	s := `{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`
	out := p.parse(s)
	if len(out) != 1 || out[0].Text != "Answer" {
		t.Fatal(out)
	}
	if out = p.parse(s); len(out) != 0 {
		t.Fatal(out)
	}
	p.parse(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"abort"}}`)
	p.parse(`{"type":"event_msg","payload":{"type":"agent_message","message":"Do not deliver"}}`)
	if out = p.parse(`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"abort"}}`); len(out) != 0 {
		t.Fatal(out)
	}
	if out = p.parse(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"abort"}}`); len(out) != 0 {
		t.Fatal(out)
	}
}
func TestSourceRelayTimestampsAndHistory(t *testing.T) {
	since, e := chronotime.ParseRFC3339("2026-09-07T10:59:22Z")
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		s   string
		yes bool
	}{{`{"timestamp":"2026-09-07T10:51:00.123Z"}`, false}, {`{"timestamp":"2026-09-07T10:59:25.000Z"}`, true}, {`{"message":{}}`, false}} {
		if relayAtOrAfter(tc.s, &since) != tc.yes {
			t.Fatal(tc)
		}
	}
	if !relayAtOrAfter(`{"old":true}`, nil) {
		t.Fatal("nil cutoff")
	}
	path := filepath.Join(t.TempDir(), "t.jsonl")
	old := `{"timestamp":"2026-09-07T09:00:00Z","pad":"` + strings.Repeat("x", 200) + `"}` + "\n"
	body := strings.Repeat(old, 4000)
	recent := len(body)
	body += `{"timestamp":"2026-09-07T10:59:25Z"}` + "\n"
	if e = os.WriteFile(path, []byte(body), 0600); e != nil {
		t.Fatal(e)
	}
	start := relayHistoryStart(path, uint64(len(body)), since)
	if start == 0 || start > uint64(recent) || body[start-1] != '\n' {
		t.Fatal(start)
	}
	for _, line := range strings.Split(body[:start], "\n") {
		if relayAtOrAfter(line, &since) {
			t.Fatal("skipped recent")
		}
	}
}
func TestSourceRelayAdaptivePartialAppend(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	if e := os.WriteFile(path, []byte("{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_started\",\"turn_id\":\"t\"}}\n{\"type\":\"event_msg\",\"payload\":{\"type\":\"task_complete\",\"turn_id\":\"t\",\"last_agent_message\":\"done\"}}"), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan RelayEvent, 3)
	done := make(chan struct{})
	go func() {
		defer close(done)
		relayTail(ctx, path, nil, "codex", "", nil, func(e RelayEvent) { events <- e }, relayCadence{10 * time.Millisecond, 20 * time.Millisecond}, nil)
	}()
	select {
	case e := <-events:
		t.Fatal("partial", e)
	case <-time.After(80 * time.Millisecond):
	}
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	_, e = f.WriteString("\n")
	f.Close()
	if e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-events:
		if e.Kind != "final" || e.Text != "done" {
			t.Fatal(e)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no final")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("tail did not join")
	}
}
