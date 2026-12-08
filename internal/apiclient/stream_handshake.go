package apiclient

import (
	"bufio"
	"bytes"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"sort"
	"strings"

	"golang.org/x/net/http/httpguts"
	framews "otto/internal/websocket"
)

// streamHandshakeConn translates only the public Gorilla HTTP handshake to the
// source tungstenite representation. Its actual destination/TLS socket is already
// owned and vetted. No private WebSocket state or framing code is accessed.
// One writer and one reader follow Gorilla's documented connection contract.
type streamHandshakeConn struct {
	net.Conn
	request               *http.Request
	written               []byte
	sent                  bool
	gorillaKey, sourceKey string
	headers               http.Header
	normalized            *bytes.Reader
	frames                io.Reader
	received              bool
}

func newStreamHandshakeConn(c net.Conn, q *http.Request) net.Conn {
	return &streamHandshakeConn{Conn: c, request: q.Clone(q.Context())}
}
func acceptKey(key string) string {
	sum := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(sum[:])
}
func sourceHandshakeRequest(q *http.Request, generatedKey string) ([]byte, http.Header, error) {
	h := http.Header{"Host": {q.URL.Host}, "Connection": {"Upgrade"}, "Upgrade": {"websocket"}, "Sec-Websocket-Version": {"13"}, "Sec-Websocket-Key": {generatedKey}}
	// Source inserts each prepared header into tungstenite's HeaderMap; insert
	// replaces earlier values, so repeated prepared rows leave the LAST value.
	for k, values := range q.Header {
		for _, v := range values {
			h.Set(k, v)
		}
	}
	if values, present := h["Sec-Websocket-Protocol"]; present && !sourceVisibleASCII(values[0]) {
		return nil, nil, errors.New("non-ASCII source WebSocket subprotocol")
	}
	var out bytes.Buffer
	fmt.Fprintf(&out, "GET %s HTTP/1.1\r\n", q.URL.RequestURI())
	required := []string{"Host", "Connection", "Upgrade", "Sec-Websocket-Version", "Sec-Websocket-Key"}
	seen := map[string]bool{}
	write := func(k, display string, ascii bool) error {
		v := h.Get(k)
		if !httpguts.ValidHeaderFieldName(k) || !httpguts.ValidHeaderFieldValue(v) {
			return errors.New("invalid source WebSocket header")
		}
		if ascii && !sourceVisibleASCII(v) {
			return errors.New("non-ASCII source WebSocket required header")
		}
		out.WriteString(display + ": " + v + "\r\n")
		seen[http.CanonicalHeaderKey(k)] = true
		return nil
	}
	for i, k := range required {
		display := k
		if i == 3 {
			display = "Sec-WebSocket-Version"
		}
		if i == 4 {
			display = "Sec-WebSocket-Key"
		}
		if err := write(k, display, true); err != nil {
			return nil, nil, err
		}
	}
	keys := []string{}
	for k := range h {
		if !seen[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		display := strings.ToLower(k)
		if k == "Sec-Websocket-Protocol" {
			display = "Sec-WebSocket-Protocol"
		}
		if k == "Origin" {
			display = "Origin"
		}
		if err := write(k, display, false); err != nil {
			return nil, nil, err
		}
	}
	out.WriteString("\r\n")
	return out.Bytes(), h, nil
}
func (c *streamHandshakeConn) Write(raw []byte) (int, error) {
	if c.sent {
		return c.Conn.Write(raw)
	}
	// The public relay's source open frame is <=1MiB. Percent-encoded URI bytes
	// can expand threefold; 4MiB admits that entire representation plus defaults.
	if len(c.written)+len(raw) > 4<<20 {
		return 0, errors.New("WebSocket request handshake exceeds bound")
	}
	c.written = append(c.written, raw...)
	if !bytes.Contains(c.written, []byte("\r\n\r\n")) {
		return len(raw), nil
	}
	generated, err := http.ReadRequest(bufio.NewReader(bytes.NewReader(c.written)))
	if err != nil {
		return 0, err
	}
	c.gorillaKey = generated.Header.Get("Sec-Websocket-Key")
	wire, h, err := sourceHandshakeRequest(c.request, c.gorillaKey)
	if err != nil {
		return 0, err
	}
	c.headers = h
	c.sourceKey = h.Get("Sec-Websocket-Key")
	for len(wire) > 0 {
		n, err := c.Conn.Write(wire)
		if err != nil {
			return 0, err
		}
		if n <= 0 {
			return 0, io.ErrShortWrite
		}
		wire = wire[n:]
	}
	c.sent = true
	c.written = nil
	return len(raw), nil
}
func handshakeHeaderEnd(raw []byte) int {
	start := 0
	seenStatus := false
	for i, b := range raw {
		if b != '\n' {
			continue
		}
		end := i
		if end > start && raw[end-1] == '\r' {
			end--
		}
		empty := end == start
		if !seenStatus {
			if !empty {
				seenStatus = true
			}
		} else if empty {
			return i + 1
		}
		start = i + 1
	}
	return -1
}
func asciiEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 32
		}
		if y >= 'A' && y <= 'Z' {
			y += 32
		}
		if x != y {
			return false
		}
	}
	return true
}
func verifySourceResponse(r *http.Response, h http.Header, key string) error {
	if r.StatusCode != 101 || !asciiEqual(r.Header.Get("Upgrade"), "websocket") || !asciiEqual(r.Header.Get("Connection"), "Upgrade") || r.Header.Get("Sec-Websocket-Accept") != acceptKey(key) {
		return errors.New("source WebSocket handshake rejected")
	}
	requested, hasRequest := h["Sec-Websocket-Protocol"]
	returned, hasResponse := r.Header["Sec-Websocket-Protocol"]
	if hasResponse && !sourceVisibleASCII(returned[0]) {
		return errors.New("non-ASCII source WebSocket subprotocol")
	}
	if hasRequest != hasResponse {
		return errors.New("source WebSocket subprotocol mismatch")
	}
	if hasRequest {
		offered := strings.Split(requested[0], ",")
		match := false
		for _, v := range offered {
			if strings.TrimSpace(v) == returned[0] {
				match = true
			}
		}
		if !match {
			return errors.New("source WebSocket subprotocol mismatch")
		}
	}
	return nil
}
func (c *streamHandshakeConn) readHandshake() error {
	// Source tungstenite0.29 AttackCheck and MAX_HEADERS, on 4096-byte reads.
	var raw []byte
	packets, total := 0, 0
	end := -1
	for end < 0 {
		var chunk [4096]byte
		n, err := c.Conn.Read(chunk[:])
		if n > 0 {
			packets++
			total += n
			if total > 65536 || packets > 512 || packets > 64 && packets*128 > total {
				return errors.New("source WebSocket handshake attack bound")
			}
			raw = append(raw, chunk[:n]...)
			end = handshakeHeaderEnd(raw)
		}
		if err != nil && end < 0 {
			return err
		}
		if n == 0 && err == nil {
			return io.ErrNoProgress
		}
	}
	response, err := parseSourceResponse(raw[:end])
	if err != nil {
		return err
	}
	if err = verifySourceResponse(response, c.headers, c.sourceKey); err != nil {
		return err
	}
	response.Header.Set("Sec-Websocket-Accept", acceptKey(c.gorillaKey))
	// Source has no negotiated compression (extensions verification is TODO).
	// Prevent Gorilla from silently enabling an engine absent in the source.
	response.Header.Del("Sec-Websocket-Extensions")
	// These are opaque in source and must not activate stdlib HTTP body parsing.
	for _, name := range []string{"Content-Length", "Transfer-Encoding", "Trailer"} {
		response.Header.Del(name)
	}
	var normalized bytes.Buffer
	normalized.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	if err = response.Header.Write(&normalized); err != nil {
		return err
	}
	normalized.WriteString("\r\n")
	c.normalized = bytes.NewReader(normalized.Bytes())
	c.frames = framews.NewFrameLimitReader(io.MultiReader(bytes.NewReader(raw[end:]), c.Conn), 1<<20)
	c.received = true
	return nil
}
func (c *streamHandshakeConn) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if !c.received {
		if err := c.readHandshake(); err != nil {
			return 0, err
		}
	}
	if c.normalized.Len() > 0 {
		return c.normalized.Read(dst)
	}
	return c.frames.Read(dst)
}
