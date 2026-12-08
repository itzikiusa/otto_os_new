package events

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func busForTest(t *testing.T, capacity int) *Bus {
	t.Helper()
	b, err := NewBus(capacity)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(b.Close)
	return b
}

func notice(title string) Notice { return Notice{Level: "info", Title: title, Body: "body"} }

func TestTypedWireFixtures(t *testing.T) {
	for _, tc := range []struct {
		event     Event
		wire      string
		streaming bool
	}{
		{notice("hello"), `{"type":"notice","level":"info","title":"hello","body":"body"}`, false},
		{TranscriptLive{WorkspaceID: "w", SessionID: "s", Text: "draft", Input: "", Status: "opus · 12%"}, `{"type":"transcript_live","workspace_id":"w","session_id":"s","text":"draft","input":"","status":"opus · 12%","branch":null}`, true},
		{TranscriptAppended{WorkspaceID: "w", SessionID: "s", Cursor: "3", Turns: []json.RawMessage{json.RawMessage(`{"id":"t1","text":"hi"}`)}}, `{"type":"transcript_appended","workspace_id":"w","session_id":"s","cursor":"3","turns":[{"id":"t1","text":"hi"}]}`, true},
		{TranscriptAppended{WorkspaceID: "w", SessionID: "s", Cursor: "0"}, `{"type":"transcript_appended","workspace_id":"w","session_id":"s","cursor":"0","turns":[]}`, true},
	} {
		data, err := json.Marshal(tc.event)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != tc.wire || tc.event.IsStreaming() != tc.streaming {
			t.Fatalf("wire=%s streaming=%v", data, tc.event.IsStreaming())
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(data, &fields); err != nil {
			t.Fatal(err)
		}
		if string(fields["type"]) != `"`+tc.event.TypeName()+`"` {
			t.Fatalf("tag mismatched TypeName: %s", data)
		}
	}
}

func TestInternalBusOrderLagAndLateSubscription(t *testing.T) {
	b := busForTest(t, 3) // Tokio rounds capacity to the next power of two.
	if _, err := b.Publish(notice("nobody")); !errors.Is(err, ErrNoSubscribers) {
		t.Fatalf("no receivers: %v", err)
	}
	s := b.Subscribe()
	defer s.Close()
	for i := 0; i < 6; i++ {
		if _, err := b.Publish(notice(fmt.Sprint(i))); err != nil {
			t.Fatal(err)
		}
	}
	_, err := s.TryRecv()
	var lag *LaggedError
	if !errors.As(err, &lag) || lag.Skipped != 2 {
		t.Fatalf("lag=%v, want 2", err)
	}
	for i := 2; i < 6; i++ {
		ev, err := s.TryRecv()
		if err != nil || ev.(Notice).Title != fmt.Sprint(i) {
			t.Fatalf("event=%+v err=%v", ev, err)
		}
	}
	late := b.Subscribe()
	defer late.Close()
	if _, err := late.TryRecv(); !errors.Is(err, ErrEmpty) {
		t.Fatalf("late subscription replayed: %v", err)
	}
	if count, err := b.Publish(notice("last")); count != 2 || err != nil {
		t.Fatalf("subscribers=%d err=%v", count, err)
	}
	for _, sub := range []*Subscription{s, late} {
		ev, err := sub.TryRecv()
		if err != nil || ev.(Notice).Title != "last" {
			t.Fatalf("%+v %v", ev, err)
		}
	}
}

func TestCloseDrainsThenWakesReceivers(t *testing.T) {
	b := busForTest(t, 4)
	s := b.Subscribe()
	b.Publish(notice("retained"))
	b.Close()
	ev, err := s.Recv(context.Background())
	if err != nil || ev.(Notice).Title != "retained" {
		t.Fatalf("%+v %v", ev, err)
	}
	if _, err := s.TryRecv(); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if _, err := b.Publish(notice("after")); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	s.Close()
	b.Close()
	if _, err := b.Subscribe().TryRecv(); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestSubscriptionCloseAndContextCancellationUnblock(t *testing.T) {
	b := busForTest(t, 4)
	s := b.Subscribe()
	done := make(chan error, 1)
	go func() { _, err := s.Recv(context.Background()); done <- err }()
	s.Close()
	select {
	case err := <-done:
		if !errors.Is(err, ErrClosed) {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("close did not wake receiver")
	}
	s2 := b.Subscribe()
	defer s2.Close()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s2.Recv(ctx); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

type countedEvent struct {
	calls *atomic.Int32
	fail  bool
}

func (e countedEvent) TypeName() string  { return "notice" }
func (e countedEvent) IsStreaming() bool { return false }
func (e countedEvent) Clone() Event      { return e }
func (e countedEvent) MarshalJSON() ([]byte, error) {
	e.calls.Add(1)
	if e.fail {
		return nil, errors.New("cannot serialize")
	}
	return []byte(`{"type":"notice","level":"info","title":"counted","body":"body"}`), nil
}

func TestFanoutSharesFrameAndSerializesOnceConcurrently(t *testing.T) {
	b := busForTest(t, 16)
	a, c := b.SubscribeSocket(), b.SubscribeSocket()
	defer a.Close()
	defer c.Close()
	var calls atomic.Int32
	b.Publish(countedEvent{calls: &calls})
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	x, err := a.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	y, err := c.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if x.Frame == nil || x.Frame != y.Frame || calls.Load() != 0 {
		t.Fatal("fanout cloned frame or serialized before use")
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			text, err := x.Frame.Text()
			if err != nil || text == "" {
				t.Errorf("text=%q err=%v", text, err)
			}
		}()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("serializations=%d", calls.Load())
	}
}

func TestFailedSerializationIsRemembered(t *testing.T) {
	var calls atomic.Int32
	f := NewFrame(countedEvent{calls: &calls, fail: true})
	for i := 0; i < 2; i++ {
		if _, err := f.Text(); err == nil {
			t.Fatal("serialization failure ignored")
		}
	}
	if calls.Load() != 1 {
		t.Fatal("failed serialization retried")
	}
}

func TestStreamingBypassesInternalBusAndReportsSocketLag(t *testing.T) {
	b := busForTest(t, 4)
	internal := b.Subscribe()
	defer internal.Close()
	if err := b.PublishStream(TranscriptLive{Text: "unobserved"}); err != nil {
		t.Fatal(err)
	}
	s := b.SubscribeSocket()
	defer s.Close()
	if _, err := s.TryRecv(); !errors.Is(err, ErrEmpty) {
		t.Fatalf("stream replayed before hub: %v", err)
	}
	for i := 0; i < DefaultCapacity+2; i++ {
		if err := b.PublishStream(TranscriptLive{Text: fmt.Sprint(i)}); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := internal.TryRecv(); !errors.Is(err, ErrEmpty) {
		t.Fatalf("stream leaked into internal bus: %v", err)
	}
	_, err := s.TryRecv()
	var lag *LaggedError
	if !errors.As(err, &lag) || lag.Skipped != 2 {
		t.Fatalf("socket lag=%v", err)
	}
	item, err := s.TryRecv()
	if err != nil || item.Frame.Event().(TranscriptLive).Text != "2" {
		t.Fatalf("retained=%+v %v", item, err)
	}
	if err := b.PublishStream(notice("wrong")); !errors.Is(err, ErrNotStreaming) {
		t.Fatalf("ordinary event accepted as streaming: %v", err)
	}
}

func TestEventOwnershipCopiesMutablePayloads(t *testing.T) {
	b := busForTest(t, 4)
	a, c := b.Subscribe(), b.Subscribe()
	defer a.Close()
	defer c.Close()
	ev := TranscriptAppended{WorkspaceID: "w", SessionID: "s", Turns: []json.RawMessage{json.RawMessage(`{"n":1}`)}}
	b.Publish(ev)
	ev.Turns[0][5] = '9'
	x, err := a.TryRecv()
	if err != nil {
		t.Fatal(err)
	}
	x.(TranscriptAppended).Turns[0][5] = '8'
	y, err := c.TryRecv()
	if err != nil {
		t.Fatal(err)
	}
	if string(y.(TranscriptAppended).Turns[0]) != `{"n":1}` {
		t.Fatal("event ownership aliases producer or another receiver")
	}
}

func TestSeparateBusesAndFanoutClosure(t *testing.T) {
	a, b := busForTest(t, 4), busForTest(t, 4)
	x, y := a.SubscribeSocket(), b.SubscribeSocket()
	defer x.Close()
	defer y.Close()
	b.PublishStream(TranscriptLive{Text: "two"})
	if _, err := x.TryRecv(); !errors.Is(err, ErrEmpty) {
		t.Fatalf("cross-bus delivery: %v", err)
	}
	if _, err := y.TryRecv(); err != nil {
		t.Fatal(err)
	}
	b.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := y.Recv(ctx); !errors.Is(err, ErrClosed) {
		t.Fatalf("fanout did not close: %v", err)
	}
}

func TestConcurrentPublishersDeliverEveryRetainedEvent(t *testing.T) {
	b := busForTest(t, DefaultCapacity)
	s := b.Subscribe()
	defer s.Close()
	var wg sync.WaitGroup
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := 0; i < 64; i++ {
				if _, err := b.Publish(notice(fmt.Sprintf("%d:%d", worker, i))); err != nil {
					t.Error(err)
				}
			}
		}()
	}
	wg.Wait()
	seen := make(map[string]bool)
	for i := 0; i < 512; i++ {
		ev, err := s.TryRecv()
		if err != nil {
			t.Fatal(err)
		}
		title := ev.(Notice).Title
		if seen[title] {
			t.Fatalf("duplicate %s", title)
		}
		seen[title] = true
	}
	if _, err := s.TryRecv(); !errors.Is(err, ErrEmpty) {
		t.Fatal(err)
	}
}

func TestInvalidCapacityAndResyncWireShape(t *testing.T) {
	for _, capacity := range []int{0, -1} {
		if _, err := NewBus(capacity); err == nil {
			t.Fatalf("invalid capacity %d accepted", capacity)
		}
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(ResyncFrame(42)), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got["type"] != "resync" || got["skipped"] != float64(42) {
		t.Fatalf("resync=%v", got)
	}
}
