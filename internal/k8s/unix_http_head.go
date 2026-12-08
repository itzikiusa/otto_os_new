package k8s

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
)

// Pinned Hyper 1.11.1 defaults: role.rs DEFAULT_MAX_HEADERS and
// proto/h1/io.rs DEFAULT_MAX_BUFFER_SIZE. The source gateway overrides neither.
const unixHTTPMaxHeaders = 100
const unixHTTPMaxHead = 8192 + 4096*100

// A replay prefix allows the standard body framing decoder to consume a
// validated response head without stacking readers or losing prefetched bytes.
type unixHTTPInput struct {
	wire   net.Conn
	prefix []byte
}

func (r *unixHTTPInput) Read(p []byte) (int, error) {
	if len(r.prefix) > 0 {
		n := copy(p, r.prefix)
		r.prefix = r.prefix[n:]
		return n, nil
	}
	return r.wire.Read(p)
}
func (conn *unixHTTPConn) prepend(head []byte) {
	buffered, _ := conn.reader.Peek(conn.reader.Buffered())
	prefix := make([]byte, 0, len(head)+len(buffered)+len(conn.input.prefix))
	prefix = append(prefix, head...)
	prefix = append(prefix, buffered...)
	prefix = append(prefix, conn.input.prefix...)
	conn.input.prefix = prefix
	conn.reader.Reset(conn.input)
}
func readUnixHTTPHead(reader *bufio.Reader) ([]byte, http.Header, error) {
	var head []byte
	header := make(http.Header)
	statusSeen := false
	count := 0
	for {
		var line []byte
		for {
			part, err := reader.ReadSlice('\n')
			if len(head)+len(line)+len(part) > unixHTTPMaxHead {
				return nil, nil, errors.New("HTTP response head exceeds source buffer limit")
			}
			line = append(line, part...)
			if err == bufio.ErrBufferFull {
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			break
		}
		head = append(head, line...)
		text := strings.TrimSuffix(strings.TrimSuffix(string(line), "\n"), "\r")
		if !statusSeen {
			if text == "" {
				continue
			}
			if len(text) < 12 || (text[:8] != "HTTP/1.0" && text[:8] != "HTTP/1.1") || text[8] != ' ' || text[9] < '1' || text[9] > '9' || text[10] < '0' || text[10] > '9' || text[11] < '0' || text[11] > '9' || len(text) > 12 && (text[12] != ' ' || !validProxyHeader("status", text[13:])) {
				return nil, nil, errors.New("invalid HTTP response status line")
			}
			statusSeen = true
			continue
		}
		if text == "" {
			return head, header, nil
		}
		if text[0] == ' ' || text[0] == '\t' {
			return nil, nil, errors.New("obsolete folded HTTP response header")
		}
		count++
		if count > unixHTTPMaxHeaders {
			return nil, nil, errors.New("too many HTTP response headers")
		}
		key, value, ok := strings.Cut(text, ":")
		value = strings.Trim(value, " \t")
		if !ok || !validProxyHeader(key, value) {
			return nil, nil, errors.New("invalid HTTP response header")
		}
		header.Add(key, value)
	}
}
func (conn *unixHTTPConn) readResponse(req *http.Request) (*http.Response, error) {
	head, headers, err := readUnixHTTPHead(conn.reader)
	if err != nil {
		return nil, err
	}
	// net/http rewrites Transfer-Encoding/Trailer and synthesizes Cache-Control
	// from Pragma. Keep the original HeaderMap for RawResponse; use a normalized
	// private head only for its body framing decoder. Hyper accepts a stack of
	// transfer codings if the final token is chunked, otherwise reads until EOF.
	te := headers.Values("Transfer-Encoding")
	var normalized bytes.Buffer
	lines := strings.Split(string(head), "\n")
	statusSeen := false
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if !statusSeen {
			if line == "" {
				continue
			}
			statusSeen = true
			normalized.WriteString(line + "\r\n")
			continue
		}
		if line == "" {
			break
		}
		key, _, _ := strings.Cut(line, ":")
		if strings.EqualFold(key, "Transfer-Encoding") || strings.EqualFold(key, "Trailer") || len(te) > 0 && strings.EqualFold(key, "Content-Length") {
			continue
		}
		normalized.WriteString(line + "\r\n")
	}
	chunked := false
	if len(te) > 0 {
		tokens := strings.Split(te[len(te)-1], ",")
		if strings.EqualFold(strings.Trim(tokens[len(tokens)-1], " \t"), "chunked") {
			chunked = true
			normalized.WriteString("Transfer-Encoding: chunked\r\n")
		}
	}
	normalized.WriteString("\r\n")
	conn.prepend(normalized.Bytes())
	resp, err := http.ReadResponse(conn.reader, req)
	if err != nil {
		return nil, err
	}
	// Hyper ignores transfer framing on responses without a body, but rejects
	// Transfer-Encoding on HTTP/1.0 responses that otherwise have a body.
	noBody := req.Method == "HEAD" || resp.StatusCode >= 100 && resp.StatusCode < 200 || resp.StatusCode == 204 || resp.StatusCode == 304 || req.Method == "CONNECT" && resp.StatusCode >= 200 && resp.StatusCode < 300
	if len(te) > 0 && resp.ProtoMajor == 1 && resp.ProtoMinor == 0 && !noBody {
		return nil, errors.New("unexpected Transfer-Encoding on HTTP/1.0 response")
	}
	if noBody {
		resp.Body = io.NopCloser(bytes.NewReader(nil))
	} else if chunked {
		resp.Body = &unixHTTPChunkBody{reader: conn.reader}
	}
	resp.Header = headers
	return resp, nil
}
