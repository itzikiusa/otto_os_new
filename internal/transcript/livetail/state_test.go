package livetail

import (
	"bytes"
	"encoding/json"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"unicode/utf8"
)

func TestRefoldPartialResumeMatchesWholeSourceFixture(t *testing.T) {
	raw, e := os.ReadFile("../testdata/fixtures/claude/01-basic-tools.jsonl")
	if e != nil {
		t.Fatal(e)
	}
	path := filepath.Join(t.TempDir(), "fixture.jsonl")
	cut := len(raw) / 3
	os.WriteFile(path, raw[:cut], 0600)
	st, e := refold(transcript.ProviderClaude, path, transcript.FoldOpts{})
	if e != nil {
		t.Fatal(e)
	}
	defer st.release()
	known := map[string]bool{}
	lv := &live{provider: transcript.ProviderClaude, path: path}
	for pos := cut; pos < len(raw); {
		end := pos + 37
		if end > len(raw) {
			end = len(raw)
		}
		f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0600)
		f.Write(raw[pos:end])
		f.Close()
		st.step(lv, func() transcript.FoldOpts { return transcript.FoldOpts{} }, known)
		pos = end
	}
	got := st.folder.Snapshot()
	want := transcript.FoldBytes(transcript.ProviderClaude, raw, transcript.FoldOpts{})
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("incremental differs: got records %d turns %d want %d/%d", got.RecordCount, len(got.Turns), want.RecordCount, len(want.Turns))
	}
}
func TestInitialAndGrowingBudgets(t *testing.T) {
	p := filepath.Join(t.TempDir(), "large.jsonl")
	f, _ := os.Create(p)
	f.Truncate(TailInputCap + 1)
	f.Close()
	if _, e := refold(transcript.ProviderClaude, p, transcript.FoldOpts{}); e == nil {
		t.Fatal("oversized initial admitted")
	}
	os.WriteFile(p, []byte("{}\n"), 0600)
	st, e := refold(transcript.ProviderClaude, p, transcript.FoldOpts{})
	if e != nil {
		t.Fatal(e)
	}
	defer st.release()
	f, _ = os.OpenFile(p, os.O_WRONLY, 0600)
	f.Truncate(TailInputCap + 1)
	f.Close()
	step := st.step(&live{provider: transcript.ProviderClaude, path: p}, func() transcript.FoldOpts { return transcript.FoldOpts{} }, map[string]bool{})
	if step == nil || !step.oversize || !st.retired {
		t.Fatal("growing source did not retire to refetch")
	}
}
func TestAggregateBudgetNoLeakedReservation(t *testing.T) {
	var total atomic.Uint64
	for range 4 {
		if !reserveTotal(&total, TailBytesCap) {
			t.Fatal("valid budget rejected")
		}
	}
	if reserveTotal(&total, 1) || total.Load() != TotalTailBytes {
		t.Fatal(total.Load())
	}
	b := tailBudget{total: &total}
	if b.reserve(TailBytesCap+1) == nil || total.Load() != TotalTailBytes {
		t.Fatal("tail cap mutated total")
	}
}

func TestLiveTrimKeepsFullFoldAndPrefersText(t *testing.T) {
	text := strings.Repeat("界", 30000)
	patch := "small diff"
	raw := json.RawMessage(transcript.SourceJSON(map[string]any{"blocks": []any{map[string]any{"kind": "tool_call", "id": "fixture-tool", "result": map[string]any{"text": text, "patch": patch, "truncated": false, "bytes": len(text)}}}}))
	original := append(json.RawMessage(nil), raw...)
	turns, size := trimOversized([]json.RawMessage{raw})
	if size > EventCap || !bytes.Equal(raw, original) {
		t.Fatal("trim mutated caller fold or remained oversized")
	}
	var v map[string]any
	json.Unmarshal(turns[0], &v)
	result := v["blocks"].([]any)[0].(map[string]any)["result"].(map[string]any)
	if result["patch"] != patch || result["elided"] != true || result["truncated"] != false || len(result["text"].(string)) > TrimText || !utf8.ValidString(result["text"].(string)) {
		t.Fatalf("trim result %+v", result)
	}
	small := []json.RawMessage{json.RawMessage(`{"blocks":[]}`)}
	got, _ := trimOversized(small)
	if !bytes.Equal(got[0], small[0]) {
		t.Fatal("small delta changed")
	}
}

func TestRefoldPanicReleasesReservedCharge(t *testing.T) {
	p := filepath.Join(t.TempDir(), "panic.jsonl")
	os.WriteFile(p, []byte("{\"type\":\"assistant\",\"message\":{\"id\":\"synthetic-request\",\"model\":\"claude-sonnet-4\",\"content\":[{\"type\":\"text\",\"text\":\"fixture\"}],\"usage\":{\"input_tokens\":1,\"output_tokens\":1}}}\n"), 0600)
	before := retained.Load()
	panicked := false
	func() {
		defer func() { panicked = recover() != nil }()
		refold(transcript.ProviderClaude, p, transcript.FoldOpts{Price: func(string, uint64, uint64, uint64, uint64) float64 { panic("synthetic fold callback panic") }})
	}()
	if !panicked {
		t.Fatal("fixture did not reach admitted fold")
	}
	if retained.Load() != before {
		t.Fatalf("panic leaked reserved bytes: before %d after %d", before, retained.Load())
	}
}
