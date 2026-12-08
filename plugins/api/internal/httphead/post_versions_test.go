package httphead

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestPreparedPOSTPeerResponseVersions(t *testing.T) {
	var compressed bytes.Buffer
	zip := gzip.NewWriter(&compressed)
	if _, err := zip.Write([]byte("saved client decodes the raw representation")); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name      string
		head      string
		body      []byte
		status    int
		length    int64
		fault     string
		mustClose bool
		wantGzip  bool
	}{
		{
			name: "http10-close-delimited", head: "HTTP/1.0 201 Created\r\nContent-Type: application/octet-stream\r\n\r\n",
			body: []byte("a\x00\xff\r\n"), status: 201, length: -1,
		},
		{
			name: "http10-sized-gzip", head: fmt.Sprintf("HTTP/1.0 201 Created\r\nContent-Encoding: gzip\r\nContent-Length: %d\r\n\r\n", compressed.Len()),
			body: compressed.Bytes(), status: 201, length: int64(compressed.Len()), wantGzip: true,
		},
		{
			name: "unsolicited-101", head: "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: fixture\r\nSet-Cookie: fixture=early; Path=/\r\n\r\n",
			body: []byte("protocol tail is outside the HTTP body"), status: 101, length: 0, mustClose: true,
		},
		{
			name: "http10-transfer-encoding", head: "HTTP/1.0 201 Created\r\nTransfer-Encoding: chunked\r\n\r\n",
			body: []byte("1\r\nx\r\n0\r\n\r\n"), fault: "post_http10_transfer_encoding",
		},
	}
	const requestBody = "saved write \x00雪"
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var requests atomic.Int32
			peerDone := make(chan error, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				got, err := io.ReadAll(r.Body)
				if err != nil || string(got) != requestBody || r.Method != http.MethodPost || r.Proto != "HTTP/1.1" || r.RequestURI != "/saved?q=a%2Fb" {
					peerDone <- fmt.Errorf("prepared request changed (method %s, protocol %s, target %s, body %q, err %v)", r.Method, r.Proto, r.RequestURI, got, err)
					return
				}
				conn, peer, err := w.(http.Hijacker).Hijack()
				if err != nil {
					peerDone <- err
					return
				}
				defer conn.Close()
				if err := writeFixtureResponse(peer, c.head, c.body); err != nil {
					peerDone <- err
					return
				}
				if c.mustClose {
					if err := conn.SetReadDeadline(time.Now().Add(time.Second)); err != nil {
						peerDone <- err
						return
					}
					if _, err := peer.ReadByte(); !closedFixtureSocket(err) {
						peerDone <- fmt.Errorf("upgraded socket remained readable: %v", err)
						return
					}
				}
				peerDone <- nil
			}))
			t.Cleanup(upstream.Close)
			send, receive := openGetFixtureWorker(t)
			frame := fixtureGetFrame(upstream.URL+"/saved?q=a%2Fb", 1, 2000)
			frame["operation"] = "post"
			frame["body_mode"] = "raw"
			frame["body"] = []byte(requestBody)
			frame["headers"] = []requestHeader{{Key: "Accept-Encoding", Value: "identity"}}
			send(frame)
			reply := receive()
			if c.fault != "" {
				if reply.Error == nil || reply.Error.Detail != c.fault {
					t.Fatalf("expected %q, got %+v", c.fault, reply.Error)
				}
			} else {
				head := decodeGetReply[getHead](t, reply)
				length := int64(-1)
				if head.ContentLength != nil {
					length = *head.ContentLength
				}
				if head.Status != c.status || length != c.length || head.StreamID != 1 {
					t.Fatalf("wrong response metadata: %+v, length=%d", head, length)
				}
				if c.wantGzip && !postFixtureHasHeader(head.Headers, "content-encoding", "gzip") {
					t.Fatal("worker lost Content-Encoding before host decompression")
				}
				if c.mustClose {
					if !postFixtureHasHeader(head.Headers, "set-cookie", "fixture=early; Path=/") ||
						!postFixtureHasHeader(head.Headers, "upgrade", "fixture") {
						t.Fatal("101 response lost its cookie or upgrade header")
					}
					// Socket closed before any body pull, even while the worker lease is active.
					waitPostPeer(t, peerDone)
				}
				var body []byte
				for id := uint64(2); id < 12; id++ {
					send(map[string]any{"operation": "get_next", "stream_id": head.StreamID, "id": id, "max_bytes": 128})
					chunk := decodeGetReply[getChunk](t, receive())
					body = append(body, chunk.Chunk...)
					if chunk.Done {
						break
					}
					if id == 11 {
						t.Fatal("HTTP lease never reached EOF")
					}
				}
				want := c.body
				if c.mustClose {
					want = nil
				}
				if !bytes.Equal(body, want) {
					t.Fatalf("wrong wire body: got %x, want %x", body, want)
				}
			}
			if !c.mustClose {
				waitPostPeer(t, peerDone)
			}
			if got := requests.Load(); got != 1 {
				t.Fatalf("saved write reached its origin %d times", got)
			}
		})
	}
}

func postFixtureHasHeader(rows []responseHeader, key, value string) bool {
	for _, row := range rows {
		if row.Key == key && string(row.Value) == value {
			return true
		}
	}
	return false
}

func writeFixtureResponse(peer *bufio.ReadWriter, head string, body []byte) error {
	if _, err := peer.WriteString(head); err != nil {
		return err
	}
	if _, err := peer.Write(body); err != nil {
		return err
	}
	return peer.Flush()
}

func closedFixtureSocket(err error) bool {
	return errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET)
}

func waitPostPeer(t *testing.T, result <-chan error) {
	t.Helper()
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("loopback origin never finished")
	}
}
