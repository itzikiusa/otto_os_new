package httphead

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type getFixtureReply struct {
	ID     uint64
	Output json.RawMessage
	Error  *fault
}

func openGetFixtureWorker(t *testing.T) (func(map[string]any), func() getFixtureReply) {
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
	replies := make(chan getFixtureReply, 16)
	go func() {
		defer close(replies)
		dec := json.NewDecoder(responses)
		for {
			var r getFixtureReply
			if dec.Decode(&r) != nil {
				return
			}
			replies <- r
		}
	}()
	return func(frame map[string]any) {
			t.Helper()
			frame["version"] = 1
			if err := enc.Encode(frame); err != nil {
				t.Fatal(err)
			}
		}, func() getFixtureReply {
			t.Helper()
			select {
			case r, ok := <-replies:
				if ok {
					return r
				}
				t.Fatal("worker response pipe closed")
			case <-time.After(2 * time.Second):
				t.Fatal("worker response missing while upstream body was held")
			}
			return getFixtureReply{}
		}
}

func fixtureGetFrame(target string, id uint64, timeoutMS int) map[string]any {
	u, _ := url.Parse(target)
	return map[string]any{
		"operation": "get", "id": id, "url": target, "address": u.Host, "timeout_ms": timeoutMS,
	}
}

func decodeGetReply[T any](t *testing.T, reply getFixtureReply) T {
	t.Helper()
	var output T
	if reply.Error != nil {
		t.Fatalf("unexpected stream fault: %+v", reply.Error)
	}
	if err := json.Unmarshal(reply.Output, &output); err != nil {
		t.Fatalf("decode stream reply: %v", err)
	}
	return output
}

func TestGetReportsAndAppliesHeadersBeforeReadingBody(t *testing.T) {
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("upstream method: %s", r.Method)
		}
		switch r.URL.Path {
		case "/start":
			w.Header().Set("Set-Cookie", "fixture=early; Path=/")
			w.Header().Set("Content-Length", "6")
			w.WriteHeader(200)
			w.(http.Flusher).Flush()
			select {
			case <-release:
				_, _ = io.WriteString(w, "abcdef")
			case <-r.Context().Done():
			}
		case "/observe":
			w.Header().Set("X-Cookie-Seen", r.Header.Get("Cookie"))
			w.WriteHeader(204)
		}
	}))
	t.Cleanup(server.Close)
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})
	send, next := openGetFixtureWorker(t)
	send(fixtureGetFrame(server.URL+"/start", 1, 1500))
	start := decodeGetReply[struct {
		head
		StreamID uint64 `json:"stream_id"`
		Length   *int64 `json:"content_length"`
	}](t, next())
	if start.StreamID != 1 || start.Length == nil || *start.Length != 6 || start.Status != 200 {
		t.Fatalf("wrong early headers: %+v", start)
	}
	jar, _ := cookiejar.New(nil)
	upstream, _ := url.Parse(server.URL)
	parsed := http.Response{Header: make(http.Header)}
	for _, h := range start.Headers {
		parsed.Header.Add(h.Key, string(h.Value))
	}
	jar.SetCookies(upstream, parsed.Cookies())
	var cookieHeaders []map[string]string
	for _, cookie := range jar.Cookies(upstream) {
		cookieHeaders = append(cookieHeaders, map[string]string{"key": "cookie", "value": cookie.String()})
	}
	probe := fixtureGetFrame(server.URL+"/observe", 2, 1500)
	probe["headers"] = cookieHeaders
	send(probe)
	observed := decodeGetReply[head](t, next())
	if observed.Status != 204 {
		t.Fatalf("unexpected observer status: %+v", observed)
	}
	var seen string
	for _, h := range observed.Headers {
		if h.Key == "x-cookie-seen" {
			seen = string(h.Value)
		}
	}
	if seen != "fixture=early" {
		t.Fatalf("second request could not observe early cookie: %q", seen)
	}
	close(release)
	for i := uint64(0); i < 2; i++ {
		send(map[string]any{"operation": "get_next", "id": 3 + i, "stream_id": 1, "max_bytes": 3})
		chunk := decodeGetReply[struct {
			Chunk []byte
			Done  bool
		}](t, next())
		if string(chunk.Chunk) != "abcdef"[i*3:(i+1)*3] {
			t.Fatalf("next was not bounded to requested bytes: %+v", chunk)
		}
	}
	send(map[string]any{"operation": "get_close", "id": 9, "stream_id": 2})
	ack := next()
	if ack.ID != 9 || ack.Error != nil || !strings.Contains(string(ack.Output), "closed") {
		t.Fatalf("second stream could not be explicitly released: %+v", ack)
	}
}

func TestGetClosesOnTimeoutCancellationAndShortBodyWithoutReplay(t *testing.T) {
	for _, path := range []string{"/timeout", "/cancel", "/disconnect"} {
		t.Run(path, func(t *testing.T) {
			seen := make(chan struct{}, 4)
			closed := make(chan struct{}, 4)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				seen <- struct{}{}
				defer func() { closed <- struct{}{} }()
				w.Header().Set("Content-Length", "8")
				w.WriteHeader(200)
				w.(http.Flusher).Flush()
				if path == "/disconnect" {
					_, _ = io.WriteString(w, "cut")
					return
				}
				<-r.Context().Done()
			}))
			t.Cleanup(server.Close)
			send, next := openGetFixtureWorker(t)
			timeout := 1500
			if path == "/timeout" {
				timeout = 100
			}
			send(fixtureGetFrame(server.URL+path, 1, timeout))
			decodeGetReply[head](t, next())
			send(map[string]any{"operation": "get_next", "id": 2, "stream_id": 1, "max_bytes": 8})
			want := "get_timeout"
			switch path {
			case "/cancel":
				send(map[string]any{"operation": "cancel", "id": 2})
				want = "get_cancelled"
			case "/disconnect":
				part := decodeGetReply[getChunk](t, next())
				if string(part.Chunk) != "cut" || part.Done {
					t.Fatalf("short response did not preserve intermediate bytes: %+v", part)
				}
				send(map[string]any{"operation": "get_next", "id": 2, "stream_id": 1, "max_bytes": 8})
				want = "get_incomplete"
			}
			failure := next()
			if failure.ID != 2 || failure.Error == nil || failure.Error.Detail != want {
				t.Fatalf("want %q, got %+v", want, failure.Error)
			}
			select {
			case <-closed:
			case <-time.After(time.Second):
				t.Fatal("upstream socket remained open")
			}
			if len(seen) != 1 {
				t.Fatalf("want one upstream request, got %d", len(seen))
			}
		})
	}
}
