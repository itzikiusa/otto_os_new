package httphead

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func dispatchFixturePOST(origin string, id uint64, timeoutMS int) map[string]any {
	frame := fixtureGetFrame(origin, id, timeoutMS)
	frame["operation"] = "post"
	frame["body_mode"] = "raw"
	frame["body"] = []byte("one approved write")
	frame["headers"] = []requestHeader{{Key: "Accept-Encoding", Value: "identity"}}
	return frame
}

type lostPOSTReply struct {
	attempted chan []byte
}

func (out lostPOSTReply) Write(frame []byte) (int, error) {
	select {
	case out.attempted <- bytes.Clone(frame):
	default:
	}
	return 0, io.ErrClosedPipe
}

func TestPreparedPOSTLostHeadReplyClosesCommittedSocket(t *testing.T) {
	var commits atomic.Int32
	peerDone := make(chan error, 1)
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || string(body) != "one approved write" {
			peerDone <- fmt.Errorf("invalid fixture commit: %q, %s, %v", body, r.Method, err)
			return
		}
		commits.Add(1)
		conn, peer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			peerDone <- err
			return
		}
		defer conn.Close()
		if err := writeFixtureResponse(peer, "HTTP/1.1 201 Created\r\nContent-Length: 4\r\n\r\n", nil); err != nil {
			peerDone <- err
			return
		}
		if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
			peerDone <- err
			return
		}
		if _, err := peer.ReadByte(); !closedFixtureSocket(err) {
			peerDone <- fmt.Errorf("socket remained open after the head output failed: %v", err)
			return
		}
		peerDone <- nil
	}))
	t.Cleanup(origin.Close)
	input, frames := io.Pipe()
	attempted := make(chan []byte, 1)
	workerExit := make(chan error, 1)
	go func() { workerExit <- Serve(input, lostPOSTReply{attempted: attempted}) }()
	t.Cleanup(func() {
		_ = frames.Close()
		if err := <-workerExit; err != nil {
			t.Errorf("fixture worker exit: %v", err)
		}
	})
	frame := dispatchFixturePOST(origin.URL, 1, 2000)
	frame["version"] = 1
	if err := json.NewEncoder(frames).Encode(frame); err != nil {
		t.Fatal(err)
	}
	select {
	case raw := <-attempted:
		var reply getFixtureReply
		if err := json.Unmarshal(raw, &reply); err != nil {
			t.Fatal(err)
		}
		if head := decodeGetReply[getHead](t, reply); head.Status != 201 {
			t.Fatalf("lost reply was not the committed response head: %+v", head)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("fixture worker never attempted the response")
	}
	waitPostPeer(t, peerDone)
	if got := commits.Load(); got != 1 {
		t.Fatalf("lost response attempted %d commits", got)
	}
}

func TestPreparedPOSTSaturationRejectsBeforeDial(t *testing.T) {
	var admitted, denied atomic.Int32
	release := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/must-not-dial" {
			denied.Add(1)
		} else {
			admitted.Add(1)
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || string(body) != "one approved write" {
			t.Errorf("invalid fixture request: %q, %s, %v", body, r.Method, err)
			return
		}
		w.Header().Set("Content-Length", "1")
		w.WriteHeader(http.StatusCreated)
		w.(http.Flusher).Flush()
		select {
		case <-release:
			_, _ = io.WriteString(w, "x")
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(origin.Close)
	send, receive := openGetFixtureWorker(t)
	for id := uint64(1); id <= maxInFlight; id++ {
		send(dispatchFixturePOST(origin.URL+"/held", id, 10_000))
		head := decodeGetReply[getHead](t, receive())
		if head.StreamID != id || head.Status != 201 {
			t.Fatalf("admitted stream changed: %+v", head)
		}
	}
	send(dispatchFixturePOST(origin.URL+"/must-not-dial", 17, 2000))
	if busy := receive(); busy.ID != 17 || busy.Error == nil || busy.Error.Detail != "post_busy" {
		t.Fatalf("expected a pre-dial saturation error, got %+v", busy)
	}
	close(release)
	for pull := uint64(20); ; pull++ {
		send(map[string]any{"operation": "get_next", "stream_id": 1, "id": pull, "max_bytes": 128})
		chunk := decodeGetReply[getChunk](t, receive())
		if chunk.Done {
			break
		}
		if pull >= 21 {
			t.Fatal("the one-byte stream did not drain")
		}
	}
	send(dispatchFixturePOST(origin.URL+"/later", 22, 2000))
	if recovered := decodeGetReply[getHead](t, receive()); recovered.Status != 201 || recovered.StreamID != 22 {
		t.Fatalf("worker did not recover after one stream ended: %+v", recovered)
	}
	if admitted.Load() != maxInFlight+1 || denied.Load() != 0 {
		t.Fatalf("admitted paths received %d requests, denied path received %d", admitted.Load(), denied.Load())
	}
}
