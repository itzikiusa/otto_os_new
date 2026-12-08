package session

import (
	"context"
	"encoding/base64"
	"testing"
	"time"
)

func TestRoomInputDecodesExistingTerminalWireFormat(t *testing.T) {
	data, err := DecodeInput("aGVsbG8NCg==")
	if err != nil || string(data) != "hello\r\n" {
		t.Fatal("terminal data", err)
	}
	for _, raw := range []string{"%invalid", "aGVsbG8NCg==\n", base64.StdEncoding.EncodeToString(make([]byte, 32769))} {
		if _, err := DecodeInput(raw); err == nil {
			t.Fatal("invalid or oversized input accepted")
		}
	}
}
func TestRoomTerminalFlowFramesNeedNoDriverEpoch(t *testing.T) {
	for _, raw := range []string{`{"type":"pause"}`, `{"type":"resume"}`, `{"type":"resync","lines":1000}`} {
		frame, err := DecodeTerminalFrame([]byte(raw))
		if err != nil || frame.GrantEpoch != 0 {
			t.Fatal("non-driver flow frame", err)
		}
	}
}
func TestRoomTerminalCreditFramesNeedNoDriverEpoch(t *testing.T) {
	for _, tt := range []struct {
		raw           string
		window, bytes uint64
	}{{`{"type":"credit","window":1048576}`, 1048576, 0}, {`{"type":"credit"}`, 0, 0}, {`{"type":"ack","bytes":65536}`, 0, 65536}} {
		frame, err := DecodeTerminalFrame([]byte(tt.raw))
		if err != nil || frame.Window != tt.window || frame.Bytes != tt.bytes {
			t.Fatal("credit contract", err)
		}
	}
	if _, err := DecodeTerminalFrame([]byte(`{"type":"ack","bytes":1,"grant_epoch":3}`)); err == nil {
		t.Fatal("credit accepted extra driver field")
	}
}
func TestRoomResyncBurstsCoalesceWithoutStarvingRecovery(t *testing.T) {
	now := time.Now()
	var q ResyncQueue
	q.Request(100, now)
	if lines, ok := q.TakeReady(now); !ok || lines != 100 {
		t.Fatal("first recovery not immediate")
	}
	q.Request(200, now.Add(10*time.Millisecond))
	for ms := 11; ms < 500; ms++ {
		at := now.Add(time.Duration(ms) * time.Millisecond)
		q.Request(^uint64(0), at)
		if _, ok := q.TakeReady(at); ok {
			t.Fatal("resync escaped interval")
		}
		if deadline := q.Deadline(); deadline == nil || !deadline.Equal(now.Add(ResyncInterval)) {
			t.Fatal("recovery deadline starved")
		}
	}
	if n, ok := q.TakeReady(now.Add(ResyncInterval)); !ok || n != 10000 {
		t.Fatal("coalesced recovery")
	}
	if _, ok := q.TakeReady(now.Add(ResyncInterval)); ok {
		t.Fatal("duplicate recovery")
	}
	q.Request(0, now.Add(ResyncInterval))
	if deadline := q.Deadline(); deadline == nil || !deadline.Equal(now.Add(2*ResyncInterval)) {
		t.Fatal("zero-line recovery deadline")
	}
	if n, ok := q.TakeReady(now.Add(2 * ResyncInterval)); !ok || n != 0 {
		t.Fatal("zero-line recovery lost")
	}
}
func TestRoomResumeRequestsOneSnapshotOnlyWhenOutputSkipped(t *testing.T) {
	var flow FlowGate
	now := time.Now()
	flow.Pause(now)
	if flow.resumePending(false) {
		t.Fatal("quiet pause requested snapshot")
	}
	flow.Pause(now)
	if !flow.resumePending(true) {
		t.Fatal("pending output did not resync")
	}
	if flow.resumePending(true) {
		t.Fatal("duplicate resume requested snapshot")
	}
	if flow.Deadline() != nil {
		t.Fatal("resume left pause active")
	}
}
func TestRoomRepeatedPauseRearmsAutoResume(t *testing.T) {
	var flow FlowGate
	now := time.Now()
	flow.Pause(now)
	first := flow.Deadline()
	flow.Pause(now.Add(time.Millisecond))
	second := flow.Deadline()
	if first == nil || second == nil || !second.After(*first) || !second.After(now.Add(time.Second)) {
		t.Fatal("repeated pause failed to rearm")
	}
	at := time.Now()
	flow.pausedUntil = &at
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := FlowDeadline(ctx, flow.Deadline()); err != nil {
		t.Fatal(err)
	}
	if !flow.resumePending(true) || flow.Deadline() != nil {
		t.Fatal("expired pause did not resume")
	}
}
