package httphead

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestPreparedPOSTSendsExactBytesOnceAndReturnsUnfollowed307(t *testing.T) {
	var escaped atomic.Int32
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		escaped.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(other.Close)
	type wire struct {
		method  string
		target  string
		body    string
		headers string
		secret  string
		ct      string
	}
	seen := make(chan wire, 4)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("upstream failed to read request: %v", err)
			return
		}
		seen <- wire{r.Method, r.URL.RequestURI(), string(body), strings.Join(r.Header.Values("X-Fixture"), ","),
			r.Header.Get("X-Fake-Key"), r.Header.Get("Content-Type")}
		if r.URL.Path == "/after-commit-eof" {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err != nil {
				t.Errorf("upstream failed to close committed exchange: %v", err)
				return
			}
			_ = conn.Close()
			return
		}
		if r.URL.Path == "/form" {
			w.Header().Set("Location", other.URL+"/never")
			w.WriteHeader(307)
			_, _ = io.WriteString(w, "original redirect")
			return
		}
		w.WriteHeader(201)
		_, _ = io.WriteString(w, "recorded once")
	}))
	t.Cleanup(server.Close)
	worker := binaryTestWorker(t)
	post := func(path, mode, body, contentType string, id uint64) map[string]any {
		frame := fixtureGetFrame(server.URL+path, id, 2000)
		frame["operation"] = "post"
		frame["body_mode"] = mode
		frame["body"] = []byte(body)
		frame["headers"] = []requestHeader{{Key: "X-Fixture", Value: "one"}, {Key: "X-Fixture", Value: "two"},
			{Key: "X-Fake-Key", Value: "synthetic"}, {Key: "Content-Type", Value: contentType},
			{Key: "Accept-Encoding", Value: "identity"}}
		return frame
	}
	form := "dup=one&dup=two&blank=&named+key=a%2Bb+c&unknown=%25ZZ&input=%E9%9B%AA+%2B%26"
	path := "/form?pre=old%2Fz&q=hello+world&q=a%2Fb%2B"
	contentType := "application/x-www-form-urlencoded"
	worker.send(post(path, "form", form, contentType, 1))
	response := decodeGetReply[getHead](t, worker.reply(t))
	if response.Status != 307 || response.RedirectPath != "" {
		t.Fatalf("POST preview changed redirect semantics: %+v", response)
	}
	if got := <-seen; got != (wire{"POST", path, form, "one,two", "synthetic", contentType}) {
		t.Fatalf("request bytes/metadata changed: %+v", got)
	}
	worker.send(map[string]any{"operation": "get_next", "stream_id": 1, "id": 2, "max_bytes": 128})
	chunk := decodeGetReply[getChunk](t, worker.reply(t))
	if string(chunk.Chunk) != "original redirect" || escaped.Load() != 0 {
		t.Fatalf("POST followed redirect or lost body: %+v, escaped=%d", chunk, escaped.Load())
	}

	worker.send(post("/after-commit-eof", "raw", "mutation once", "text/plain", 3))
	fault := worker.reply(t)
	if fault.Error == nil || fault.Error.Detail != "post_incomplete" {
		t.Fatalf("committed EOF lost typed fault: %+v", fault.Error)
	}
	if got := <-seen; got != (wire{"POST", "/after-commit-eof", "mutation once", "one,two", "synthetic", "text/plain"}) {
		t.Fatalf("committed request changed: %+v", got)
	}
	worker.send(post("/recover", "raw", "a\x00雪", "text/plain", 4))
	if response := decodeGetReply[getHead](t, worker.reply(t)); response.Status != 201 {
		t.Fatalf("worker did not recover after network fault: %+v", response)
	}
	if got := <-seen; got != (wire{"POST", "/recover", "a\x00雪", "one,two", "synthetic", "text/plain"}) {
		t.Fatalf("raw bytes changed: %+v", got)
	}
	if len(seen) != 0 || escaped.Load() != 0 {
		t.Fatal("POST used a second write after dispatch")
	}

	for i, frame := range []map[string]any{
		post("/must-not-dial", "multipart", "file bytes", "multipart/form-data", 5),
		post("/must-not-dial", "raw", strings.Repeat("x", 128*1024+1), "text/plain", 6),
		post("/must-not-dial", "form", form, "multipart/form-data", 7),
	} {
		worker.send(frame)
		got := worker.reply(t)
		if got.Error == nil || got.Error.Code != "invalid" {
			t.Fatalf("ineligible frame %d was accepted: %+v", i, got)
		}
	}
	if len(seen) != 0 {
		t.Fatal("an ineligible upload dialed the origin")
	}
}

func TestPreparedPOSTCancelClosesAcceptedRequestWithoutReplay(t *testing.T) {
	var attempts atomic.Int32
	received := make(chan string, 1)
	socketClosed := make(chan struct{})
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("read queued POST: %v", err)
			return
		}
		received <- string(body)
		<-r.Context().Done()
		close(socketClosed)
	}))
	t.Cleanup(origin.Close)
	worker := binaryTestWorker(t)
	frame := fixtureGetFrame(origin.URL+"/held", 1, 2000)
	frame["operation"] = "post"
	frame["body_mode"] = "raw"
	frame["body"] = []byte("fixture-write")
	frame["headers"] = []requestHeader{{Key: "Accept-Encoding", Value: "identity"}}
	worker.send(frame)
	select {
	case value := <-received:
		if value != "fixture-write" {
			t.Fatalf("unexpected bytes before cancellation: %q", value)
		}
	case <-time.After(time.Second):
		t.Fatal("origin never received approved POST")
	}
	worker.send(map[string]any{"operation": "cancel", "id": 1})
	response := worker.reply(t)
	if response.Error == nil || response.Error.Detail != "post_cancelled" {
		t.Fatalf("expected typed cancellation: %+v", response.Error)
	}
	select {
	case <-socketClosed:
	case <-time.After(time.Second):
		t.Fatal("the POST socket remained open after cancellation")
	}
	if attempts.Load() != 1 {
		t.Fatalf("cancelled POST was sent %d times", attempts.Load())
	}
}
