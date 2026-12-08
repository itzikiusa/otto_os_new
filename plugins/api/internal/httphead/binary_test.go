package httphead

import (
	"bufio"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type binaryTestConnection struct {
	send   func(map[string]any)
	reader *bufio.Reader
}

func binaryTestWorker(t *testing.T) binaryTestConnection {
	t.Helper()
	input, requests := io.Pipe()
	responses, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(input, output)
		_ = output.Close()
	}()
	t.Cleanup(func() {
		_ = responses.Close()
		_ = requests.Close()
		if err := <-done; err != nil {
			t.Errorf("worker exit: %v", err)
		}
	})
	enc := json.NewEncoder(requests)
	return binaryTestConnection{
		send: func(frame map[string]any) {
			t.Helper()
			frame["version"] = 1
			if err := enc.Encode(frame); err != nil {
				t.Fatal(err)
			}
		},
		reader: bufio.NewReader(responses),
	}
}

func (worker binaryTestConnection) reply(t *testing.T) getFixtureReply {
	t.Helper()
	var res getFixtureReply
	line, err := worker.reader.ReadBytes('\n')
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(line, &res); err != nil {
		t.Fatalf("invalid metadata: %v", err)
	}
	return res
}

func (worker binaryTestConnection) packet(t *testing.T, requestID uint64) []byte {
	t.Helper()
	first, err := worker.reader.Peek(1)
	if err != nil {
		t.Fatal(err)
	}
	if first[0] != 0 {
		return nil
	}
	var header [13]byte
	if _, err := io.ReadFull(worker.reader, header[:]); err != nil {
		t.Fatal(err)
	}
	id, length := binary.BigEndian.Uint64(header[1:9]), binary.BigEndian.Uint32(header[9:13])
	if id != requestID || length == 0 || length > 64*1024 {
		t.Fatalf("invalid binary frame header: id=%d, length=%d", id, length)
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(worker.reader, payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestBinaryBodyRespectsBudgetAfterEarlyHeaders(t *testing.T) {
	release := make(chan struct{})
	closed := make(chan struct{})
	var seen atomic.Int32
	upstream := strings.Repeat("xx\x00y", 60_000)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		defer close(closed)
		w.Header().Set("Set-Cookie", "fixture=early; Path=/")
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(w, upstream)
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(server.Close)
	worker := binaryTestWorker(t)
	worker.send(fixtureGetFrame(server.URL+"/not-yet-sent", 1, 1500))
	response := decodeGetReply[head](t, worker.reply(t))
	if response.Status != 200 {
		t.Fatalf("HEAD metadata not delivered: %+v", response)
	}
	const budget = 170_003
	worker.send(map[string]any{"operation": "get_body", "id": 2, "stream_id": 1, "max_bytes": budget})
	close(release)
	var got strings.Builder
	for packet := worker.packet(t, 2); packet != nil; packet = worker.packet(t, 2) {
		got.Write(packet)
	}
	terminal := decodeGetReply[struct{ Done, Capped bool }](t, worker.reply(t))
	if !terminal.Done || !terminal.Capped || got.String() != upstream[:budget] {
		t.Fatalf("cap mismatch: terminal=%+v, got %d bytes", terminal, got.Len())
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("upstream stream was not released")
	}
	if seen.Load() != 1 {
		t.Fatalf("request was repeated: %d attempts", seen.Load())
	}
}

func TestBinaryCancellationAfterPayloadClosesPeerWithoutRepeatingGET(t *testing.T) {
	closed := make(chan struct{})
	var seen atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		defer close(closed)
		w.Header().Set("Content-Length", "11")
		_, _ = io.WriteString(w, "first")
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	t.Cleanup(server.Close)
	worker := binaryTestWorker(t)
	worker.send(fixtureGetFrame(server.URL+"/held", 1, 1500))
	decodeGetReply[head](t, worker.reply(t))
	worker.send(map[string]any{"operation": "get_body", "id": 2, "stream_id": 1, "max_bytes": 11})
	if payload := worker.packet(t, 2); string(payload) != "first" {
		t.Fatalf("partial body not streamed before cancellation: %q", payload)
	}
	worker.send(map[string]any{"operation": "cancel", "id": 2})
	terminal := worker.reply(t)
	if terminal.ID != 2 || terminal.Error == nil || terminal.Error.Detail != "get_cancelled" {
		t.Fatalf("expected a typed terminal cancellation, got %+v", terminal)
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("upstream socket remained open after cancellation")
	}
	if seen.Load() != 1 {
		t.Fatalf("request was repeated: %d attempts", seen.Load())
	}
}

func TestBinaryReuseRequiresFullEOFAndTheSameScope(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Peer", r.RemoteAddr)
		w.Header().Set("Content-Length", "4")
		_, _ = io.WriteString(w, "full")
	}))
	t.Cleanup(server.Close)
	worker := binaryTestWorker(t)
	var id uint64
	call := func(scope string, budget int) string {
		t.Helper()
		id++
		frame := fixtureGetFrame(server.URL+"/reuse", id, 1500)
		frame["pool_scope"] = base64.StdEncoding.EncodeToString([]byte(strings.Repeat(scope, 32)))
		worker.send(frame)
		var peer string
		for _, h := range decodeGetReply[head](t, worker.reply(t)).Headers {
			if h.Key == "x-peer" {
				peer = string(h.Value)
			}
		}
		if peer == "" {
			t.Fatal("missing connection witness")
		}
		id++
		worker.send(map[string]any{"operation": "get_body", "id": id, "stream_id": id - 1, "max_bytes": budget})
		for worker.packet(t, id) != nil {
		}
		response := decodeGetReply[struct{ Done, Capped bool }](t, worker.reply(t))
		if !response.Done || response.Capped != (budget < 4) {
			t.Fatalf("unexpected terminal outcome: %+v", response)
		}
		return peer
	}
	first := call("a", 5)
	if !supportsIdleReuse {
		if call("a", 5) == first {
			t.Fatal("unexpected reuse on this platform")
		}
		return
	}
	if next := call("a", 5); next != first {
		t.Fatalf("same scoped body completed on %q, want %q", next, first)
	}
	if other := call("b", 5); other == first {
		t.Fatal("another scope inherited the first connection")
	}
	if capped := call("a", 2); capped != first {
		t.Fatal("prior fully consumed same-scope connection was lost")
	}
	if reopened := call("a", 5); reopened == first {
		t.Fatal("a connection stopped at the byte budget was reused")
	}
}
