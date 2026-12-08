package httphead

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

func TestSendCancelsOnePinnedConnection(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	seen := make(chan *http.Request, 1)
	closed := make(chan error, 1)
	go func() {
		conn, err := server.Accept()
		if err != nil {
			closed <- err
			return
		}
		defer conn.Close()
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		reader := bufio.NewReader(conn)
		req, err := http.ReadRequest(reader)
		if err != nil {
			closed <- err
			return
		}
		seen <- req
		_, err = reader.ReadByte()
		closed <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan *fault, 1)
	go func() {
		_, failure := (&connectionPool{}).send(ctx, request{URL: "http://" + server.Addr().String() + "/held", Address: server.Addr().String()})
		done <- failure
	}()
	select {
	case req := <-seen:
		if req.Method != http.MethodHead || req.URL.Path != "/held" {
			t.Fatalf("unexpected upstream request: %+v", req)
		}
	case <-ctx.Done():
		t.Fatal("the upstream never saw the HEAD request")
	}
	cancel()
	select {
	case issue := <-done:
		if issue == nil || issue.Detail != "head_cancelled" {
			t.Fatalf("wrong cancellation outcome: %+v", issue)
		}
	case <-time.After(time.Second):
		t.Fatal("worker did not complete after cancellation")
	}
	if err := <-closed; !errors.Is(err, io.EOF) {
		t.Fatalf("upstream socket did not receive EOF: %v", err)
	}
}

func TestSendRejectsAMismatchedDialPin(t *testing.T) {
	_, issue := (&connectionPool{}).send(context.Background(), request{
		URL: "http://127.0.0.1:42002/", Address: "127.0.0.1:42001",
	})
	if issue == nil || issue.Code != "invalid" {
		t.Fatalf("mismatched pin should fail before connecting: %+v", issue)
	}
}
