//go:build darwin || linux

package httphead

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestWorkerReusesOnlyHealthyConnectionsWithinScope(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		switch r.URL.Path {
		case "/drop":
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		case "/close":
			w.Header().Set("Connection", "close")
		}
		w.Header().Set("X-Peer", r.RemoteAddr)
		w.Header().Set("X-Cookie", r.Header.Get("Cookie"))
		w.Header().Set("Content-Length", "31457280")
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)
	input, requestsWriter := io.Pipe()
	responseReader, output := io.Pipe()
	done := make(chan error, 1)
	go func() {
		done <- Serve(input, output)
		_ = output.Close()
	}()
	t.Cleanup(func() {
		_ = responseReader.Close()
		_ = requestsWriter.Close()
		if err := <-done; err != nil {
			t.Errorf("worker exit: %v", err)
		}
	})
	encoder := json.NewEncoder(requestsWriter)
	decoder := json.NewDecoder(responseReader)
	var id int
	call := func(path, scope, cookie string) (head, *fault) {
		t.Helper()
		id++
		err := encoder.Encode(map[string]any{
			"version": 1, "id": id, "operation": "head", "timeout_ms": 1000,
			"url": server.URL + path, "address": strings.TrimPrefix(server.URL, "http://"),
			"pool_scope": scope, "headers": []requestHeader{{Key: "cookie", Value: cookie}},
		})
		if err != nil {
			t.Fatal(err)
		}
		var reply struct {
			ID     int
			Output head
			Error  *fault
		}
		if err := decoder.Decode(&reply); err != nil || reply.ID != id {
			t.Fatalf("unexpected reply for frame %d: %+v, %v", id, reply, err)
		}
		return reply.Output, reply.Error
	}
	check := func(path, scope, cookie string) string {
		t.Helper()
		response, issue := call(path, scope, cookie)
		if issue != nil || response.Status != http.StatusOK {
			t.Fatalf("unexpected upstream result: %+v %+v", response, issue)
		}
		headers := make(map[string]string)
		for _, row := range response.Headers {
			headers[row.Key] = string(row.Value)
		}
		if headers["x-peer"] == "" || headers["x-cookie"] != cookie || headers["content-length"] != "31457280" {
			t.Fatalf("HEAD report lost response headers: %v", headers)
		}
		return headers["x-peer"]
	}

	owner := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("a", 32)))
	other := base64.StdEncoding.EncodeToString([]byte(strings.Repeat("b", 32)))
	first := check("/", owner, "fixture=first")
	if second := check("/", owner, "fixture=updated"); first != second {
		t.Fatalf("same-scope HEAD opened another connection: %q vs %q", first, second)
	}
	if second := check("/", other, "fixture=second-user"); first == second {
		t.Fatal("a different scope inherited the first connection")
	}
	if second := check("/close", owner, "fixture=updated"); first != second {
		t.Fatal("unexpected connection before the explicit close")
	}
	reopened := check("/", owner, "fixture=updated")
	if reopened == first {
		t.Fatal("a peer requesting connection close was reused")
	}
	_, issue := call("/drop", owner, "fixture=updated")
	if issue == nil || issue.Detail != "head_incomplete" {
		t.Fatalf("a post-dispatch close had the wrong fault: %+v", issue)
	}
	if count := requests.Load(); count != 6 {
		t.Fatalf("want six upstream requests after post-dispatch close, got %d", count)
	}
	if check("/", owner, "fixture=updated") == reopened {
		t.Fatal("a connection with a failed request was reused")
	}
}

func TestPoolRejectsClosedOrReadableIdleSocket(t *testing.T) {
	for _, scenario := range []string{"peer FIN", "unsolicited response"} {
		t.Run(scenario, func(t *testing.T) {
			listener, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = listener.Close() })
			address := listener.Addr().(*net.TCPAddr)
			client, err := net.DialTCP("tcp4", nil, address)
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = client.Close() })
			peer, err := listener.AcceptTCP()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = peer.Close() })
			var pool connectionPool
			t.Cleanup(pool.close)
			key := poolKey{address: address.AddrPort()}
			if !idleSocketClean(client) {
				t.Fatal("a connected socket without pending bytes should be reusable")
			}
			pool.put(key, client)
			if scenario == "peer FIN" {
				if err := peer.CloseWrite(); err != nil {
					t.Fatal(err)
				}
			} else if _, err := io.WriteString(peer, "HTTP/1.1 200 OK\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			waitUntil := time.Now().Add(time.Second)
			for idleSocketClean(client) && time.Now().Before(waitUntil) {
				runtime.Gosched()
			}
			if taken := pool.take(key); taken != nil {
				t.Fatal("pool returned a stale socket instead of requiring a pre-write dial")
			}
		})
	}
}
