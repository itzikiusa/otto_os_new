package gomemdiag

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime"
	"sync"
	"testing"
	"time"
)

type sink struct {
	sync.Mutex
	bytes.Buffer
	closed bool
}

func (s *sink) Write(p []byte) (int, error) { s.Lock(); defer s.Unlock(); return s.Buffer.Write(p) }
func (s *sink) Close() error                { s.Lock(); defer s.Unlock(); s.closed = true; return nil }
func TestCloseCancelsAndJoinsHeldBorrowedReadBeforeSinkClose(t *testing.T) {
	entered := make(chan struct{})
	release := make(chan struct{})
	out := &sink{}
	ticks := make(chan time.Time)
	extra := func(ctx context.Context) Extra {
		close(entered)
		<-ctx.Done()
		<-release
		return Extra{Status: "canceled"}
	}
	owner, e := startInjected(context.Background(), "daemon", out, ticks, func() time.Time { return time.Unix(1, 0) }, func(v *runtime.MemStats) { v.HeapIdle = 8; v.HeapReleased = 4; v.Sys = 20 }, extra)
	if e != nil {
		t.Fatal(e)
	}
	<-entered
	done := make(chan error, 1)
	go func() { done <- owner.Close() }()
	select {
	case <-done:
		t.Fatal("returned before held borrowed query joined")
	case <-time.After(20 * time.Millisecond):
	}
	out.Lock()
	closed := out.closed
	out.Unlock()
	if closed {
		t.Fatal("sink closed before active read joined")
	}
	close(release)
	if e := <-done; e != nil {
		t.Fatal(e)
	}
	if e := owner.Close(); e != nil {
		t.Fatal(e)
	}
	out.Lock()
	defer out.Unlock()
	if !out.closed {
		t.Fatal("sink not closed")
	}
}
func TestRecordsAreOnlyNumericMemoryAndFixedRoleNoForcedCollection(t *testing.T) {
	out := &sink{}
	sampled := make(chan struct{}, 1)
	ticks := make(chan time.Time)
	reads := 0
	o, e := startInjected(context.Background(), "desktop", out, ticks, func() time.Time { return time.Unix(5, 0) }, func(v *runtime.MemStats) {
		reads++
		v.HeapIdle = 8
		v.HeapReleased = 4
		v.Sys = 20
		sampled <- struct{}{}
	}, nil)
	if e != nil {
		t.Fatal(e)
	}
	<-sampled
	if e = o.Close(); e != nil {
		t.Fatal(e)
	}
	out.Lock()
	defer out.Unlock()
	dec := json.NewDecoder(bytes.NewReader(out.Bytes()))
	var record Record
	if e = dec.Decode(&record); e != nil {
		t.Fatal(e)
	}
	if record.Role != "desktop" || record.Sequence != 1 || record.Memory.IdleNotReleased != 4 || reads != 1 {
		t.Fatalf("wrong snapshot %#v reads%d", record, reads)
	}
}
