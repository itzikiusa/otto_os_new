package pty

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"otto/internal/core"
)

func u16(value uint16) *uint16 { return &value }
func TestSourceGridBounds(t *testing.T) {
	for _, tc := range []struct {
		cols, rows   *uint16
		wantC, wantR uint16
	}{{nil, nil, 80, 24}, {u16(19), u16(4), 80, 24}, {u16(20), u16(5), 20, 5}, {u16(500), u16(200), 500, 200}, {u16(501), u16(201), 80, 24}} {
		c, r := ResolveGrid(tc.cols, tc.rows)
		if c != tc.wantC || r != tc.wantR {
			t.Fatalf("%d %d", c, r)
		}
	}
	for _, grid := range [][2]uint16{{2, 2}, {500, 300}, {80, 24}} {
		if err := ValidateResize(grid[0], grid[1]); err != nil {
			t.Fatal(err)
		}
	}
	for _, grid := range [][2]uint16{{0, 24}, {1, 24}, {80, 1}, {501, 24}, {80, 301}} {
		var typed core.Error
		err := ValidateResize(grid[0], grid[1])
		if !errors.As(err, &typed) || typed.Kind != core.Invalid || typed.Detail != fmt.Sprintf("terminal dimensions out of range: %dx%d (min 2x2, max 500x300)", grid[0], grid[1]) {
			t.Fatal(err)
		}
	}
	if c, r := ClampLiveGrid(0, 65535); c != 2 || r != 300 {
		t.Fatalf("clamp=%dx%d", c, r)
	}
}

func TestRawRingWholeLinesPartialCapAndConsistentSearch(t *testing.T) {
	r := NewRing(3, 1024)
	r.Push([]byte("a\nb\nc\nd\n"))
	if r.Len() != 3 || string(r.Tail(10)) != "b\nc\nd\n" {
		t.Fatal(string(r.Tail(10)))
	}
	r = NewRing(100, 64)
	for i := 0; i < 1000; i++ {
		r.Push([]byte(fmt.Sprintf("\r%05d%%", i)))
	}
	if r.Len() != 1 || len(r.Tail(1)) > 64 || !strings.HasSuffix(string(r.Tail(1)), "\r00999%") {
		t.Fatal(string(r.Tail(1)))
	}
	r.Push([]byte("\ndone\n"))
	if !strings.Contains(string(r.Tail(1)), "done") || len(r.Tail(100)) > 64 {
		t.Fatal(string(r.Tail(100)))
	}
	r = NewRing(100, 1<<20)
	for i := 0; i < 10; i++ {
		r.Push([]byte(fmt.Sprintf("line %d \x1b[31mERROR\x1b[0m here\n", i)))
	}
	r.Push([]byte("partial Err"))
	snapshot := r.Lines()
	r.Push([]byte("or tail\n"))
	hits := SearchLines(snapshot, "error", 3)
	var indexes []int
	for _, hit := range hits {
		indexes = append(indexes, hit.LineIndex)
	}
	if !reflect.DeepEqual(indexes, []int{7, 8, 9}) || !strings.Contains(hits[0].Text, "line 7 ERROR here") {
		t.Fatal(hits)
	}
	if got := r.Search("ERROR TAIL", 10); len(got) != 1 {
		t.Fatal(got)
	}
	r.Push([]byte("Ünïcode Straße\n"))
	if len(r.Search("ÜNÏCODE", 5)) != 1 {
		t.Fatal("Unicode search mismatch")
	}
	if len(r.Search("", 10)) != 0 || len(r.Search("error", 0)) != 0 {
		t.Fatal("empty search mismatch")
	}
	for _, r := range []*RingBuffer{NewRing(0, 0), NewRing(0, 100), NewRing(100, 0)} {
		r.Push([]byte("not retained\n"))
		if r.Len() != 0 || len(r.Tail(10)) != 0 {
			t.Fatal("disabled ring kept data")
		}
	}
}

type revokingWriter struct {
	epoch   *atomic.Uint64
	bytes   bytes.Buffer
	partial bool
}

func (w *revokingWriter) Write(data []byte) (int, error) {
	if w.partial {
		data = data[:1]
	}
	n, _ := w.bytes.Write(data)
	w.epoch.Add(1)
	return n, nil
}

type zeroWriter struct{}

func (zeroWriter) Write([]byte) (int, error) { return 0, nil }
func TestRevocationAtActualWriterAndPartialPasteBoundary(t *testing.T) {
	var epoch atomic.Uint64
	epoch.Store(2)
	auth := &InputAuthorization{Epoch: &epoch, Expected: 1}
	var out bytes.Buffer
	if err := WriteAuthorized(&out, []byte("old"), auth); !errors.Is(err, ErrControlChanged) || out.Len() != 0 {
		t.Fatal(err, out.String())
	}
	auth.Expected = 2
	if err := WriteAuthorized(&out, []byte("new"), auth); err != nil || out.String() != "new" {
		t.Fatal(err, out.String())
	}
	for _, partial := range []bool{false, true} {
		epoch.Store(1)
		auth.Expected = 1
		writer := &revokingWriter{epoch: &epoch, partial: partial}
		err := WriteAuthorized(writer, bytes.Repeat([]byte("x"), 65536), auth)
		want := 256
		if partial {
			want = 1
		}
		if !errors.Is(err, ErrControlChanged) || writer.bytes.Len() != want {
			t.Fatal(err, writer.bytes.Len())
		}
	}
	if err := WriteAuthorized(zeroWriter{}, []byte("x"), nil); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
}

func TestEchoClockSourceEWMA(t *testing.T) {
	c := newEchoClock()
	c.output()
	if c.stats().Samples != 0 {
		t.Fatal("sample without input")
	}
	c.record(8000)
	c.record(0)
	stats := c.stats()
	if stats.Samples != 2 || stats.LastMS != 0 || stats.MaxMS != 8 || stats.AvgMS != 7 {
		t.Fatalf("%+v", stats)
	}
}

type blockedWriter struct {
	started chan struct{}
	release chan struct{}
	once    sync.Once
	mu      sync.Mutex
	bytes   bytes.Buffer
}

func (w *blockedWriter) Write(data []byte) (int, error) {
	w.once.Do(func() { close(w.started) })
	<-w.release
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.bytes.Write(data)
}
func TestInputQueueBoundedAndTimeoutRetainsDelivery(t *testing.T) {
	w := &blockedWriter{started: make(chan struct{}), release: make(chan struct{})}
	q := newInputQueue(w, newEchoClock())
	defer q.close()
	first := make(chan error, 1)
	go func() { first <- q.writeAsync(context.Background(), []byte("first"), time.Second, nil) }()
	select {
	case <-w.started:
	case <-time.After(time.Second):
		t.Fatal("writer never started")
	}
	for i := 0; i < 256; i++ {
		err := q.writeAsync(context.Background(), []byte("x"), 0, nil)
		var typed core.Error
		if !errors.As(err, &typed) || typed.Kind != core.Conflict || !strings.Contains(typed.Detail, "still queued") {
			t.Fatal(err)
		}
	}
	err := q.writeAsync(context.Background(), []byte("overflow"), 0, nil)
	var typed core.Error
	if !errors.As(err, &typed) || typed.Kind != core.Conflict || !strings.Contains(typed.Detail, "input queue is full") {
		t.Fatal(err)
	}
	close(w.release)
	select {
	case err := <-first:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("writer did not resume")
	}
	deadline := time.Now().Add(time.Second)
	for {
		w.mu.Lock()
		length := w.bytes.Len()
		w.mu.Unlock()
		if length == len("first")+256 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("timed-out jobs disappeared: %d", length)
		}
		time.Sleep(time.Millisecond)
	}
}

func TestSearchPreservesSourceASCIIBytesAndUnicodeLowercase(t *testing.T) {
	for _, tc := range []struct {
		name, text, query string
		matches           int
	}{
		{"ASCII Kelvin sign", "K\n", "k", 0},
		{"ASCII dotted I", "İ\n", "i", 0},
		{"lowercased ASCII query keeps source branch", "K\n", "K", 0},
		{"Unicode lowercase expands dotted I", "İ\n", "i\u0307", 1},
		{"Unicode lowercase final sigma", "ΟΣ\n", "ος", 1},
		{"Unicode query expansion cannot match bare ASCII", "i\n", "İ", 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := NewRing(10, 1024)
			r.Push([]byte(tc.text))
			if hits := r.Search(tc.query, 10); len(hits) != tc.matches {
				t.Fatalf("search(%q in %q) = %+v; want %d", tc.query, tc.text, hits, tc.matches)
			}
		})
	}
}
