package netguard

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"reflect"
	"strings"
	"sync"

	"golang.org/x/net/http/httpguts"
)

type SourceGETTransportOptions struct {
	Guard    *Guard
	Base     http.RoundTripper
	TLSRoots *x509.CertPool
	// RawExchange is a trusted final-exchange adapter, used by private fixtures.
	// It cannot replace URL/header/DNS policy and is nil in production.
	RawExchange http.RoundTripper
}
type SourceGETTransport struct {
	guard       *Guard
	base        http.RoundTripper
	roots       *x509.CertPool
	proxy       func(*http.Request) (*url.URL, error)
	rawExchange http.RoundTripper
}

func NewSourceGETTransport(o SourceGETTransportOptions) (*SourceGETTransport, error) {
	nilBase := o.Base == nil
	if !nilBase {
		v := reflect.ValueOf(o.Base)
		switch v.Kind() {
		case reflect.Pointer, reflect.Func, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan:
			nilBase = v.IsNil()
		}
	}
	if o.Guard == nil || nilBase {
		return nil, fmt.Errorf("source GET transport requires actual guard and base transport")
	}
	if o.RawExchange != nil {
		v := reflect.ValueOf(o.RawExchange)
		switch v.Kind() {
		case reflect.Pointer, reflect.Func, reflect.Interface, reflect.Map, reflect.Slice, reflect.Chan:
			if v.IsNil() {
				return nil, fmt.Errorf("source GET final exchange is typed nil")
			}
		}
	}
	selector := o.Guard.Proxy
	if selector == nil {
		selector = EnvironmentProxy(os.LookupEnv)
	}
	var roots *x509.CertPool
	if o.TLSRoots != nil {
		roots = o.TLSRoots.Clone()
	}
	return &SourceGETTransport{guard: o.Guard, base: o.Base, roots: roots, proxy: selector, rawExchange: o.RawExchange}, nil
}
func (t *SourceGETTransport) CloseIdleConnections() {
	if closer, ok := t.base.(interface{ CloseIdleConnections() }); ok {
		closer.CloseIdleConnections()
	}
}
func (t *SourceGETTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	record, e := sourceGETRecordFor(request)
	if e != nil {
		return nil, e
	}
	// RequestBuilder validates header names/values before dispatch. Reject them
	// before a proxy lookup, DNS resolution or connection can have side effects.
	for name, values := range request.Header {
		if !httpguts.ValidHeaderFieldName(name) {
			return nil, fmt.Errorf("invalid source HTTP header name")
		}
		for _, value := range values {
			if !httpguts.ValidHeaderFieldValue(value) {
				return nil, fmt.Errorf("invalid source HTTP header value")
			}
		}
	}
	if !httpguts.ValidHostHeader(request.Host) {
		return nil, fmt.Errorf("invalid source HTTP Host header")
	}
	if record == nil || !record.raw {
		response, e := t.base.RoundTrip(request)
		if response != nil {
			response.Request = request
		}
		return response, e
	}
	authority := &url.URL{Scheme: record.logical.Scheme, Host: record.logical.Host}
	if !CheckURLLiteral(authority) {
		return nil, fmt.Errorf("blocked address or url scheme (SSRF guard)")
	}
	// As with the established guarded transport, vet the destination's DNS
	// answers before a proxy can perform its own resolution on our behalf.
	if e := t.guard.CheckURL(request.Context(), record.href); e != nil {
		return nil, e
	}
	if t.rawExchange != nil {
		response, e := t.rawExchange.RoundTrip(request)
		if response != nil {
			response.Request = request
		}
		return response, e
	}
	return t.rawRoundTrip(request, record)
}
func sourceAddress(u *url.URL, defaultPort string) string {
	port := u.Port()
	if port == "" {
		port = defaultPort
	}
	return net.JoinHostPort(u.Hostname(), port)
}
func (t *SourceGETTransport) secure(ctx context.Context, conn net.Conn, host string) (net.Conn, error) {
	secured := tls.Client(conn, &tls.Config{ServerName: host, RootCAs: t.roots, NextProtos: []string{"http/1.1"}, MinVersion: tls.VersionTLS12})
	if e := secured.HandshakeContext(ctx); e != nil {
		return nil, e
	}
	return secured, nil
}
func (t *SourceGETTransport) rawRoundTrip(request *http.Request, record *sourceGETRecord) (response *http.Response, err error) {
	ctx := request.Context()
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	proxy, e := t.proxy(request)
	if e != nil {
		return nil, e
	}
	targetPort := "80"
	if record.logical.Scheme == "https" {
		targetPort = "443"
	}
	targetAddress := sourceAddress(&record.logical, targetPort)
	var conn net.Conn
	switch {
	case proxy == nil:
		conn, e = t.guard.dialAddress(ctx, "tcp", targetAddress, false)
	case isSOCKS(proxy.Scheme):
		conn, e = t.guard.dialSOCKS(ctx, "tcp", targetAddress, proxy)
	case proxy.Scheme == "http" || proxy.Scheme == "https":
		proxyPort := "80"
		if proxy.Scheme == "https" {
			proxyPort = "443"
		}
		conn, e = t.guard.dialAddress(ctx, "tcp", sourceAddress(proxy, proxyPort), true)
	default:
		return nil, fmt.Errorf("unsupported source HTTP proxy scheme")
	}
	if e != nil {
		return nil, e
	}
	owned := conn
	cancelDone := make(chan struct{})
	stop := context.AfterFunc(ctx, func() { defer close(cancelDone); _ = owned.Close() })
	release := func() {
		_ = owned.Close()
		if !stop() {
			<-cancelDone
		}
	}
	defer func() {
		if err != nil {
			release()
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		_ = owned.SetDeadline(deadline)
	}
	if proxy != nil && proxy.Scheme == "https" {
		conn, e = t.secure(ctx, conn, proxy.Hostname())
		if e != nil {
			return nil, e
		}
	}
	plainHTTPProxy := proxy != nil && (proxy.Scheme == "http" || proxy.Scheme == "https")
	if plainHTTPProxy && record.logical.Scheme == "https" {
		header := make(http.Header)
		header.Set("Host", targetAddress)
		if proxy.User != nil {
			password, _ := proxy.User.Password()
			credential := &http.Request{Header: header}
			credential.SetBasicAuth(proxy.User.Username(), password)
			header.Set("Proxy-Authorization", header.Get("Authorization"))
			header.Del("Authorization")
		}
		buffer := bufio.NewWriter(conn)
		if _, e = fmt.Fprintf(buffer, "CONNECT %s HTTP/1.1\r\n", targetAddress); e == nil {
			e = header.Write(buffer)
		}
		if e == nil {
			_, e = io.WriteString(buffer, "\r\n")
		}
		if e == nil {
			e = buffer.Flush()
		}
		if e != nil {
			return nil, e
		}
		reader := bufio.NewReader(conn)
		connectResponse, e := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
		if e != nil {
			return nil, e
		}
		if connectResponse.StatusCode != 200 {
			return nil, fmt.Errorf("proxy CONNECT failed: HTTP %s", connectResponse.Status)
		}
		if reader.Buffered() > 0 {
			conn = &sourceBufferedConn{Conn: conn, reader: reader}
		}
	}
	if record.logical.Scheme == "https" {
		conn, e = t.secure(ctx, conn, record.logical.Hostname())
		if e != nil {
			return nil, e
		}
	}
	// This exact HTTP1 encoder is used only for paths Go cannot represent. No
	// Opaque shortcut can preserve a malformed-percent path beginning with //.
	wireTarget := record.path
	if record.forceQuery || record.query != "" {
		wireTarget += "?" + record.query
	}
	if plainHTTPProxy && record.logical.Scheme == "http" {
		wireTarget = record.absolute
	}
	header := request.Header.Clone()
	// net/http treats an explicitly empty User-Agent as a suppression sentinel.
	// Preserve that wire behavior in the malformed-path encoder as well.
	if header.Get("User-Agent") == "" {
		header.Del("User-Agent")
	}
	host := request.Host
	if host == "" {
		host = record.logical.Host
	}
	header.Set("Host", host)
	header.Del("Proxy-Authorization")
	if plainHTTPProxy && record.logical.Scheme == "http" && proxy.User != nil {
		password, _ := proxy.User.Password()
		credential := &http.Request{Header: make(http.Header)}
		credential.SetBasicAuth(proxy.User.Username(), password)
		header.Set("Proxy-Authorization", credential.Header.Get("Authorization"))
	}
	if strings.ContainsAny(wireTarget, "\r\n\x00") {
		return nil, fmt.Errorf("invalid source HTTP request target")
	}
	buffer := bufio.NewWriter(conn)
	if _, e = fmt.Fprintf(buffer, "GET %s HTTP/1.1\r\n", wireTarget); e == nil {
		e = header.Write(buffer)
	}
	if e == nil {
		_, e = io.WriteString(buffer, "\r\n")
	}
	if e == nil {
		e = buffer.Flush()
	}
	if e != nil {
		return nil, e
	}
	response, e = readSourceGETResponse(bufio.NewReader(conn), request)
	if e != nil {
		return nil, e
	}
	response.Request = request
	response.Body = &sourceGETBody{ReadCloser: response.Body, release: release}
	return response, nil
}

// Hyper's source HTTP/1 parser bounds each response head to 100 headers and
// its default 8192 + 100*4096 byte buffer. Body bytes retain their own caller
// cap: a header-only limit must not accidentally truncate a valid body.
func readSourceGETResponse(reader *bufio.Reader, request *http.Request) (*http.Response, error) {
	const maxHeaderBytes = 8192 + 100*4096
	for {
		var head bytes.Buffer
		fields, headerBytes := 0, 0
		for {
			var line []byte
			for {
				part, err := reader.ReadSlice('\n')
				headerBytes += len(part)
				if headerBytes > maxHeaderBytes {
					return nil, fmt.Errorf("source HTTP response header buffer exceeded")
				}
				line = append(line, part...)
				if err == bufio.ErrBufferFull {
					continue
				}
				if err != nil {
					return nil, err
				}
				break
			}
			empty := bytes.Equal(line, []byte("\r\n")) || bytes.Equal(line, []byte("\n"))
			// httparse accepts leading empty lines and either HTTP/1 newline.
			// Charge skipped lines to the same response-head memory budget.
			if head.Len() == 0 && empty {
				continue
			}
			if head.Len() > 0 && !empty {
				if len(line) == 0 || line[0] == ' ' || line[0] == '\t' {
					return nil, fmt.Errorf("invalid source HTTP response header")
				}
				fields++
				if fields > 100 {
					return nil, fmt.Errorf("source HTTP response header count exceeded")
				}
			}
			head.Write(line)
			if empty {
				break
			}
		}
		// Parse an interim response from its complete head alone: a second
		// bufio.Reader must not prefetch and then discard the following response.
		statusLine, _, _ := bytes.Cut(head.Bytes(), []byte("\n"))
		statusParts := bytes.Fields(statusLine)
		interim := len(statusParts) > 1 && len(statusParts[1]) == 3 && statusParts[1][0] == '1' && string(statusParts[1]) != "101"
		var input io.Reader = io.MultiReader(bytes.NewReader(head.Bytes()), reader)
		if interim {
			input = bytes.NewReader(head.Bytes())
		}
		response, err := http.ReadResponse(bufio.NewReader(input), request)
		if err != nil {
			return nil, err
		}
		if response.StatusCode >= 100 && response.StatusCode < 200 && response.StatusCode != http.StatusSwitchingProtocols {
			// Informational heads have no body. Keep the original reader so the
			// next response is parsed without dropping bytes already buffered.
			continue
		}
		return response, nil
	}
}

type sourceBufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *sourceBufferedConn) Read(b []byte) (int, error) { return c.reader.Read(b) }

type sourceGETBody struct {
	io.ReadCloser
	release func()
	once    sync.Once
	err     error
}

func (b *sourceGETBody) Close() error {
	b.once.Do(func() { b.release(); b.err = b.ReadCloser.Close() })
	return b.err
}
