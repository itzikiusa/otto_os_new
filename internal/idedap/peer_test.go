package idedap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"testing"
	"time"

	"otto/internal/lsp"
)

func TestDelveLaunchCanRespondAfterConfiguration(t *testing.T) {
	client, adapter := net.Pipe()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	t.Cleanup(func() { _ = client.Close(); _ = adapter.Close() })
	deadline, _ := ctx.Deadline()
	_ = client.SetDeadline(deadline)
	_ = adapter.SetDeadline(deadline)

	peer := NewPeer(client, client)
	finished := make(chan error, 1)
	go func() { finished <- peer.Serve(ctx) }()
	handled := make(chan error, 1)
	go func() {
		defer adapter.Close()
		r := bufio.NewReader(adapter)
		launch, err := readTestRequest(r, "launch")
		if err != nil {
			handled <- err
			return
		}
		if err = writeTestMessage(adapter, Message{Type: "event", Event: "initialized"}); err != nil {
			handled <- err
			return
		}
		breakpoints, err := readTestRequest(r, "setBreakpoints")
		if err != nil {
			handled <- err
			return
		}
		ok := true
		if err = writeTestMessage(adapter, Message{Type: "response", RequestSeq: breakpoints.Seq, Command: breakpoints.Command, Success: &ok}); err != nil {
			handled <- err
			return
		}
		done, err := readTestRequest(r, "configurationDone")
		if err != nil {
			handled <- err
			return
		}
		if launch.Seq != 1 || breakpoints.Seq != 2 || done.Seq != 3 {
			handled <- fmt.Errorf("unexpected request ordering: %d %d %d", launch.Seq, breakpoints.Seq, done.Seq)
			return
		}
		if err = writeTestMessage(adapter, Message{Type: "response", RequestSeq: done.Seq, Command: done.Command, Success: &ok}); err != nil {
			handled <- err
			return
		}
		handled <- writeTestMessage(adapter, Message{Type: "response", RequestSeq: launch.Seq, Command: launch.Command, Success: &ok})
	}()
	launch, err := peer.Send(ctx, "launch", map[string]string{"mode": "exec", "program": "/fixture/child"})
	if err != nil {
		t.Fatal(err)
	}
	select {
	case notice := <-peer.Notices():
		if notice.Event != "initialized" {
			t.Fatalf("expected initialized before launch response: %+v", notice)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	for _, command := range []string{"setBreakpoints", "configurationDone"} {
		reply, err := peer.Send(ctx, command, nil)
		if err != nil {
			t.Fatal(err)
		}
		message, err := reply.Await(ctx)
		if err != nil || message.Success == nil || !*message.Success || message.Command != command {
			t.Fatalf("%s response: %+v %v", command, message, err)
		}
	}
	message, err := launch.Await(ctx)
	if err != nil || message.Success == nil || !*message.Success || message.RequestSeq != 1 {
		t.Fatalf("launch response: %+v %v", message, err)
	}
	if err := <-handled; err != nil {
		t.Fatal(err)
	}
	if err := <-finished; !errors.Is(err, io.EOF) {
		t.Fatalf("unexpected adapter terminal state: %v", err)
	}
}

func TestLateResponseCannotCompleteANewerRequest(t *testing.T) {
	var wire bytes.Buffer
	peer := NewPeer(&wire, io.Discard)
	ctx := context.Background()
	old, err := peer.Send(ctx, "variables", nil)
	if err != nil {
		t.Fatal(err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := old.Await(cancelled); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled reply: %v", err)
	}
	next, err := peer.Send(ctx, "variables", nil)
	if err != nil {
		t.Fatal(err)
	}
	ok := true
	for _, seq := range []int64{old.seq, next.seq} {
		if err := writeTestMessage(&wire, Message{Type: "response", RequestSeq: seq, Command: "variables", Success: &ok}); err != nil {
			t.Fatal(err)
		}
	}
	if err := peer.Serve(ctx); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	message, err := next.Await(ctx)
	if err != nil || message.RequestSeq != next.seq {
		t.Fatalf("newer request received the wrong reply: %+v %v", message, err)
	}
	if _, err := old.Await(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("late response changed the cancelled result: %v", err)
	}
}

func TestDAPProtocolFailureCompletesAllPendingRequests(t *testing.T) {
	var wire bytes.Buffer
	peer := NewPeer(&wire, io.Discard)
	ctx := context.Background()
	reply, err := peer.Send(ctx, "threads", nil)
	if err != nil {
		t.Fatal(err)
	}
	ok := true
	if err := writeTestMessage(&wire, Message{Type: "response", RequestSeq: reply.seq, Command: "stackTrace", Success: &ok}); err != nil {
		t.Fatal(err)
	}
	terminal := peer.Serve(ctx)
	if terminal == nil || errors.Is(terminal, io.EOF) {
		t.Fatalf("mismatched response should fail the session: %v", terminal)
	}
	if _, err := reply.Await(ctx); err != terminal {
		t.Fatalf("pending request received %v, want %v", err, terminal)
	}
	if _, err := peer.Send(ctx, "threads", nil); err != terminal {
		t.Fatalf("closed session admitted repeated request: %v", err)
	}
}

func readTestRequest(r *bufio.Reader, want string) (Message, error) {
	raw, err := lsp.ReadMessage(r)
	if err != nil {
		return Message{}, err
	}
	var message Message
	if err := json.Unmarshal(raw, &message); err != nil {
		return Message{}, err
	}
	if message.Type != "request" || message.Command != want {
		return Message{}, fmt.Errorf("received %q %q, want request %q", message.Type, message.Command, want)
	}
	return message, nil
}

func writeTestMessage(w io.Writer, message Message) error {
	raw, err := json.Marshal(message)
	if err != nil {
		return err
	}
	return lsp.WriteMessage(w, raw)
}
