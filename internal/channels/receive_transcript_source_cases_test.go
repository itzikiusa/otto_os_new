package channels

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/chronotime"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceRelayCodexOriginalTurnVectors(t *testing.T) {
	p := newRelayParser("codex", "")
	p.parse(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t1"}}`)
	p.parse(`{"type":"event_msg","payload":{"type":"item_completed","turn_id":"t1","item":{"type":"AgentMessage","id":"a1","content":[{"type":"Text","text":"Answer"}]}}}`)
	out := p.parse(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`)
	if len(out) != 1 || out[0].Text != "Answer" {
		t.Fatal(out)
	}
	if len(p.parse(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1"}}`)) != 0 {
		t.Fatal("duplicate")
	}
	p.parse(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"t2"}}`)
	if len(p.parse(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t1","last_agent_message":"stale"}}`)) != 0 {
		t.Fatal("stale")
	}
	out = p.parse(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"t2","last_agent_message":"Next"}}`)
	if len(out) != 1 || out[0].Text != "Next" {
		t.Fatal(out)
	}
	p.parse(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"old"}}`)
	if len(p.parse(`{"type":"event_msg","payload":{"type":"agent_message","message":"Old format answer"}}`)) != 0 {
		t.Fatal("intermediate")
	}
	out = p.parse(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"old"}}`)
	if len(out) != 1 || out[0].Text != "Old format answer" {
		t.Fatal(out)
	}
	p.parse(`{"type":"event_msg","payload":{"type":"task_started","turn_id":"abort"}}`)
	p.parse(`{"type":"event_msg","payload":{"type":"agent_message","message":"Do not deliver"}}`)
	if len(p.parse(`{"type":"event_msg","payload":{"type":"turn_aborted","turn_id":"abort"}}`)) != 0 || len(p.parse(`{"type":"event_msg","payload":{"type":"task_complete","turn_id":"abort"}}`)) != 0 {
		t.Fatal("aborted")
	}
}
func TestSourceRelayOriginalHistoryAndTimestampVectors(t *testing.T) {
	since, e := chronotime.ParseRFC3339("2026-09-12T10:00:00Z")
	if e != nil {
		t.Fatal(e)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "t.jsonl")
	var body strings.Builder
	pad := strings.Repeat("x", 200)
	for i := 0; i < 4000; i++ {
		fmt.Fprintf(&body, "{\"type\":\"assistant\",\"timestamp\":\"2026-09-12T09:00:%02dZ\",\"pad\":\"%s\"}\n", i%60, pad)
	}
	recent := body.Len()
	body.WriteString("{\"type\":\"assistant\",\"timestamp\":\"2026-09-12T09:59:30Z\"}\n{\"type\":\"assistant\",\"timestamp\":\"2026-09-12T10:00:05Z\"}\n")
	raw := body.String()
	if e = os.WriteFile(path, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	start := relayHistoryStart(path, uint64(len(raw)), since)
	if start == 0 || start > uint64(recent) || raw[start-1] != '\n' {
		t.Fatal(start)
	}
	for _, line := range relayLines(raw[:start]) {
		if relayAtOrAfter(line, &since) {
			t.Fatal("skipped current")
		}
	}
	noTS := strings.Repeat("{\"a\":1}\n", 50000)
	if e = os.WriteFile(path, []byte(noTS), 0600); e != nil {
		t.Fatal(e)
	}
	if relayHistoryStart(path, 50000*8, since) != 0 {
		t.Fatal("no timestamp offset")
	}
	huge := `{"pad":"` + strings.Repeat("y", 600000) + `"}` + "\n"
	if e = os.WriteFile(path, []byte(huge), 0600); e != nil {
		t.Fatal(e)
	}
	if relayHistoryStart(path, uint64(len(huge)), since) != 0 || relayHistoryStart(filepath.Join(dir, "none"), 10, since) != 0 {
		t.Fatal("huge/missing")
	}
	cutoff, e := chronotime.ParseRFC3339("2026-09-07T10:59:22Z")
	if e != nil {
		t.Fatal(e)
	}
	old, newer, none := `{"timestamp":"2026-09-07T10:51:00.123Z","message":{}}`, `{"timestamp":"2026-09-07T10:59:25.000Z","message":{}}`, `{"message":{}}`
	if relayAtOrAfter(old, &cutoff) || !relayAtOrAfter(newer, &cutoff) || relayAtOrAfter(none, &cutoff) || !relayAtOrAfter(old, nil) {
		t.Fatal("timestamp filter")
	}
}
func TestSourceRelayReattachSkipsHistoryWaitsWholeLines(t *testing.T) {
	path := filepath.Join(t.TempDir(), "t.jsonl")
	final := func(ts, text string) []byte {
		raw, _ := json.Marshal(map[string]any{"timestamp": ts, "message": map[string]any{"role": "assistant", "stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": text}}}})
		return raw
	}
	if e := os.WriteFile(path, append(final("2026-01-01T00:00:00Z", "old answer"), '\n'), 0600); e != nil {
		t.Fatal(e)
	}
	since := chronotime.Now()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	events := make(chan RelayEvent, 4)
	done := make(chan struct{})
	go func() {
		defer close(done)
		relayTail(ctx, path, &since, "claude", "", nil, func(e RelayEvent) { events <- e }, relayCadence{300 * time.Millisecond, 3 * time.Second}, nil)
	}()
	time.Sleep(400 * time.Millisecond)
	raw := final(time.Now().UTC().Format(time.RFC3339Nano), "new answer")
	f, e := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.Write(raw[:len(raw)/2]); e != nil {
		t.Fatal(e)
	}
	time.Sleep(500 * time.Millisecond)
	if _, e = f.Write(append(raw[len(raw)/2:], '\n')); e != nil {
		t.Fatal(e)
	}
	f.Close()
	select {
	case e := <-events:
		if e.Kind != "final" || e.Text != "new answer" {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("new final not emitted")
	}
	cancel()
	<-done
	select {
	case e := <-events:
		t.Fatal("old answer replayed", e)
	default:
	}
}
func TestSourceRelayIdleBackoffAndImmediateTurnWake(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idle.jsonl")
	if e := os.WriteFile(path, []byte("{}\n"), 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	wake := make(chan struct{}, 1)
	var active atomic.Bool
	polls := &atomic.Uint64{}
	done := make(chan struct{})
	go func() {
		defer close(done)
		relayTail(ctx, path, nil, "claude", "", &relayActivity{value: active.Load, changed: wake}, func(RelayEvent) {}, relayCadence{10 * time.Millisecond, 100 * time.Millisecond}, polls)
	}()
	time.Sleep(400 * time.Millisecond)
	before := polls.Load()
	time.Sleep(time.Second)
	idle := polls.Load() - before
	if idle > 12 {
		t.Fatalf("idle polled %d times", idle)
	}
	active.Store(true)
	wake <- struct{}{}
	before = polls.Load()
	time.Sleep(300 * time.Millisecond)
	busy := polls.Load() - before
	if busy < 10 {
		t.Fatalf("active polled %d times", busy)
	}
	cancel()
	<-done
}
