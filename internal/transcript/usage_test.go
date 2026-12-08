package transcript

import (
	"testing"
)

func TestUsageParsersPreserveSourceBucketsAndLeniency(t *testing.T) {
	line := `{"type":"assistant","requestId":"r","timestamp":"ts","unknown":"\ud800","message":{"id":"m","model":"claude","usage":{"input_tokens":10,"output_tokens":5,"cache_read_input_tokens":2,"cache_creation_input_tokens":3},"stop_reason":"end_turn"}}`
	got := ParseClaudeLine(line)
	if got == nil || got.Usage.Input != 10 || got.Usage.Output != 5 || *got.DedupKey != "m:r" || !got.Complete {
		t.Fatal(got)
	}
	for _, bad := range []string{`{"type":"assistant","type":"assistant","message":{"usage":{}}}`, `{"type":"assistant","message":{"model":"\ud800","usage":{}}}`, `{"type":"assistant","message":3}`, `{"type":"user","message":{"usage":{}}}`} {
		if got := ParseClaudeLine(bad); got != nil {
			t.Fatal(bad, got)
		}
	}
	got = ParseClaudeLine(`{"type":"assistant","message":{"id":3,"model":false,"usage":{"input_tokens":"9","output_tokens":{"ignored":"\ud800"},"cache_read_input_tokens":1.0},"stop_reason":false}}`)
	if got == nil || got.DedupKey != nil || got.Usage.Input != 0 || got.Usage.Output != 0 || got.Usage.CacheRead != 0 || !got.Complete {
		t.Fatal(got)
	}
	codex := ParseCodexLine(`{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":60,"output_tokens":10,"reasoning_output_tokens":7}}}}`, "model")
	if codex == nil || codex.Input != 40 || codex.CacheRead != 60 || codex.Output != 10 || codex.CacheWrite != 0 {
		t.Fatal(codex)
	}
	meta := ParseCodexSessionMeta(`{"type":"session_meta","id":"fallback","payload":{"id":null,"cwd":"/repo","model":{"name":"","slug":"codex"}}}`)
	if meta == nil || meta.SessionID != nil || *meta.Model != "codex" {
		t.Fatal(meta)
	}
}
func TestFrozenCursorAndCodexCountersRetainReplaySemantics(t *testing.T) {
	cursor := LoadCursorStore("testdata/fixtures/usage/usage_tailer.json")
	if cursor.Len() != 3 {
		t.Fatal(cursor.Len())
	}
	counters := LoadCodexCounterStore("testdata/fixtures/usage/usage_tailer_codex_totals.json", 20000)
	if counters.Len() != 2 {
		t.Fatal(counters.Len())
	}
	same := ParsedUsage{Model: "codex", Input: 388626, Output: 29485, CacheRead: 6709120}
	id := "01a06d82-5bea-7761-9449-919b19eb5da5"
	if counters.Apply(id, same) != nil {
		t.Fatal("replayed baseline")
	}
	same.Input++
	if delta := counters.Apply(id, same); delta == nil || delta.Input != 1 {
		t.Fatal(delta)
	}
	same.Input = 1
	if counters.Apply(id, same) != nil {
		t.Fatal("regression reset baseline")
	}
}

func TestUsageWireNullsAndDuplicateCountersAreNotReinterpreted(t *testing.T) {
	line := ParseClaudeLine(`{"type":"assistant","requestId":null,"timestamp":null,"message":{"id":null,"model":null,"usage":{},"stop_reason":null}}`)
	if line == nil || line.DedupKey != nil || line.Timestamp != nil || line.Complete {
		t.Error(line)
	}
	if _, ok := parseCounterState([]byte(`{"counters":{"s":{"input":1,"input":2,"output":0,"cache_read":0,"cache_write":0}},"order":["s"]}`)); ok {
		t.Error("duplicate known counter accepted")
	}
	if _, ok := parseCounterState([]byte(`{"counters":{"s":{"input":1,"output":0,"cache_read":0,"cache_write":0,"unknown":"\ud800"}},"order":["s"]}`)); !ok {
		t.Error("ignored field validated as Value")
	}
}
