//go:build (darwin || linux) && cgo

package pty

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"net"
	"strings"
	"sync"
	"testing"
	"time"
)

type delayedPTYWriter struct {
	input   *inputQueue
	release chan struct{}
	fail    bool
}

func (w *delayedPTYWriter) Write(data []byte) (int, error) {
	err := w.input.write(data)
	<-w.release
	if w.fail {
		return 0, errors.New("controlled tty write failure")
	}
	if err != nil {
		return 0, err
	}
	return len(data), nil
}
func nextControl(t *testing.T, conn net.Conn) (byte, []byte) {
	t.Helper()
	for {
		kind, data, err := readFrame(conn)
		if err != nil {
			t.Fatal(err)
		}
		if kind != frameOutput {
			return kind, data
		}
	}
}
func attachPipe(t *testing.T, h *Handle) (net.Conn, <-chan struct{}) {
	t.Helper()
	client, server := net.Pipe()
	shared := newHolderServer(h, HolderSpawn{Meta: json.RawMessage("null")})
	done := make(chan struct{})
	go func() { shared.serveClient(server); close(done) }()
	t.Cleanup(func() {
		client.Close()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Error("holder client handler leaked")
		}
	})
	client.SetDeadline(time.Now().Add(4 * time.Second))
	if err := writeFrame(client, frameHello, []byte(`{"proto_major":1}`)); err != nil {
		t.Fatal(err)
	}
	if kind, _ := nextControl(t, client); kind != frameHelloAck {
		t.Fatal(kind)
	}
	if kind, _ := nextControl(t, client); kind != frameSnapshot {
		t.Fatal(kind)
	}
	return client, done
}
func TestHolderInputCompletionPrecedesExitAndHasBoundedSettlement(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		fail, stuck, disconnect bool
	}{{"delivered", false, false, false}, {"failed", true, false, false}, {"stuck", false, true, false}, {"disconnected", false, true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			h := fixture(t, `stty -echo; printf 'READY\n'; IFS= read -r line; exit 0`, 80, 24)
			waitTail(t, h, "READY")
			original := h.state.input
			release := make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			defer unblock()
			defer original.close()
			h.state.input = newInputQueue(&delayedPTYWriter{input: original, release: release, fail: tc.fail}, h.state.mirror.echo)
			client, done := attachPipe(t, h)
			payload := make([]byte, 8)
			binary.BigEndian.PutUint64(payload, 7)
			payload = append(payload, "exit\n"...)
			if err := writeFrame(client, frameInput, payload); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			if code, err := h.Wait(ctx); err != nil || code != 0 {
				t.Fatal(code, err)
			}
			if tc.disconnect {
				client.Close()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					t.Fatal("disconnected handler waited on stuck input")
				}
				return
			}
			if !tc.stuck {
				client.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
				if _, _, err := readFrame(client); err == nil {
					t.Fatal("EXITED overtook unfinished input")
				}
				client.SetReadDeadline(time.Now().Add(3 * time.Second))
				unblock()
				kind, payload := nextControl(t, client)
				if kind != frameInputAck {
					t.Fatal("exit overtook ACK", kind)
				}
				var ack InputAck
				if err := json.Unmarshal(payload, &ack); err != nil {
					t.Fatal(err)
				}
				if ack.Seq != 7 || !ack.Closed {
					t.Fatalf("%+v", ack)
				}
				if tc.fail {
					if ack.Error == nil || !strings.Contains(*ack.Error, "controlled tty write failure") {
						t.Fatalf("%+v", ack)
					}
				} else if ack.Error != nil {
					t.Fatal(*ack.Error)
				}
			}
			kind, _ := nextControl(t, client)
			if kind != frameExited {
				t.Fatal("stuck input gained success ACK or exit missing", kind)
			}
		})
	}
}

func TestHolderReadsKillBeforeLargeSnapshotWriteCompletes(t *testing.T) {
	h := fixture(t, `printf 'READY\n'; while IFS= read -r line; do :; done`, 80, 24)
	waitTail(t, h, "READY")
	client, server := net.Pipe()
	shared := newHolderServer(h, HolderSpawn{Meta: json.RawMessage("null")})
	done := make(chan struct{})
	go func() { shared.serveClient(server); close(done) }()
	defer client.Close()
	client.SetDeadline(time.Now().Add(3 * time.Second))
	if err := writeFrame(client, frameHello, []byte(`{"proto_major":1}`)); err != nil {
		t.Fatal(err)
	}
	kind, _, err := readFrame(client)
	if err != nil || kind != frameHelloAck {
		t.Fatal(kind, err)
	}
	// net.Pipe has no buffered writer: SNAPSHOT cannot finish until we read it.
	// Control reads must already be active despite that blocked snapshot write.
	if err := writeFrame(client, frameKill, nil); err != nil {
		t.Fatal("KILL left unread behind snapshot", err)
	}
	if err := writeFrame(client, frameRelease, nil); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := h.Wait(ctx); err != nil {
		t.Fatal(err)
	}
	client.Close()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("blocked snapshot handler leaked")
	}
}

// Preserve the distinction at the actual queue writer, not just a standalone
// error conversion: transient/reset/unknown delivery must not kill later jobs.
type oneFailureWriter struct {
	mu      sync.Mutex
	failure error
	written int
}

func (w *oneFailureWriter) Write(data []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.failure != nil {
		err := w.failure
		w.failure = nil
		return 0, err
	}
	w.written += len(data)
	return len(data), nil
}
func TestHeldQueueSurvivesDeliveryUnknownAndConnectionReset(t *testing.T) {
	for _, failure := range []error{settleSentInput(errHolderConnectionReset), errHolderConnectionReset} {
		writer := &oneFailureWriter{failure: failure}
		q := newInputQueue(writer, newEchoClock())
		err := q.writeAsync(context.Background(), []byte("first"), time.Second, nil)
		if err == nil {
			t.Fatal("held failure reported delivery success")
		}
		if isDeliveryUnknown(failure) && !strings.Contains(err.Error(), "input delivery unknown — check the terminal before resending") {
			t.Fatal(err)
		}
		if err := q.writeAsync(context.Background(), []byte("second"), time.Second, nil); err != nil {
			t.Fatal("recoverable held failure closed queue", err)
		}
		q.close()
	}
}

func TestHolderUnboundedQueueDoesNotLoseConcurrentWake(t *testing.T) {
	// Acks and inbound INPUT use source unbounded channels. A producer racing
	// the consumer's empty check must never strand a message until a later push.
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	q := newHolderQueue[int]()
	demand := make(chan struct{})
	producerDone := make(chan struct{})
	go func() {
		defer close(producerDone)
		for i := 0; i < 20000; i++ {
			select {
			case <-demand:
				q.push(i)
			case <-ctx.Done():
				return
			}
		}
	}()
	for i := 0; i < 20000; i++ {
		select {
		case demand <- struct{}{}:
		case <-ctx.Done():
			t.Fatal("producer stalled", i, ctx.Err())
		}
		value, ok := q.pop(ctx)
		if !ok || value != i {
			t.Fatalf("concurrent channel wake lost at %d (value=%d ok=%v): %v", i, value, ok, ctx.Err())
		}
	}
	<-producerDone
}

func TestCanceledHolderInputReceiverDoesNotTakeAnotherQueuedJob(t *testing.T) {
	q := newHolderQueue[int]()
	q.push(7)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if value, ok := q.pop(ctx); ok {
		t.Fatalf("canceled receiver took another accepted INPUT: %d", value)
	}
}
