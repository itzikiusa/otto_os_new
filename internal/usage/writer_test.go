package usage

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestSourceWriterParkedPolicyAndNoSerialization(t *testing.T) {
	now := time.Now()
	b := writerBuffer{buf: []Event{{}}, since: &now}
	if parkedAction(&b, false, 30*time.Minute, 20000, now) {
		t.Fatal("fresh wakes")
	}
	if !parkedAction(&b, true, 30*time.Minute, 20000, now) {
		t.Fatal("final does not wake")
	}
	if !parkedAction(&b, false, time.Millisecond, 20000, now.Add(time.Second)) {
		t.Fatal("overdue does not wake")
	}
	b.buf = make([]Event, 20000)
	if !parkedAction(&b, false, 30*time.Minute, 20000, now) {
		t.Fatal("full retained does not wake")
	}
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	if ok, err := ch.MaybePark(context.Background(), 0); !ok || err != nil {
		t.Fatal(ok, err)
	}
	var encodings atomic.Int32
	o := defaultWriterOptions(WriterOptions{})
	o.encode = func(rows []Event) string { encodings.Add(1); return eventsNDJSON(rows) }
	w := newLegacyWriter(ch, &usageCounters{}, func() {}, o, time.Now)
	defer w.stop(context.Background())
	for i := 0; i < 3000; i++ {
		if !w.enqueue(Event{}) {
			t.Fatal("writer closed")
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if !w.flushAndWait(ctx, false) {
		t.Fatal("deferred flush not acked")
	}
	if encodings.Load() != 0 || !ch.Parked() {
		t.Fatal("parked writer serialized/woke", encodings.Load(), ch.Parked())
	}
}
func TestSourceFailedWriterDoesNotRetryEveryFollowingEvent(t *testing.T) {
	var calls atomic.Int32
	ch, _ := openFixture(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(500) }))
	o := defaultWriterOptions(WriterOptions{})
	var processed atomic.Int32
	o.processed = func() { processed.Add(1) }
	w := newLegacyWriter(ch, &usageCounters{}, func() {}, o, time.Now)
	defer w.stop(context.Background())
	for i := 0; i < 3000; i++ {
		w.enqueue(Event{})
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	for {
		if processed.Load() == 3000 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("queue not drained")
		case <-time.After(time.Millisecond):
		}
	}
	if calls.Load() != 1 {
		t.Fatal("per-event retry", calls.Load())
	}
}
func TestEngineRecordTimestampReadBarrierAndFinalParkedFlush(t *testing.T) {
	var mu sync.Mutex
	var payloads []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		if strings.HasPrefix(r.URL.Query().Get("query"), "INSERT INTO usage_events FORMAT") {
			mu.Lock()
			payloads = append(payloads, string(b))
			mu.Unlock()
		}
	}))
	defer server.Close()
	s := &fixtureStarter{url: server.URL}
	now := time.Date(2026, 10, 23, 23, 59, 59, 123456789, time.UTC)
	e := StartEngine(context.Background(), DefaultConfig(), t.TempDir(), EngineOptions{Locate: func(*string) (string, error) { return "fixture", nil }, ClickHouse: ClickHouseOptions{Starter: s}, Now: func() time.Time { return now }})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := e.WaitReady(ctx); err != nil {
		t.Fatal(err)
	}
	own := "2026-01-02T03:04:05.006Z"
	e.Record(Event{SessionID: "first", WorkspaceID: "w", Provider: "p", Kind: "completion"})
	e.Record(Event{TS: &own, SessionID: "second", WorkspaceID: "w", Provider: "p", Kind: "completion"})
	if !e.FlushLegacy(ctx, true) {
		t.Fatal("read barrier timed out")
	}
	if e.PendingLegacy() != 0 {
		t.Fatal(e.PendingLegacy())
	}
	mu.Lock()
	if len(payloads) != 1 {
		t.Fatal(payloads)
	}
	lines := strings.Split(strings.TrimSpace(payloads[0]), "\n")
	var first, second Event
	if json.Unmarshal([]byte(lines[0]), &first) != nil || json.Unmarshal([]byte(lines[1]), &second) != nil || *first.TS != "2026-10-23T23:59:59.123Z" || *second.TS != own {
		t.Fatal(lines)
	}
	mu.Unlock()
	waitMaintenanceFixture(t, e)
	if ok, err := e.ClickHouse().MaybePark(ctx, 0); !ok || err != nil {
		t.Fatal(ok, err)
	}
	e.Record(Event{SessionID: "third", WorkspaceID: "w", Provider: "p", Kind: "completion"})
	if err := e.Close(); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(payloads) != 2 || !strings.Contains(payloads[1], `"session_id":"third"`) {
		t.Fatal("final buffer lost", payloads)
	}
	if s.starts.Load() != 2 {
		t.Fatal("final did not background wake", s.starts.Load())
	}
}
