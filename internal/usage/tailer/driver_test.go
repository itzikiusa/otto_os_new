package tailer

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"otto/internal/sessionsrepo"
	"otto/internal/usage/model"
	"otto/internal/usage/reportmodel"
)

type memorySink struct {
	checkpoint json.RawMessage
	events     []model.Event
	commits    int
	fail       bool
	status     reportmodel.TailerStatus
}

func (s *memorySink) IngestionCheckpoint(context.Context) (json.RawMessage, error) {
	return append(json.RawMessage(nil), s.checkpoint...), nil
}
func (s *memorySink) CommitIngestion(_ context.Context, checkpoint json.RawMessage, events []model.Event) error {
	s.commits++
	if s.fail {
		return errors.New("usage ingestion journal: fixture unavailable")
	}
	s.checkpoint = append(s.checkpoint[:0], checkpoint...)
	s.events = append(s.events, events...)
	return nil
}
func (s *memorySink) SetTailerStatus(status reportmodel.TailerStatus) { s.status = status }

type attributionRows struct {
	rows  []sessionsrepo.UsageAttrRow
	reads int
}

func (s *attributionRows) ListUsageAttribution(context.Context) ([]sessionsrepo.UsageAttrRow, error) {
	s.reads++
	return s.rows, nil
}
func driverFixture(t *testing.T) (*UsageTailer, *memorySink, *attributionRows, string) {
	t.Helper()
	root := t.TempDir()
	home := filepath.Join(root, "home")
	data := filepath.Join(root, "data")
	sink := &memorySink{}
	sessions := &attributionRows{}
	tailer := New(Options{Sink: sink, Sessions: sessions, Home: home, DataDir: data, Generation: func() uint64 { return 0 }})
	return tailer, sink, sessions, home
}
func writeTranscript(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
}
func assistantRecord(id string, output uint64, complete bool) string {
	stop := any(nil)
	if complete {
		stop = "end_turn"
	}
	raw, _ := json.Marshal(map[string]any{"type": "assistant", "timestamp": "2026-10-03T10:00:00Z", "requestId": "r", "message": map[string]any{"id": id, "model": "claude-opus-4-1", "stop_reason": stop, "usage": map[string]any{"input_tokens": 1, "output_tokens": output}}})
	return string(raw) + "\n"
}

func TestSourceUnchangedTreePassDoesNoAttributionOrReads(t *testing.T) {
	tr, sink, sessions, home := driverFixture(t)
	ctx := context.Background()
	path := filepath.Join(home, ".claude/projects/-p/s.jsonl")
	writeTranscript(t, path, "{}\n")
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	writeTranscript(t, path, "{}\n{\"type\":\"assist")
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	first := tr.Stats()
	if first.RangeReads != 1 || sessions.reads != 0 {
		t.Fatalf("initial partial: %+v reads=%d", first, sessions.reads)
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if err := tr.ScanPaths(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if tr.Stats().RangeReads != first.RangeReads || sessions.reads != 0 {
		t.Fatalf("idle work %+v reads=%d", tr.Stats(), sessions.reads)
	}
	writeTranscript(t, path, "{}\n"+assistantRecord("m1", 7, true))
	if err := tr.ScanPaths(ctx, []string{path}); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].OutputTokens != 7 || sessions.reads != 1 {
		t.Fatalf("events=%+v reads=%d", sink.events, sessions.reads)
	}
}

func TestJournalFailureRetriesBeforeReadingMoreSource(t *testing.T) {
	tr, sink, _, home := driverFixture(t)
	ctx := context.Background()
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude/projects/-p/s.jsonl")
	writeTranscript(t, path, assistantRecord("one", 7, true))
	sink.fail = true
	if err := tr.ScanOnce(ctx); err == nil {
		t.Fatal("expected journal failure")
	}
	reads := tr.Stats().RangeReads
	writeTranscript(t, path, assistantRecord("one", 7, true)+assistantRecord("two", 9, true))
	if err := tr.ScanOnce(ctx); err == nil {
		t.Fatal("expected retry failure")
	}
	if tr.Stats().RangeReads != reads || len(sink.events) != 0 {
		t.Fatal("advanced source across failed commit")
	}
	sink.fail = false
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 || sink.events[0].OutputTokens != 7 || sink.events[1].OutputTokens != 9 {
		t.Fatalf("owed events %+v", sink.events)
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 2 {
		t.Fatal("replayed committed events")
	}
}

func TestSourceCustomSessionProviderSurvivesHeldResponseRestart(t *testing.T) {
	tr, sink, sessions, home := driverFixture(t)
	ctx := context.Background()
	id := "psid"
	sessions.rows = []sessionsrepo.UsageAttrRow{{ID: "s", WorkspaceID: "w", Provider: "claude-work", ProviderSessionID: &id}}
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude/projects/-p/psid.jsonl")
	writeTranscript(t, path, assistantRecord("held", 5, false))
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 0 {
		t.Fatal("held response billed early")
	}
	restarted := New(Options{Sink: sink, Sessions: sessions, Home: home, DataDir: t.TempDir(), Generation: func() uint64 { return 0 }})
	if err := restarted.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	restarted.now = func() time.Time { return time.Now().Add(16 * time.Second) }
	if err := restarted.ScanPaths(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if len(sink.events) != 1 || sink.events[0].Provider != "claude-work" || sink.events[0].WorkspaceID != "w" || sink.events[0].SessionID != "s" {
		t.Fatalf("events %+v", sink.events)
	}
}

func TestCorruptJournalCheckpointNeverFallsBackToLegacy(t *testing.T) {
	for _, mutation := range []func(map[string]any){
		func(s map[string]any) {
			s["held"] = map[string]any{"/file": map[string]any{"line": map[string]any{}, "start_offset": 0}}
		},
		func(s map[string]any) { s["held_attr"] = map[string]any{"/file": []any{"only-one"}} },
		func(s map[string]any) { s["codex_meta"] = map[string]any{"/file": map[string]any{"session_id": 7}} },
	} {
		tr, sink, _, _ := driverFixture(t)
		ctx := context.Background()
		if err := tr.Initialize(ctx); err != nil {
			t.Fatal(err)
		}
		var state map[string]any
		if err := json.Unmarshal(sink.checkpoint, &state); err != nil {
			t.Fatal(err)
		}
		mutation(state)
		sink.checkpoint, _ = json.Marshal(state)
		commits := sink.commits
		restarted := New(tr.opts)
		err := restarted.Initialize(ctx)
		var corrupt *corruptCheckpoint
		if !errors.As(err, &corrupt) {
			t.Fatalf("corrupt accepted: %s err=%v", sink.checkpoint, err)
		}
		if sink.commits != commits {
			t.Fatal("rewrote corrupt checkpoint")
		}
	}
}

type blockedSink struct{ entered, finished chan struct{} }

func (s *blockedSink) IngestionCheckpoint(ctx context.Context) (json.RawMessage, error) {
	close(s.entered)
	<-ctx.Done()
	close(s.finished)
	return nil, ctx.Err()
}
func (s *blockedSink) CommitIngestion(context.Context, json.RawMessage, []model.Event) error {
	return errors.New("unexpected commit")
}
func (s *blockedSink) SetTailerStatus(reportmodel.TailerStatus) {}
func TestRuntimeCloseCancelsAndJoinsInitialization(t *testing.T) {
	sink := &blockedSink{make(chan struct{}), make(chan struct{})}
	tr := New(Options{Sink: sink, Sessions: &attributionRows{}, Home: t.TempDir(), DataDir: t.TempDir()})
	h := tr.Start(context.Background())
	select {
	case <-sink.entered:
	case <-time.After(time.Second):
		t.Fatal("not started")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-sink.finished:
	default:
		t.Fatal("Close returned before sink joined")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}
func TestWatcherIgnoresAccessAndIrrelevantPathsButPreservesRescan(t *testing.T) {
	paths, rescan := filterWatch(WatchBatch{Paths: []string{"/s.jsonl", "/s.db", "/s.db-wal", "/s.txt"}})
	if len(paths) != 3 || rescan {
		t.Fatalf("%v %v", paths, rescan)
	}
	paths, rescan = filterWatch(WatchBatch{Access: true, Rescan: true, Paths: []string{"/s.jsonl"}})
	if len(paths) != 0 || rescan {
		t.Fatal("access event woke watcher")
	}
	paths, rescan = filterWatch(WatchBatch{Rescan: true})
	if len(paths) != 0 || !rescan {
		t.Fatal("lost kernel rescan")
	}
}

func TestCheckpointAcceptsSourceStructSequences(t *testing.T) {
	tr, sink, _, _ := driverFixture(t)
	if err := tr.Initialize(context.Background()); err != nil {
		t.Fatal(err)
	}
	var state map[string]any
	if err := json.Unmarshal(sink.checkpoint, &state); err != nil {
		t.Fatal(err)
	}
	state["held"] = map[string]any{"/file": []any{"k", []any{[]any{"m", 1, 2, 3, 4}, "k", nil, false}, uint64(7)}}
	state["held_attr"] = map[string]any{"/file": []any{"w", "s"}}
	state["codex_meta"] = map[string]any{"/codex": []any{nil, nil, "m"}}
	raw, _ := json.Marshal(state)
	restart := New(tr.opts)
	if err := restart.restore(raw); err != nil {
		t.Fatal(err)
	}
	if restart.held["/file"].Line.Usage.CacheWrite != 4 || restart.heldAttr["/file"] != [2]string{"w", "s"} || *restart.meta["/codex"].Model != "m" {
		t.Fatal("sequence values lost")
	}
}

type lockedSink struct {
	mu        sync.Mutex
	raw       json.RawMessage
	events    []model.Event
	committed chan json.RawMessage
}

func (s *lockedSink) IngestionCheckpoint(context.Context) (json.RawMessage, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append(json.RawMessage(nil), s.raw...), nil
}
func (s *lockedSink) CommitIngestion(_ context.Context, raw json.RawMessage, events []model.Event) error {
	s.mu.Lock()
	s.raw = append(json.RawMessage(nil), raw...)
	s.events = append(s.events, events...)
	s.mu.Unlock()
	select {
	case s.committed <- append(json.RawMessage(nil), raw...):
	default:
	}
	return nil
}
func (s *lockedSink) SetTailerStatus(reportmodel.TailerStatus) {}
func TestRuntimeCloseFlushesHeldAndJoinsWatcher(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	path := filepath.Join(home, ".claude-work/projects/-p/held.jsonl")
	writeTranscript(t, path, assistantRecord("held", 5, false))
	sink := &lockedSink{committed: make(chan json.RawMessage, 8)}
	watch := &fixtureWatch{}
	tr := New(Options{Sink: sink, Sessions: &attributionRows{}, Home: home, DataDir: filepath.Join(root, "data"), WatchFactory: func(func(WatchBatch)) (WatchStream, error) { return watch, nil }})
	h := tr.Start(context.Background())
	deadline := time.After(2 * time.Second)
	for {
		select {
		case raw := <-sink.committed:
			var state map[string]json.RawMessage
			_ = json.Unmarshal(raw, &state)
			if string(state["held"]) != "{}" && state["held"] != nil {
				goto held
			}
		case <-deadline:
			t.Fatal("held checkpoint not committed")
		}
	}
held:
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if !watch.closed {
		t.Fatal("watcher outlived Close")
	}
	sink.mu.Lock()
	defer sink.mu.Unlock()
	if len(sink.events) != 1 || sink.events[0].OutputTokens != 5 {
		t.Fatal(sink.events)
	}
	var state map[string]json.RawMessage
	_ = json.Unmarshal(sink.raw, &state)
	if string(state["held"]) != "{}" {
		t.Fatal("held flush not durable")
	}
}

type fixtureWatch struct{ closed bool }

func (w *fixtureWatch) EnsureRoots([]string) {}
func (w *fixtureWatch) Close() error         { w.closed = true; return nil }

func TestSourceEvictsCursorWhenExistsReturnsFalseOnSymlinkLoop(t *testing.T) {
	tr, _, _, _ := driverFixture(t)
	path := filepath.Join(t.TempDir(), "loop")
	if err := os.Symlink("loop", path); err != nil {
		t.Fatal(err)
	}
	tr.cursors.Set(path, 9)
	tr.evict(nil, nil)
	if tr.cursors.Contains(path) {
		t.Fatal("source Path.exists is false for metadata errors, including symlink loops")
	}
}

func TestCheckpointVersionFailsBeforeOtherInvalidFields(t *testing.T) {
	tr, _, _, _ := driverFixture(t)
	err := tr.restore([]byte(`{"version":2,"held":null}`))
	if err == nil || err.Error() != "unsupported usage checkpoint version" {
		t.Fatal(err)
	}
}

func TestDriverRequiresActualSessionAttributionReader(t *testing.T) {
	tr := New(Options{Sink: &memorySink{}, Home: t.TempDir(), DataDir: t.TempDir()})
	if err := tr.Initialize(context.Background()); err == nil {
		t.Fatal("missing session authority silently treated every transcript as external")
	}
}
func TestSourceSameSizeReplacementUsesSizeNotInode(t *testing.T) {
	tr, sink, _, home := driverFixture(t)
	ctx := context.Background()
	if err := tr.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, ".claude/projects/-p/s.jsonl")
	first := assistantRecord("aaa", 7, true)
	writeTranscript(t, path, first)
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	reads := tr.Stats().RangeReads
	replacement := path + ".next"
	writeTranscript(t, replacement, assistantRecord("bbb", 8, true))
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	if err := tr.ScanOnce(ctx); err != nil {
		t.Fatal(err)
	}
	if tr.Stats().RangeReads != reads || len(sink.events) != 1 {
		t.Fatal("invented inode reset absent from source")
	}
}

type failingInitialSink struct{ status chan reportmodel.TailerStatus }

func (s *failingInitialSink) IngestionCheckpoint(context.Context) (json.RawMessage, error) {
	return nil, nil
}
func (s *failingInitialSink) CommitIngestion(context.Context, json.RawMessage, []model.Event) error {
	return errors.New("usage ingestion journal: fixture unavailable")
}
func (s *failingInitialSink) SetTailerStatus(status reportmodel.TailerStatus) { s.status <- status }
func TestStartupRetryReportsExactInitialCommitCauseAndCancelsBackoff(t *testing.T) {
	sink := &failingInitialSink{make(chan reportmodel.TailerStatus, 1)}
	tr := New(Options{Sink: sink, Sessions: &attributionRows{}, Home: t.TempDir(), DataDir: t.TempDir()})
	h := tr.Start(context.Background())
	select {
	case status := <-sink.status:
		if status.State != reportmodel.Retrying || status.Cause == nil || *status.Cause != "could not commit the initial checkpoint: usage ingestion journal: fixture unavailable" {
			t.Errorf("%+v", status)
		}
	case <-time.After(time.Second):
		t.Error("no retry status")
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
}
