package httphead

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	maxResponseHead    = 8192 + 4096*100
	maxResponseHeaders = 100
)

func pinnedRequest(ctx context.Context, input request, method string) (*http.Request, netip.AddrPort, *fault) {
	var body io.Reader
	if method == http.MethodPost {
		if problem := validatePostBody(input); problem != nil {
			return nil, netip.AddrPort{}, problem
		}
		body = bytes.NewReader(input.Body)
	} else if len(input.Body) != 0 {
		return nil, netip.AddrPort{}, &fault{Code: "invalid", Detail: "unexpected HTTP body"}
	}
	addr, err := netip.ParseAddrPort(input.Address)
	if err != nil || addr.Port() == 0 || addr.Addr().Zone() != "" {
		return nil, netip.AddrPort{}, &fault{Code: "invalid", Detail: "invalid pinned " + method + " address"}
	}
	req, err := http.NewRequestWithContext(ctx, method, input.URL, body)
	if err != nil || req.URL.Scheme != "http" || req.URL.User != nil || req.URL.Fragment != "" {
		return nil, netip.AddrPort{}, &fault{Code: "invalid", Detail: "invalid prepared " + method + " URL"}
	}
	ip, err := netip.ParseAddr(req.URL.Hostname())
	port := req.URL.Port()
	if port == "" {
		port = "80"
	}
	if err != nil || ip != addr.Addr() || port != strconv.Itoa(int(addr.Port())) {
		return nil, netip.AddrPort{}, &fault{Code: "invalid", Detail: method + " URL does not match the approved address"}
	}
	for _, row := range input.Headers {
		switch strings.ToLower(row.Key) {
		case "host", "connection", "proxy-connection", "proxy-authorization", "upgrade",
			"transfer-encoding", "content-length", "trailer", "te", "expect":
			return nil, netip.AddrPort{}, &fault{Code: "invalid", Detail: "unsupported prepared " + method + " header"}
		}
		req.Header.Add(row.Key, row.Value)
	}
	return req, addr, nil
}

func (pool *connectionPool) send(ctx context.Context, input request) (*head, *fault) {
	req, addr, problem := pinnedRequest(ctx, input, http.MethodHead)
	if problem != nil {
		return nil, problem
	}
	var err error
	key, reusable := newPoolKey(addr, input.PoolScope)
	var conn net.Conn
	if reusable {
		conn = pool.take(key)
	}
	if conn == nil {
		conn, err = (&net.Dialer{}).DialContext(ctx, "tcp", addr.String())
		if err != nil {
			return nil, failed(ctx, err, "connect")
		}
	}
	retained := false
	defer func() {
		if !retained {
			_ = conn.Close()
		}
	}()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	if problem := writePinned(ctx, req, conn); problem != nil {
		return nil, problem
	}
	reader := bufio.NewReader(conn)
	for {
		block, err := readHead(reader)
		if err != nil {
			return nil, failed(ctx, err, "headers")
		}
		parsed, err := http.ReadResponse(bufio.NewReader(bytes.NewReader(block)), req)
		if err != nil {
			return nil, failed(ctx, err, "headers")
		}
		_ = parsed.Body.Close()
		if parsed.StatusCode >= 100 && parsed.StatusCode < 200 && parsed.StatusCode != 101 {
			continue
		}
		rows, err := preserveHeaders(block)
		if err != nil {
			return nil, failed(ctx, err, "headers")
		}
		if reusable && parsed.ProtoMajor == 1 && parsed.ProtoMinor == 1 &&
			parsed.StatusCode != http.StatusSwitchingProtocols && !parsed.Close &&
			reader.Buffered() == 0 && stop() && ctx.Err() == nil && conn.SetDeadline(time.Time{}) == nil {
			pool.put(key, conn)
			retained = true
		}
		return &head{Status: parsed.StatusCode, Headers: rows}, nil
	}
}

func writePinned(ctx context.Context, req *http.Request, conn net.Conn) *fault {
	if deadline, ok := ctx.Deadline(); ok {
		if err := conn.SetDeadline(deadline); err != nil {
			return failed(ctx, err, "write")
		}
	}
	if err := ctx.Err(); err != nil {
		return failed(ctx, err, "write")
	}
	// A write may partially succeed. Reuse never causes a second write.
	if err := req.Write(conn); err != nil {
		return failed(ctx, err, "write")
	}
	return nil
}

func readHead(reader *bufio.Reader) ([]byte, error) {
	var block bytes.Buffer
	lineLength := 0
	for {
		line, err := reader.ReadSlice('\n')
		if block.Len()+len(line) > maxResponseHead {
			return nil, errors.New("response header is too large")
		}
		block.Write(line)
		lineLength += len(line)
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil {
			return nil, err
		}
		if lineLength == 1 || (lineLength == 2 && bytes.Equal(line, []byte("\r\n"))) {
			return block.Bytes(), nil
		}
		lineLength = 0
	}
}

// net/http's map groups and reorders keys. Otto reports the engine's head in
// wire order, then its existing HeaderMap groups duplicate values.
func preserveHeaders(block []byte) ([]responseHeader, error) {
	_, rest, _ := bytes.Cut(block, []byte{'\n'})
	rows := make([]responseHeader, 0)
	for len(rest) > 0 {
		line, tail, _ := bytes.Cut(rest, []byte{'\n'})
		rest = tail
		line = bytes.TrimSuffix(line, []byte{'\r'})
		if len(line) == 0 {
			break
		}
		key, value, found := bytes.Cut(line, []byte{':'})
		if !found || len(key) == 0 || len(rows) >= maxResponseHeaders {
			return nil, errors.New("invalid response headers")
		}
		rows = append(rows, responseHeader{Key: strings.ToLower(string(key)), Value: bytes.Trim(value, " \t")})
	}
	return rows, nil
}

func failed(ctx context.Context, err error, phase string) *fault {
	var network net.Error
	if errors.Is(ctx.Err(), context.DeadlineExceeded) || (errors.As(err, &network) && network.Timeout()) {
		return &fault{Code: "upstream", Detail: "head_timeout"}
	}
	if errors.Is(ctx.Err(), context.Canceled) {
		return &fault{Code: "upstream", Detail: "head_cancelled"}
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return &fault{Code: "upstream", Detail: "head_refused"}
	}
	if errors.Is(err, syscall.ECONNRESET) || errors.Is(err, syscall.EPIPE) {
		return &fault{Code: "upstream", Detail: "head_reset"}
	}
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		return &fault{Code: "upstream", Detail: "head_incomplete"}
	}
	return &fault{Code: "upstream", Detail: "head_" + phase}
}
