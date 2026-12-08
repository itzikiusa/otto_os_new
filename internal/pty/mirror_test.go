package pty

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"otto/internal/pty/vt"
)

func TestMirrorUsesExactSourceSnapshotAndOwnsCapture(t *testing.T) {
	m := newMirror(80, 24, NewRing(DefaultMaxLines, DefaultMaxBytes))
	var data strings.Builder
	for i := 0; i < 80; i++ {
		fmt.Fprintf(&data, "\x1b[3%dmLINE_%04d\x1b[0m\r\n", i%7, i)
	}
	m.feed([]byte(data.String()))
	expected := vt.New(24, 80, EmulatorScrollbackLines)
	expected.Process([]byte(data.String()))
	h := &Handle{state: &processState{mirror: m}}
	if got, want := h.SnapshotWithHistory(1000), expected.Capture().Snapshot(1000); !bytes.Equal(got, want) {
		t.Fatal("mirror used an approximate replay")
	}
	if !bytes.Equal(h.SnapshotWithHistory(0), h.ScreenSnapshot()) {
		t.Fatal("zero history differs from bare screen")
	}
	if strings.Contains(string(h.ScreenSnapshot()), "LINE_0000") || !strings.Contains(string(h.SnapshotWithHistory(1000)), "LINE_0000") {
		t.Fatal("history/visible boundary lost")
	}
	if strings.Count(string(h.SnapshotWithHistory(1000)), "LINE_0079") != 1 {
		t.Fatal("visible tail duplicated in history")
	}
	capture := h.Capture()
	before := capture.Format(1000)
	m.feed([]byte("\x1b[2J\x1b[Hchanged"))
	if !bytes.Equal(before, capture.Format(1000)) {
		t.Fatal("live mirror mutated captured state")
	}
	if cols, rows := capture.Size(); cols != 80 || rows != 24 {
		t.Fatal(cols, rows)
	}
}

func TestMirrorCaptureAndSubscribeDoesNotWaitForBusyRawRing(t *testing.T) {
	m := newMirror(80, 24, NewRing(DefaultMaxLines, DefaultMaxBytes))
	m.ringMu.Lock()
	locked := true
	defer func() {
		if locked {
			m.ringMu.Unlock()
		}
	}()
	fed := make(chan struct{})
	go func() { m.feed([]byte("SNAPSHOT-BARRIER")); close(fed) }()
	deadline := time.Now().Add(time.Second)
	for !strings.Contains(string(m.capture().Format(0)), "SNAPSHOT-BARRIER") {
		if time.Now().After(deadline) {
			t.Fatal("reader did not parse before raw ring push")
		}
		time.Sleep(time.Millisecond)
	}
	done := make(chan OutputSnapshot, 1)
	go func() { done <- m.snapshotAndSubscribe(100) }()
	var snapshot OutputSnapshot
	select {
	case snapshot = <-done:
	case <-time.After(time.Second):
		t.Fatal("busy raw ring blocked coherent snapshot")
	}
	defer snapshot.Output.Close()
	if !strings.Contains(string(snapshot.Data), "SNAPSHOT-BARRIER") {
		t.Fatal("missing capture marker")
	}
	m.ringMu.Unlock()
	locked = false
	<-fed
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if data, err := snapshot.Output.Recv(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("captured data replayed in receiver: %q %v", data, err)
	}
	m.feed([]byte("-NEXT"))
	ctx2, cancel2 := context.WithTimeout(context.Background(), time.Second)
	defer cancel2()
	data, err := snapshot.Output.Recv(ctx2)
	if err != nil || string(data) != "-NEXT" {
		t.Fatal(string(data), err)
	}
}

func TestMirrorResetInitialSeedsRingButReconnectOnlyRepaintsScreen(t *testing.T) {
	source := vt.New(5, 20, 100)
	source.Process([]byte("history-a\r\nhistory-b\r\nthird\r\nfourth\r\nfifth\r\nTAIL"))
	snapshot := source.Capture().Snapshot(100)
	m := newMirror(20, 5, NewRing(DefaultMaxLines, DefaultMaxBytes))
	sub := m.output.subscribe()
	defer sub.Close()
	m.resetTo(20, 5, snapshot, true)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	initial, err := sub.Recv(ctx)
	if err != nil || !bytes.Equal(initial, snapshot) {
		t.Fatal("adoption did not publish supplied snapshot", err)
	}
	m.ringMu.Lock()
	before := m.ring.Tail(10000)
	m.ringMu.Unlock()
	if !bytes.Equal(before, snapshot) {
		t.Fatal("initial adoption did not seed raw search ring")
	}
	m.resetTo(20, 5, snapshot, false)
	repaint, err := sub.Recv(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(repaint), "history-a") || !strings.Contains(string(repaint), "TAIL") {
		t.Fatalf("resync appended saved history: %q", repaint)
	}
	if !bytes.Equal(repaint, m.capture().Format(0)) {
		t.Fatal("resync was not exact source screen-only formatter")
	}
	m.ringMu.Lock()
	after := m.ring.Tail(10000)
	m.ringMu.Unlock()
	if !bytes.Equal(before, after) {
		t.Fatal("reconnect duplicated history in raw search")
	}
	m.resetTo(0, 65535, nil, false)
	if c, r := m.capture().Size(); c != 2 || r != 300 {
		t.Fatal("holder grid not clamped", c, r)
	}
}

func TestMirrorResizeRollbackDoesNotUndoNewerSize(t *testing.T) {
	m := newMirror(80, 24, NewRing(10, 1024))
	failure := errors.New("ioctl failed")
	if err := m.resize(100, 40, func() error { return failure }); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if c, r := m.capture().Size(); c != 80 || r != 24 {
		t.Fatal("failed ioctl left mirror resized", c, r)
	}
	called := 0
	if err := m.resize(80, 24, func() error { called++; return nil }); err != nil || called != 0 {
		t.Fatal("same grid touched backend", err, called)
	}
	entered := make(chan struct{})
	release := make(chan struct{})
	result := make(chan error, 1)
	go func() { result <- m.resize(90, 30, func() error { close(entered); <-release; return failure }) }()
	<-entered
	if err := m.resize(110, 45, func() error { return nil }); err != nil {
		t.Fatal(err)
	}
	close(release)
	if err := <-result; !errors.Is(err, failure) {
		t.Fatal(err)
	}
	if c, r := m.capture().Size(); c != 110 || r != 45 {
		t.Fatal("old failed ioctl undid newer mirror", c, r)
	}
	if err := m.resize(1, 24, func() error { t.Fatal("invalid grid reached ioctl"); return nil }); err == nil {
		t.Fatal("invalid grid accepted")
	}
}

func TestMirrorHistoryCapMemoryAndBackdatedClock(t *testing.T) {
	m := newMirror(200, 10, NewRing(10, 1024))
	for i := 0; i < 4200; i++ {
		m.feed([]byte(fmt.Sprintf("line %014d\r\n", i)))
	}
	h := &Handle{state: &processState{mirror: m}}
	stats := h.EmulatorStats()
	if stats.ScrollbackRows != 4000 || stats.ScrollbackCap != 4000 || stats.ScrollbackBytes >= 3*1024*1024 {
		t.Fatalf("%+v", stats)
	}
	h.SetHistoryCap(1000)
	if stats := h.EmulatorStats(); stats.ScrollbackRows != 1000 || stats.ScrollbackCap != 1000 {
		t.Fatalf("%+v", stats)
	}
	h.SetHistoryCap(0)
	if h.EmulatorStats().ScrollbackCap != 1 {
		t.Fatal("zero cap not clamped")
	}
	h.SetHistoryCap(1 << 30)
	if h.EmulatorStats().ScrollbackCap != 4000 {
		t.Fatal("large cap not clamped")
	}
	m.backdate(37 * time.Second)
	age := time.Since(h.LastOutputAt())
	if age < 37*time.Second || age > 38*time.Second || h.Uptime() < 37*time.Second {
		t.Fatal("adoption idle clock restarted", age, h.Uptime())
	}
}
