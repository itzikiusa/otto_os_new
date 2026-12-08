package mcpstdio

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestToolsActorGovernedEOFCancellationStillJoinsOwnedHTTP(t *testing.T) {
	started, stopped := make(chan struct{}), make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/mcp/otto-tools/invoke" {
			t.Errorf("unexpected transport path %s", r.URL)
			http.NotFound(w, r)
			return
		}
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-r.Context().Done()
		close(stopped)
	}))
	defer peer.Close()
	options, closed := toolsActorOptions(t, peer)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	input := strings.NewReader(`{"id":1,"method":"tools/call","params":{"name":"otto_api_upsert_request","arguments":{"name":"Fixture","url":"https://example.invalid"}}}` + "\n")
	var output bytes.Buffer
	var reads, writes atomic.Int32
	done := make(chan error, 1)
	go func() {
		done <- RunTools(ctx, ToolsIO{Reader: input, Writer: &output, InterruptRead: func() { reads.Add(1) }, InterruptWrite: func() { writes.Add(1) }}, options)
	}()
	select {
	case <-started:
	case <-time.After(3 * time.Second):
		t.Fatal("accepted governed request never started")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("owner cancellation waited for approval drain budget")
	}
	select {
	case <-stopped:
	case <-time.After(time.Second):
		t.Fatal("owned HTTP cancellation did not reach the peer")
	}
	if output.Len() != 0 || closed.Load() != 1 || reads.Load() > 1 || writes.Load() > 1 {
		t.Fatalf("cancellation ownership changed: output=%d clients=%d readInterrupts=%d writeInterrupts=%d", output.Len(), closed.Load(), reads.Load(), writes.Load())
	}
}
