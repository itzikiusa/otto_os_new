package websocket

import (
	"bufio"
	"context"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Axum 0.8.9 WebSocketUpgrade is extracted before events_ws executes. These
// framework rejections precede auth and have plain-text, non-Problem bodies.
func TestEventSourceHandshakeExtractorPrecedesAuth(t *testing.T) {
	a, _, server, _ := fixture(t)
	for _, tt := range []struct {
		method, connection, upgrade, key, version string
		want                                      int
		body                                      string
	}{{"POST", "upgrade", "websocket", "present", "13", 405, "Request method must be `GET`"}, {"GET", "", "websocket", "present", "13", 400, "Connection header did not include 'upgrade'"}, {"GET", "upgrade", "h2c, websocket", "present", "13", 400, "`Upgrade` header did not include 'websocket'"}, {"GET", "upgrade", "webſocket", "present", "13", 400, "`Upgrade` header did not include 'websocket'"}, {"GET", "upgrade", "websocket", "", "13", 400, "`Sec-WebSocket-Key` header missing"}, {"GET", "upgrade", "websocket", "present", "13, 12", 400, "`Sec-WebSocket-Version` header did not include '13'"}} {
		before := a.calls.Load()
		req, _ := http.NewRequest(tt.method, server.URL+"/ws/events", nil)
		if tt.connection != "" {
			req.Header.Set("Connection", tt.connection)
		}
		req.Header.Set("Upgrade", tt.upgrade)
		if tt.key != "" {
			req.Header.Set("Sec-WebSocket-Key", tt.key)
		}
		req.Header.Set("Sec-WebSocket-Version", tt.version)
		req.Header.Set("Sec-WebSocket-Protocol", "otto-bearer, invalid")
		resp, e := http.DefaultClient.Do(req)
		if e != nil {
			t.Fatal(e)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != tt.want || string(body) != tt.body || a.calls.Load() != before {
			t.Fatalf("%+v => %d %q authcalls %d", tt, resp.StatusCode, body, a.calls.Load()-before)
		}
	}
}

// Source checks Connection by ASCII substring and requires key presence, not
// RFC challenge decoding. Gorilla's stronger defaults cannot tighten these
// accepted legacy forms. Capture the actual wire, including accept signature.
func TestEventSourceAcceptedLegacyHandshake(t *testing.T) {
	_, _, server, _ := fixture(t)
	for _, key := range []string{"legacy-key", ""} {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		conn, e := new(net.Dialer).DialContext(ctx, "tcp", strings.TrimPrefix(server.URL, "http://"))
		cancel()
		if e != nil {
			t.Fatal(e)
		}
		conn.SetDeadline(time.Now().Add(time.Second))
		_, e = fmt.Fprintf(conn, "GET /ws/events HTTP/1.1\r\nHost: fixture\r\nConnection: not-an-upgrade-token\r\nUpgrade: WebSocket\r\nSec-WebSocket-Key: %s\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: otto-bearer, valid\r\n\r\n", key)
		if e != nil {
			conn.Close()
			t.Fatal(e)
		}
		resp, e := http.ReadResponse(bufio.NewReader(conn), nil)
		if e != nil {
			conn.Close()
			t.Fatal(e)
		}
		digest := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
		want := base64.StdEncoding.EncodeToString(digest[:])
		if resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != want {
			conn.Close()
			t.Fatalf("key %q => status%d accept%q want%q", key, resp.StatusCode, resp.Header.Get("Sec-WebSocket-Accept"), want)
		}
		conn.Close()
	}
}

// Hyper's Upgraded uses Rewind::new_buffered: bytes already read beyond the
// HTTP headers remain the start of the WebSocket stream, rather than an error.
func TestEventSourcePreservesPrefetchedClientFrame(t *testing.T) {
	_, _, server, _ := fixture(t)
	conn, e := net.DialTimeout("tcp", strings.TrimPrefix(server.URL, "http://"), time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(time.Second))
	payload := []byte(`{"type":"subscribe","topics":["notice"]}`)
	frame := []byte{0x81, byte(len(payload)) | 0x80, 1, 2, 3, 4}
	for i, b := range payload {
		frame = append(frame, b^byte(i%4+1))
	}
	headers := []byte("GET /ws/events HTTP/1.1\r\nHost: fixture\r\nConnection: upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Key: " + canonicalChallenge + "\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Protocol: otto-bearer, valid\r\n\r\n")
	if _, e = conn.Write(append(headers, frame...)); e != nil {
		t.Fatal(e)
	}
	reader := bufio.NewReader(conn)
	resp, e := http.ReadResponse(reader, nil)
	if e != nil {
		t.Fatal(e)
	}
	if resp.StatusCode != 101 {
		t.Fatal(resp.StatusCode)
	}
	var prefix [2]byte
	if _, e = io.ReadFull(reader, prefix[:]); e != nil {
		t.Fatal(e)
	}
	if prefix[0] != 0x81 || prefix[1] >= 126 {
		t.Fatalf("unexpected frame %x", prefix)
	}
	body := make([]byte, int(prefix[1]))
	if _, e = io.ReadFull(reader, body); e != nil {
		t.Fatal(e)
	}
	if !strings.Contains(string(body), `"type":"subscribe_ack"`) {
		t.Fatal(string(body))
	}
}
