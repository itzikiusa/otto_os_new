package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"testing"
	"time"
)

func TestDriverRunsReviewWhileInventoryIsBusyAndCancelsByID(t *testing.T) {
	stdin, send := io.Pipe()
	stdout, receive := io.Pipe()
	defer send.Close()
	defer stdout.Close()
	timer := time.AfterFunc(5*time.Second, func() { _ = stdout.Close(); _ = send.Close() })
	defer timer.Stop()
	started, cancelled := make(chan struct{}), make(chan struct{})
	done := make(chan error, 1)
	go func() {
		done <- serveDriver(stdin, receive, func(ctx context.Context, request operationInput, _ json.RawMessage) response {
			if request.Operation == "file_inventory" {
				close(started)
				<-ctx.Done()
				close(cancelled)
			}
			return response{Version: protocolVersion, Output: request.Path}
		})
		_ = receive.Close()
	}()
	await := func(ch <-chan struct{}, event string) {
		t.Helper()
		select {
		case <-ch:
		case <-time.After(3 * time.Second):
			t.Fatalf("worker did not %s", event)
		}
	}
	request := func(id int, operation string) {
		t.Helper()
		if _, err := fmt.Fprintf(send, `{"version":1,"id":%d,"operation":%q,"path":"fixture"}`+"\n", id, operation); err != nil {
			t.Fatal(err)
		}
	}
	replies := bufio.NewReader(stdout)
	read := func() driverReply {
		t.Helper()
		value, err := replies.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var result driverReply
		if err := json.Unmarshal(value, &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	request(1, "file_inventory")
	await(started, "start the inventory")
	request(2, "static_review")
	if got := read(); got.ID != 2 || got.Output != "fixture" || got.Error != nil {
		t.Fatalf("review was not delivered ahead of the blocked inventory: %#v", got)
	}
	request(3, "file_inventory")
	if got := read(); got.ID != 3 || got.Error == nil || got.Error.Code != "conflict" {
		t.Fatalf("an already busy operation was not rejected promptly: %#v", got)
	}
	request(1, "cancel")
	await(cancelled, "cancel the targeted inventory")
	_ = send.Close()
	if x, err := replies.ReadByte(); err != io.EOF {
		t.Fatalf("cancelled request emitted unexpected bytes: %d, %v", x, err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

// The receiver can submit another request as soon as it has read the reply.
// Hold the writer after delivering bytes to expose a stale operation claim.
type heldFirstWrite struct {
	io.Writer
	release <-chan struct{}
	written bool
}

func (out *heldFirstWrite) Write(body []byte) (int, error) {
	n, err := out.Writer.Write(body)
	if !out.written {
		out.written = true
		<-out.release
	}
	return n, err
}

func TestDriverAllowsNextOperationAtReplyDelivery(t *testing.T) {
	stdin, send := io.Pipe()
	stdout, receive := io.Pipe()
	defer send.Close()
	defer stdout.Close()
	release := make(chan struct{})
	firstReleased := false
	defer func() {
		if !firstReleased {
			close(release)
		}
	}()
	started := make(chan string, 2)
	done := make(chan error, 1)
	go func() {
		done <- serveDriver(stdin, &heldFirstWrite{Writer: receive, release: release}, func(_ context.Context, input operationInput, _ json.RawMessage) response {
			started <- input.Path
			return response{Version: protocolVersion, Output: input.Path}
		})
		_ = receive.Close()
	}()
	reader := bufio.NewReader(stdout)
	for id, value := range []string{"first", "second"} {
		if _, err := fmt.Fprintf(send, `{"version":1,"id":%d,"operation":"static_review","path":%q}`+"\n", id+1, value); err != nil {
			t.Fatal(err)
		}
		select {
		case got := <-started:
			if got != value {
				t.Fatalf("operation started with %q, want %q", got, value)
			}
		case <-time.After(time.Second):
			t.Fatalf("completed reply still blocked %s", value)
		}
		if id == 1 {
			close(release)
			firstReleased = true
		}
		frame, err := reader.ReadBytes('\n')
		if err != nil {
			t.Fatal(err)
		}
		var result driverReply
		if err := json.Unmarshal(frame, &result); err != nil || result.ID != uint64(id+1) || result.Error != nil {
			t.Fatalf("unexpected reply %s, %v", frame, err)
		}
	}
	_ = send.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
