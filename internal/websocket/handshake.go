package websocket

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"

	ws "github.com/gorilla/websocket"
)

func asciiLower(text string) string {
	out := []byte(text)
	for i, b := range out {
		if b >= 'A' && b <= 'Z' {
			out[i] = b + ('a' - 'A')
		}
	}
	return string(out)
}

// checkUpgrade ports Axum 0.8.9's extractor, including failure order and plain
// text rejections. The event route extracts before auth; terminal middleware
// performs its own auth before the extractor. Do not interchange those orders.
func checkUpgrade(w http.ResponseWriter, r *http.Request) bool {
	reject := func(status int, body string) bool {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
		return false
	}
	if r.Method != "GET" {
		return reject(405, "Request method must be `GET`")
	}
	if !strings.Contains(asciiLower(r.Header.Get("Connection")), "upgrade") {
		return reject(400, "Connection header did not include 'upgrade'")
	}
	if asciiLower(r.Header.Get("Upgrade")) != "websocket" {
		return reject(400, "`Upgrade` header did not include 'websocket'")
	}
	if _, present := r.Header[http.CanonicalHeaderKey("Sec-WebSocket-Key")]; !present {
		return reject(400, "`Sec-WebSocket-Key` header missing")
	}
	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		return reject(400, "`Sec-WebSocket-Version` header did not include '13'")
	}
	if _, ok := w.(http.Hijacker); !ok {
		return reject(426, "WebSocket request couldn't be upgraded since no upgrade state was present")
	}
	return true
}

const canonicalChallenge = "dGhlIHNhbXBsZSBub25jZQ=="

func challengeResponse(key string) string {
	digest := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(digest[:])
}

// upgradeSocket keeps real Gorilla framing while adapting only the HTTP
// handshake grammar. Axum requires key presence but not canonical base64, and
// uses a substring Connection gate; Gorilla's stricter upgrade validation must
// not remove accepted source client representations. Normalize its private
// handshake input and replace exactly its generated Accept header on the wire.
func upgradeSocket(w http.ResponseWriter, r *http.Request, onHijack func(net.Conn) bool) (*ws.Conn, error) {
	return upgradeSocketLimit(w, r, onHijack, MaxClientFrame)
}
func upgradeSocketLimit(w http.ResponseWriter, r *http.Request, onHijack func(net.Conn) bool, frameLimit uint64) (*ws.Conn, error) {
	return UpgradeProtocol(w, r, onHijack, frameLimit, BearerSubprotocol)
}

// CheckUpgrade shares the exact source Axum extractor with capability relays.
func CheckUpgrade(w http.ResponseWriter, r *http.Request) bool { return checkUpgrade(w, r) }

// UpgradeProtocol shares source handshake normalization, prefetched-frame
// preservation and per-frame limits while selecting only the named protocol.
// The caller performs its own source capability authentication before this call.
func UpgradeProtocol(w http.ResponseWriter, r *http.Request, onHijack func(net.Conn) bool, frameLimit uint64, protocol string) (*ws.Conn, error) {
	normalized := r.Clone(r.Context())
	normalized.Header = r.Header.Clone()
	normalized.Header.Set("Connection", "upgrade")
	normalized.Header.Set("Upgrade", "websocket")
	normalized.Header.Set("Sec-WebSocket-Version", "13")
	originalKey := r.Header.Get("Sec-WebSocket-Key")
	normalized.Header.Set("Sec-WebSocket-Key", canonicalChallenge)
	writer := &upgradeWriter{ResponseWriter: w, accept: challengeResponse(originalKey), onHijack: onHijack, frameLimit: frameLimit}
	upgrader := ws.Upgrader{Subprotocols: []string{protocol}, CheckOrigin: func(*http.Request) bool { return true }}
	return upgrader.Upgrade(writer, normalized, corsUpgradeHeaders(w))
}

// Only the CORS layer supplies these headers. Walk the conventional response
// writer Unwrap chain so admission/HEAD wrappers do not hide it; never copy the
// general response Header map into Gorilla's handshake-owned header block.
func corsUpgradeHeaders(w http.ResponseWriter) http.Header {
	for w != nil {
		if provider, ok := w.(interface{ CORSUpgradeHeaders() http.Header }); ok {
			return provider.CORSUpgradeHeaders()
		}
		wrapper, ok := w.(interface{ Unwrap() http.ResponseWriter })
		if !ok {
			return nil
		}
		w = wrapper.Unwrap()
	}
	return nil
}

type upgradeWriter struct {
	frameLimit uint64
	http.ResponseWriter
	accept   string
	onHijack func(net.Conn) bool
}

func (w *upgradeWriter) Hijack() (net.Conn, *bufio.ReadWriter, error) {
	h, ok := w.ResponseWriter.(http.Hijacker)
	if !ok {
		return nil, nil, fmt.Errorf("upgrade state unavailable")
	}
	conn, buffer, e := h.Hijack()
	if e != nil {
		return nil, nil, e
	}
	// Hyper's upgraded stream retains prefetched bytes; Gorilla otherwise
	// rejects a nonempty hijacked reader. Move those bytes into the connection
	// reader and return a fresh, initially empty buffered reader to the upgrader.
	prefix := make([]byte, buffer.Reader.Buffered())
	if _, e := io.ReadFull(buffer.Reader, prefix); e != nil {
		conn.Close()
		return nil, nil, e
	}
	adapted := &upgradeConn{Conn: conn, accept: w.accept, prefetched: prefix}
	adapted.frames = newFrameLimitReader(readerFunc(adapted.readRaw), w.frameLimit)
	if w.onHijack != nil && !w.onHijack(adapted) {
		_ = adapted.Close()
		return nil, nil, fmt.Errorf("upgrade canceled")
	}
	fresh := bufio.NewReadWriter(bufio.NewReaderSize(adapted, buffer.Reader.Size()), bufio.NewWriterSize(adapted, buffer.Writer.Size()))
	return adapted, fresh, nil
}

type upgradeConn struct {
	frames *frameLimitReader
	net.Conn
	accept           string
	handshakeWritten bool
	prefetched       []byte
}

type readerFunc func([]byte) (int, error)

func (f readerFunc) Read(b []byte) (int, error) { return f(b) }
func (c *upgradeConn) Read(dst []byte) (int, error) {
	if c.frames != nil {
		return c.frames.Read(dst)
	}
	return c.readRaw(dst)
}
func (c *upgradeConn) readRaw(dst []byte) (int, error) {
	if len(c.prefetched) > 0 {
		n := copy(dst, c.prefetched)
		c.prefetched = c.prefetched[n:]
		if len(c.prefetched) == 0 {
			c.prefetched = nil
		}
		return n, nil
	}
	return c.Conn.Read(dst)
}

func (c *upgradeConn) Write(data []byte) (int, error) {
	if c.handshakeWritten {
		return c.Conn.Write(data)
	}
	c.handshakeWritten = true
	from := []byte("Sec-WebSocket-Accept: " + challengeResponse(canonicalChallenge) + "\r\n")
	to := []byte("Sec-WebSocket-Accept: " + c.accept + "\r\n")
	if !bytes.HasPrefix(data, []byte("HTTP/1.1 101 ")) || bytes.Count(data, from) != 1 {
		return 0, fmt.Errorf("unexpected pinned WebSocket handshake")
	}
	replacement := bytes.Replace(data, from, to, 1)
	remaining := replacement
	for len(remaining) > 0 {
		n, e := c.Conn.Write(remaining)
		if e != nil {
			return 0, e
		}
		if n == 0 {
			return 0, fmt.Errorf("empty handshake write")
		}
		remaining = remaining[n:]
	}
	return len(data), nil
}
