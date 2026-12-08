package tailer

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"otto/internal/sessionsrepo"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceStreamingPassesReuseAttribution(t *testing.T) {
	tr, _, sessions, home := driverFixture(t)
	ctx := context.Background()
	generation := uint64(0)
	tr.opts.Generation = func() uint64 { return generation }
	known := "known"
	sessions.rows = []sessionsrepo.UsageAttrRow{{ID: "otto-known", WorkspaceID: "w", Provider: "claude", ProviderSessionID: &known}}
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	n := 0
	appendRecord := func(stem string) string {
		n++
		path := filepath.Join(home, ".claude/projects/-p/"+stem+".jsonl")
		body, _ := os.ReadFile(path)
		writeTranscript(t, path, string(body)+assistantRecord(strings.Repeat("m", n), 1, true))
		return path
	}
	for i := 0; i < 10; i++ {
		if err := tr.ScanPaths(ctx, []string{appendRecord("known"), appendRecord("external")}); err != nil {
			t.Fatal(err)
		}
	}
	if sessions.reads != 1 || tr.lookup(ctx, "", "known").session != "otto-known" {
		t.Fatalf("reads=%d", sessions.reads)
	}
	late := "late"
	sessions.rows = append(sessions.rows, sessionsrepo.UsageAttrRow{ID: "otto-late", WorkspaceID: "w", Provider: "claude", ProviderSessionID: &late})
	generation++
	if err := tr.ScanPaths(ctx, []string{appendRecord("late"), appendRecord("external")}); err != nil {
		t.Fatal(err)
	}
	if sessions.reads != 2 || tr.lookup(ctx, "", "late").session != "otto-late" {
		t.Fatal(sessions.reads)
	}
	if err := tr.ScanPaths(ctx, []string{appendRecord("external")}); err != nil {
		t.Fatal(err)
	}
	if sessions.reads != 2 {
		t.Fatal("external requery")
	}
	tr.attrBuilt = tr.now().Add(-AttributionTTL)
	if err := tr.ScanPaths(ctx, []string{appendRecord("known")}); err != nil {
		t.Fatal(err)
	}
	if sessions.reads != 3 {
		t.Fatal("TTL", sessions.reads)
	}
}
func TestSourceReadLastCodexUsageFindsNewestSnapshot(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	old := `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":100,"cached_input_tokens":80,"output_tokens":5}}}}`
	newer := `{"type":"event_msg","payload":{"type":"token_count","info":{"total_token_usage":{"input_tokens":160,"cached_input_tokens":120,"output_tokens":9,"reasoning_output_tokens":4}}}}`
	writeTranscript(t, path, old+"\n"+strings.Repeat("tool output\n", 60000)+newer+"\n")
	got := readLastCodexUsage(path, "gpt-5-codex")
	if got == nil || got.Input != 40 || got.CacheRead != 120 || got.Output != 9 {
		t.Fatalf("%+v", got)
	}
}
func TestSourceGrokHistoryBackfillsOnceWithCacheAndOriginalTime(t *testing.T) {
	tr, sink, _, home := driverFixture(t)
	ctx := context.Background()
	record := `{"timestamp":1785585600,"params":{"sessionId":"provider-grok","_meta":{"eventId":"event-1","agentTimestampMs":1785585600000},"update":{"sessionUpdate":"turn_completed","usage":{"modelUsage":{"grok-model":{"inputTokens":100,"outputTokens":20,"cachedReadTokens":80,"reasoningTokens":5,"costUsdTicks":1000000000}}}}}}` + "\n"
	path := filepath.Join(home, ".grok/sessions/project/provider-grok/updates.jsonl")
	writeTranscript(t, path, record+record)
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 {
		t.Fatal(sink.events)
	}
	e := sink.events[0]
	if e.Provider != "grok" || e.InputTokens != 20 || e.CacheReadTokens != 80 || e.OutputTokens != 20 || e.TS == nil || *e.TS != "2026-08-01T12:00:00.000Z" || e.CostUSD != 0.1 {
		t.Fatalf("%+v", e)
	}
	restarted := New(tr.opts)
	if err := restarted.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restarted.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 {
		t.Fatal("replayed historical Grok")
	}
}
func TestSourceCodexAccountsAndCodexHomeAreListed(t *testing.T) {
	tr, _, _, _ := driverFixture(t)
	codexHome := filepath.Join(t.TempDir(), "codex-home")
	tr.opts.RootsEnv = transcript.RootsEnv{CodexHome: &codexHome}
	a := filepath.Join(tr.opts.DataDir, "provider-accounts/acct/sessions/2026/10/23/rollout-x.jsonl")
	b := filepath.Join(codexHome, "sessions/2026/10/23/rollout-y.jsonl")
	writeTranscript(t, a, "{}\n")
	writeTranscript(t, b, "{}\n")
	_, got := tr.listFiles()
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	found := map[string]bool{}
	for _, f := range got {
		found[f.Path] = true
	}
	if !found[a] || !found[b] {
		t.Fatal(got)
	}
}
func TestSourceCustomClaudeBackfillKeepsProviderIdentity(t *testing.T) {
	tr, sink, _, home := driverFixture(t)
	ctx := context.Background()
	custom := filepath.Join(home, ".claude-work/projects/repo/work.jsonl")
	legacy := filepath.Join(home, ".claude/projects/repo/legacy.jsonl")
	writeTranscript(t, custom, assistantRecord("work", 20, true))
	writeTranscript(t, legacy, assistantRecord("legacy", 20, true))
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].Provider != "claude-work" || sink.events[0].TS == nil || *sink.events[0].TS != "2026-10-03T10:00:00Z" {
		t.Fatal(sink.events)
	}
	restart := New(tr.opts)
	if err := restart.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restart.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 {
		t.Fatal("replayed custom or legacy")
	}
}
func tokenRecord(input, cached, output uint64) string {
	raw, _ := json.Marshal(map[string]any{"type": "event_msg", "timestamp": "2026-10-17T23:59:59Z", "payload": map[string]any{"type": "token_count", "info": map[string]any{"total_token_usage": map[string]any{"input_tokens": input, "cached_input_tokens": cached, "output_tokens": output}}}})
	return string(raw) + "\n"
}
func TestSourceCodexExactIdentityTimestampModelAndRestartDelta(t *testing.T) {
	tr, sink, sessions, _ := driverFixture(t)
	ctx := context.Background()
	a, b := "provider-a", "provider-b"
	sessions.rows = []sessionsrepo.UsageAttrRow{{ID: "a", WorkspaceID: "w", Provider: "codex", ProviderSessionID: &a}, {ID: "b", WorkspaceID: "w", Provider: "codex", ProviderSessionID: &b}}
	if tr.lookup(ctx, "codex", a).session != "a" || tr.lookup(ctx, "codex", b).session != "b" || tr.lookup(ctx, "codex", "external-shared-cwd") != nil {
		t.Fatal("identity/cwd")
	}
	path := filepath.Join(t.TempDir(), "rollout-provider-a.jsonl")
	body := `{"type":"session_meta","payload":{"id":"provider-a","cwd":"/shared"}}` + "\n" + `{"type":"turn_context","payload":{"model":"model-one"}}` + "\n" + tokenRecord(100, 80, 10) + `{"type":"turn_context","payload":{"model":"model-two"}}` + "\n" + tokenRecord(160, 120, 20)
	writeTranscript(t, path, body)
	if err := tr.tailCodex(ctx, File{path, uint64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if len(tr.pending) != 2 || tr.pending[0].SessionID != "a" || tr.pending[0].Model != "model-one" || tr.pending[1].Model != "model-two" || tr.pending[1].InputTokens != 20 || *tr.pending[1].TS != "2026-10-17T23:59:59Z" {
		t.Fatal(tr.pending)
	}
	if err := tr.persist(ctx); err != nil {
		t.Fatal(err)
	}
	restart := New(tr.opts)
	if err := restart.restore(sink.checkpoint); err != nil {
		t.Fatal(err)
	}
	if err := restart.tailCodex(ctx, File{path, uint64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if len(restart.pending) != 0 {
		t.Fatal("replay")
	}
	body += tokenRecord(200, 160, 30)
	writeTranscript(t, path, body)
	if err := restart.tailCodex(ctx, File{path, uint64(len(body))}); err != nil {
		t.Fatal(err)
	}
	if len(restart.pending) != 1 {
		t.Fatal(restart.pending)
	}
	e := restart.pending[0]
	if e.Model != "model-two" || e.InputTokens != 0 || e.OutputTokens != 10 || e.CacheReadTokens != 40 {
		t.Fatal(e)
	}
}
func TestSourceCheckpointPreservesSeenFIFOAndLateCorrection(t *testing.T) {
	path := filepath.Join(t.TempDir(), "never-written")
	seen := transcript.LoadSeenKeys(path, 2)
	seen.Insert("old")
	seen.Insert("response:r")
	seen.Insert("other")
	restored := transcript.LoadSeenKeys(path, 2)
	if err := restored.RestoreCheckpoint(seen.Checkpoint()); err != nil {
		t.Fatal(err)
	}
	if restored.Contains("old") || !restored.Contains("response:r") {
		t.Fatal("FIFO")
	}
	folder := transcript.NewResponseFolder(4)
	first := transcript.ParseClaudeLine(assistantRecord("response", 100, true))
	folder.Remember("response:r", *first)
	raw, _ := json.Marshal(folder)
	folder = transcript.NewResponseFolder(4)
	if err := json.Unmarshal(raw, folder); err != nil {
		t.Fatal(err)
	}
	out := []transcript.ClaudeLine{}
	var held *transcript.HeldResponse
	folder.Push(&held, *transcript.ParseClaudeLine(assistantRecord("response", 150, true)), 100, restored, &out)
	if len(out) != 1 || out[0].Usage.Output != 50 {
		t.Fatal(out)
	}
}
func TestSourceAGYDriverBackfillRestartAndGrowth(t *testing.T) {
	tr, sink, sessions, home := driverFixture(t)
	ctx := context.Background()
	path := filepath.Join(home, ".gemini/antigravity-cli/conversations/conversation.db")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	db := providerDB(t, path)
	defer db.Close()
	if _, err := db.Exec("INSERT INTO steps VALUES(1,?)", agyStep(20)); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO trajectory_metadata_blob VALUES(?)", message(5, []byte("parent"))); err != nil {
		t.Fatal(err)
	}
	parent := "parent"
	sessions.rows = []sessionsrepo.UsageAttrRow{{ID: "otto", WorkspaceID: "w", Provider: "agy", ProviderSessionID: &parent}}
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].SessionID != "otto" || sink.events[0].InputTokens != 100 || sink.events[0].CacheReadTokens != 400 || sink.events[0].OutputTokens != 20 {
		t.Fatal(sink.events)
	}
	restart := New(tr.opts)
	if err := restart.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restart.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 {
		t.Fatal("AGY replay")
	}
	if _, err := db.Exec("UPDATE steps SET metadata=? WHERE idx=1", agyStep(30)); err != nil {
		t.Fatal(err)
	}
	if err := restart.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 || sink.events[1].OutputTokens != 10 {
		t.Fatal(sink.events)
	}
	// A broken Grok root cannot prevent independent AGY ingestion.
	writeTranscript(t, filepath.Join(t.TempDir(), "grok-file"), "x")
	restart.grokRoot = filepath.Join(t.TempDir(), "missing")
	if err := restart.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestSourceCodexModelStopsAtInvalidUTF8Line(t *testing.T) {
	path := filepath.Join(t.TempDir(), "rollout.jsonl")
	body := `{"type":"turn_context","payload":{"model":"before"}}` + "\n\xff\n" + `{"type":"turn_context","payload":{"model":"after"}}` + "\n"
	writeTranscript(t, path, body)
	got := readCodexModel(path, uint64(len(body)))
	if got == nil || *got != "before" {
		t.Fatal(got)
	}
}

func TestSourceRealisticIdleTreeHasFlatWorkCounters(t *testing.T) {
	tr, _, sessions, home := driverFixture(t)
	ctx := context.Background()
	for p := 0; p < 100; p++ {
		for f := 0; f < 20; f++ {
			writeTranscript(t, filepath.Join(home, ".claude/projects", fmt.Sprintf("-p%d/s%d.jsonl", p, f)), "{}\n")
		}
	}
	for f := 0; f < 1400; f++ {
		writeTranscript(t, filepath.Join(home, ".codex/sessions/2026/10/03", fmt.Sprintf("rollout-%d.jsonl", f)), "{}\n")
	}
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	for p := 0; p < 10; p++ {
		writeTranscript(t, filepath.Join(home, ".claude/projects", fmt.Sprintf("-p%d/s0.jsonl", p)), "{}\n{\"type\":\"assist")
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	first := tr.Stats()
	if first.RangeReads != 10 || sessions.reads != 0 {
		t.Fatal(first, sessions.reads)
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tr.ScanPaths(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if tr.Stats().RangeReads != first.RangeReads || sessions.reads != 0 {
		t.Fatal("idle work", tr.Stats(), sessions.reads)
	}
	path := filepath.Join(home, ".claude/projects/-p50/s3.jsonl")
	writeTranscript(t, path, "{}\n"+assistantRecord("m1", 7, true))
	if err := tr.ScanPaths(ctx, []string{path}); err != nil {
		t.Fatal(err)
	}
	if tr.Stats().RangeReads != 11 || sessions.reads != 1 || !tr.seen.Contains("m1:r") {
		t.Fatal(tr.Stats(), sessions.reads)
	}
	md, _ := os.Stat(path)
	if c := tr.cursors.Get(path); c == nil || *c != uint64(md.Size()) {
		t.Fatal(c)
	}
}
func TestLegacyCursorFilesAreImportedWithoutBeingAdvanced(t *testing.T) {
	tr, _, _, home := driverFixture(t)
	ctx := context.Background()
	path := filepath.Join(home, ".claude/projects/-p/s.jsonl")
	writeTranscript(t, path, "{}\n")
	if err := os.MkdirAll(tr.opts.DataDir, 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]uint64{path: 3})
	legacy := filepath.Join(tr.opts.DataDir, "usage_tailer.json")
	writeTranscript(t, legacy, string(raw))
	tr = New(tr.opts)
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, path, "{}\n"+assistantRecord("new", 7, true))
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(legacy)
	if err != nil || !bytes.Equal(after, raw) {
		t.Fatalf("legacy advanced: %s %v", after, err)
	}
	if _, err := os.Stat(legacy + ".log"); !os.IsNotExist(err) {
		t.Fatal("created legacy cursor journal", err)
	}
}
