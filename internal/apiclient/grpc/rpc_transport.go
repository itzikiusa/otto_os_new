package grpcclient

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"golang.org/x/net/http2"
	g "google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoregistry"
	"io"
	"net"
	"net/http"
	"net/url"
	"otto/internal/apiclient/grpc/jsoncodec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"
)

// rpcConn delegates HTTP/2 framing and flow control to the public x/net API.
// It deliberately does not use Transport.RoundTrip's connection retry loop.
type rpcConn struct {
	cc     *http2.ClientConn
	plan   endpointPlan
	closed atomic.Bool
}

func newRPCConn(raw net.Conn, plan endpointPlan) (*rpcConn, error) {
	// Match the pinned hyper defaults without taking ownership of its parser.
	base := &http.Transport{DisableCompression: true, HTTP2: &http.HTTP2Config{MaxReadFrameSize: 16 * 1024, MaxReceiveBufferPerConnection: 5 * 1024 * 1024, MaxReceiveBufferPerStream: 2 * 1024 * 1024}}
	transport, err := http2.ConfigureTransports(base)
	if err != nil {
		return nil, err
	}
	transport.MaxHeaderListSize = 16 * 1024
	cc, err := transport.NewClientConn(raw)
	if err != nil {
		return nil, err
	}
	return &rpcConn{cc: cc, plan: plan}, nil
}
func (c *rpcConn) Close() error { c.closed.Store(true); return c.cc.Close() }
func (c *rpcConn) GetState() connectivity.State {
	if c.closed.Load() {
		return connectivity.Shutdown
	}
	if !c.cc.CanTakeNewRequest() {
		return connectivity.TransientFailure
	}
	return connectivity.Ready
}
func (c *rpcConn) Invoke(ctx context.Context, path string, in, out any, opts ...g.CallOption) error {
	stream, err := c.NewStream(ctx, &g.StreamDesc{}, path)
	if err != nil {
		return err
	}
	s := stream.(*rpcStream)
	defer s.close()
	if err = s.SendMsg(in); err != nil {
		return err
	}
	if err = s.CloseSend(); err != nil {
		return err
	}
	h, err := s.Header()
	if err != nil {
		return err
	}
	for _, o := range opts {
		if hOpt, ok := o.(g.HeaderCallOption); ok {
			*hOpt.HeaderAddr = h
		}
	}
	err = s.RecvMsg(out)
	if err == io.EOF {
		return status.Error(codes.Internal, "Missing response message.")
	}
	if err != nil {
		return err
	}
	// Tonic's unary response consumes the remaining stream to validate trailers.
	for {
		discard, ok := out.(proto.Message)
		if !ok {
			return status.Error(codes.Internal, "invalid response message")
		}
		err = s.RecvMsg(discard.ProtoReflect().New().Interface())
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	for _, o := range opts {
		if tOpt, ok := o.(g.TrailerCallOption); ok {
			*tOpt.TrailerAddr = s.Trailer()
		}
	}
	return nil
}

type wireResolverKey struct{}

type rpcResult struct {
	response *http.Response
	err      error
}
type rpcStream struct {
	ctx       context.Context
	cancel    context.CancelFunc
	stop      func() bool
	writer    *io.PipeWriter
	reader    *io.PipeReader
	ready     chan struct{}
	result    rpcResult
	once      sync.Once
	header    metadata.MD
	headerErr error
	empty     bool
	terminal  error
	trailers  metadata.MD
}

func (c *rpcConn) NewStream(ctx context.Context, _ *g.StreamDesc, path string, _ ...g.CallOption) (g.ClientStream, error) {
	ctx, cancel := context.WithCancel(ctx)
	r, w := io.Pipe()
	s := &rpcStream{ctx: ctx, cancel: cancel, writer: w, reader: r, ready: make(chan struct{}), trailers: metadata.MD{}}
	s.stop = context.AfterFunc(ctx, func() { w.CloseWithError(ctx.Err()); r.CloseWithError(ctx.Err()) })
	scheme := "http"
	if c.plan.TLS {
		scheme = "https"
	}
	req, err := http.NewRequestWithContext(ctx, "POST", scheme+"://"+c.plan.Authority+path, r)
	if err != nil {
		cancel()
		w.Close()
		r.Close()
		s.stop()
		return nil, err
	}
	md, _ := metadata.FromOutgoingContext(ctx)
	for k, vs := range md {
		for _, v := range vs {
			req.Header.Add(k, v)
		}
	}
	for _, k := range []string{"grpc-message", "grpc-message-type", "grpc-status"} {
		req.Header.Del(k)
	}
	req.Header.Set("te", "trailers")
	req.Header.Set("content-type", "application/grpc")
	// Preserve the source's pinned default and caller-prefix concatenation.
	agent := "tonic/0.14.6"
	if caller, present := req.Header["User-Agent"]; present && len(caller) > 0 {
		agent = caller[0] + " " + agent
	}
	req.Header.Set("user-agent", agent)
	timeoutHeader := req.Header.Get("grpc-timeout")
	stripSourceConnectionHeaders(req.Header)
	// No context-derived grpc-timeout: source uses an independent local timer.
	// Caller timeout applies only until response headers, as tonic GrpcTimeout.
	var timedOut atomic.Bool
	var timer *time.Timer
	var timeoutMu sync.Mutex
	headersReceived := false
	if duration, ok := callerTimeout(timeoutHeader); ok {
		timer = time.AfterFunc(duration, func() {
			timeoutMu.Lock()
			defer timeoutMu.Unlock()
			if !headersReceived {
				timedOut.Store(true)
				cancel()
			}
		})
	}
	go func() {
		resp, err := c.cc.RoundTrip(req)
		timeoutMu.Lock()
		headersReceived = true
		if timer != nil {
			timer.Stop()
		}
		timeoutMu.Unlock()
		if err != nil && timedOut.Load() {
			err = status.Error(codes.Canceled, "Timeout expired")
		}
		s.result = rpcResult{resp, err}
		close(s.ready)
	}()
	return s, nil
}
func callerTimeout(raw string) (time.Duration, bool) {
	if len(raw) < 2 || len(raw) > 9 {
		return 0, false
	}
	n, err := strconv.ParseUint(strings.TrimPrefix(raw[:len(raw)-1], "+"), 10, 64)
	if err != nil {
		return 0, false
	}
	var unit time.Duration
	switch raw[len(raw)-1] {
	case 'H':
		unit = time.Hour
	case 'M':
		unit = time.Minute
	case 'S':
		unit = time.Second
	case 'm':
		unit = time.Millisecond
	case 'u':
		unit = time.Microsecond
	case 'n':
		unit = time.Nanosecond
	default:
		return 0, false
	}
	if n > uint64((1<<63-1)/unit) {
		return time.Duration(1<<63 - 1), true
	}
	return time.Duration(n) * unit, true
}
func (s *rpcStream) Context() context.Context { return s.ctx }
func (s *rpcStream) close() {
	s.cancel()
	s.writer.Close()
	s.reader.Close()
	if s.stop != nil {
		s.stop()
	}
	<-s.ready
	if s.result.response != nil {
		s.result.response.Body.Close()
	}
}
func (s *rpcStream) CloseSend() error { return s.writer.Close() }
func (s *rpcStream) SendMsg(v any) error {
	m, ok := v.(proto.Message)
	if !ok {
		return status.Error(codes.Internal, "invalid request message")
	}
	b, err := (proto.MarshalOptions{AllowPartial: true}).Marshal(m)
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	var prefix [5]byte
	binary.BigEndian.PutUint32(prefix[1:], uint32(len(b)))
	if _, err = s.writer.Write(prefix[:]); err == nil {
		_, err = s.writer.Write(b)
	}
	if err != nil {
		// Hyper's response future can succeed before the request producer finishes.
		// A valid early response wins over the now-closed upload pipe.
		_, headerErr := s.Header()
		return headerErr
	}
	return nil
}
func (s *rpcStream) Header() (metadata.MD, error) {
	s.once.Do(func() {
		<-s.ready
		if s.result.err != nil {
			s.headerErr = rpcIOError(s.result.err)
			return
		}
		r := s.result.response
		s.header = headerMetadata(r.Header)
		encoding := r.Header.Get("grpc-encoding")
		if encoding != "" && encoding != "identity" {
			s.headerErr = status.Errorf(codes.Unimplemented, "Content is compressed with `%s` which isn't supported", encoding)
			return
		}
		if err, present := statusHeader(r.Header); present {
			s.headerErr = err
			s.empty = true
		}
	})
	return s.header, s.headerErr
}
func (s *rpcStream) Trailer() metadata.MD { return s.trailers }
func (s *rpcStream) RecvMsg(v any) error {
	if _, err := s.Header(); err != nil {
		return err
	}
	if s.terminal != nil {
		return s.terminal
	}
	if s.empty {
		s.terminal = io.EOF
		return io.EOF
	}
	var prefix [5]byte
	n, err := io.ReadFull(s.result.response.Body, prefix[:])
	if err == io.EOF && n == 0 {
		s.trailers = headerMetadata(s.result.response.Trailer)
		if terminal, present := statusHeader(s.result.response.Trailer); present {
			s.terminal = terminal
		} else {
			s.terminal = missingStatus(s.result.response.StatusCode)
		}
		if s.terminal == nil {
			s.terminal = io.EOF
		}
		return s.terminal
	}
	if err != nil {
		if err == io.ErrUnexpectedEOF {
			s.terminal = status.Error(codes.Internal, "Unexpected EOF decoding stream.")
		} else {
			s.terminal = rpcIOError(err)
		}
		return s.terminal
	}
	length := binary.BigEndian.Uint32(prefix[1:])
	if prefix[0] == 1 {
		return status.Error(codes.Internal, "protocol error: received message with compressed-flag but no grpc-encoding was specified")
	}
	if prefix[0] != 0 {
		return status.Errorf(codes.Internal, "protocol error: received message with invalid compression flag: %d (valid flags are 0 and 1) while receiving response with status: %d %s", prefix[0], s.result.response.StatusCode, http.StatusText(s.result.response.StatusCode))
	}
	if length > 4*1024*1024 {
		return status.Errorf(codes.OutOfRange, "Error, decoded message length too large: found %d bytes, the limit is: 4194304 bytes", length)
	}
	b := make([]byte, int(length))
	if _, err = io.ReadFull(s.result.response.Body, b); err != nil {
		if err == io.EOF || err == io.ErrUnexpectedEOF {
			return status.Error(codes.Internal, "Unexpected EOF decoding stream.")
		}
		return rpcIOError(err)
	}
	m, ok := v.(proto.Message)
	if !ok {
		return status.Error(codes.Internal, "invalid response message")
	}
	resolver, _ := s.ctx.Value(wireResolverKey{}).(jsoncodec.Resolver)
	if resolver == nil {
		resolver = protoregistry.GlobalTypes
	}
	decoded, err := jsoncodec.DecodeWire(m.ProtoReflect().Descriptor(), b, resolver)
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	proto.Reset(m)
	proto.Merge(m, decoded)
	return nil
}
func headerMetadata(h http.Header) metadata.MD {
	out := metadata.MD{}
	for k, vs := range h {
		out[strings.ToLower(k)] = append([]string(nil), vs...)
	}
	return out
}
func statusHeader(h http.Header) (error, bool) {
	values, ok := h[http.CanonicalHeaderKey("grpc-status")]
	if !ok || len(values) == 0 {
		return nil, false
	}
	// Intentional source crash correction: tonic's malformed-details expect
	// becomes a bounded protocol error, never a panic or successful response.
	if details, exists := h[http.CanonicalHeaderKey("grpc-status-details-bin")]; exists && len(details) > 0 && !validStatusDetails(details[0]) {
		return status.Error(codes.Internal, "invalid grpc-status-details-bin: expected base64 encoded value"), true
	}
	code := codes.Unknown
	raw := values[0]
	n, err := strconv.Atoi(raw)
	if err == nil && strconv.Itoa(n) == raw && n >= 0 && n <= 16 {
		code = codes.Code(n)
	}
	msg := h.Get("grpc-message")
	var decoded strings.Builder
	for i := 0; i < len(msg); i++ {
		if msg[i] == '%' && i+3 <= len(msg) {
			if v, e := url.PathUnescape(msg[i : i+3]); e == nil {
				decoded.WriteString(v)
				i += 2
				continue
			}
		}
		decoded.WriteByte(msg[i])
	}
	msg = decoded.String()
	if !utf8.ValidString(msg) {
		return status.Error(codes.Unknown, "Error deserializing status message header: "+sourceUTF8Error(msg)), true
	}
	if code == codes.OK {
		return nil, true
	}
	return status.Error(code, msg), true
}
func missingStatus(httpStatus int) error {
	code := codes.Unknown
	switch httpStatus {
	case 400:
		code = codes.Internal
	case 401:
		code = codes.Unauthenticated
	case 403:
		code = codes.PermissionDenied
	case 404:
		code = codes.Unimplemented
	case 429, 502, 503, 504:
		code = codes.Unavailable
	case 200:
		return status.Error(codes.Unknown, "protocol error: missing grpc-status trailer, stream was terminated without a final status (possible truncation by a proxy or load balancer)")
	}
	return status.Errorf(code, "grpc-status header missing, mapped from HTTP status code %d", httpStatus)
}
func rpcIOError(err error) error {
	if _, ok := status.FromError(err); ok {
		return err
	}
	if errors.Is(err, context.Canceled) {
		return status.Error(codes.Canceled, "operation was canceled")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return status.Error(codes.DeadlineExceeded, "context deadline exceeded")
	}
	var stream http2.StreamError
	if errors.As(err, &stream) {
		code := codes.Unknown
		switch stream.Code {
		case http2.ErrCodeNo, http2.ErrCodeProtocol, http2.ErrCodeInternal, http2.ErrCodeFlowControl, http2.ErrCodeSettingsTimeout, http2.ErrCodeCompression, http2.ErrCodeConnect:
			code = codes.Internal
		case http2.ErrCodeRefusedStream:
			code = codes.Unavailable
		case http2.ErrCodeCancel:
			code = codes.Canceled
		case http2.ErrCodeEnhanceYourCalm:
			code = codes.ResourceExhausted
		case http2.ErrCodeInadequateSecurity:
			code = codes.PermissionDenied
		}
		return status.Error(code, "h2 protocol error: "+err.Error())
	}
	return status.Error(codes.Unknown, fmt.Sprint(err))
}

// Rust's Utf8Error displays the valid prefix offset and invalid sequence length.
func sourceUTF8Error(text string) string {
	for i := 0; i < len(text); {
		r, n := utf8.DecodeRuneInString(text[i:])
		if r != utf8.RuneError || n != 1 {
			i += n
			continue
		}
		tail := []byte(text[i:])
		if !utf8.FullRune(tail) {
			return fmt.Sprintf("incomplete utf-8 byte sequence from index %d", i)
		}
		width := 1
		lead := tail[0]
		switch {
		case lead >= 0xc2 && lead <= 0xdf:
			width = 2
		case lead >= 0xe0 && lead <= 0xef:
			width = 3
		case lead >= 0xf0 && lead <= 0xf4:
			width = 4
		}
		count := 1
		for count < width && count < len(tail) {
			b := tail[count]
			valid := b >= 0x80 && b <= 0xbf
			if count == 1 {
				switch lead {
				case 0xe0:
					valid = b >= 0xa0 && b <= 0xbf
				case 0xed:
					valid = b >= 0x80 && b <= 0x9f
				case 0xf0:
					valid = b >= 0x90 && b <= 0xbf
				case 0xf4:
					valid = b >= 0x80 && b <= 0x8f
				}
			}
			if !valid {
				break
			}
			count++
		}
		return fmt.Sprintf("invalid utf-8 sequence of %d bytes from index %d", count, i)
	}
	return ""
}
func validStatusDetails(text string) bool {
	if strings.ContainsAny(text, "\r\n") {
		return false
	}
	unpadded := strings.TrimRight(text, "=")
	if len(unpadded) != len(text) {
		offset := len(unpadded) % 4
		if offset < 2 || len(text)-len(unpadded) > 4-offset {
			return false
		}
	}
	_, err := base64.RawStdEncoding.Strict().DecodeString(unpadded)
	return err == nil
}

// hyper1.11.1 proto/h2/mod.rs50-89 removes these after tonic prepares metadata.
// This is the source's explicit rule, not a generic metadata filter.
func stripSourceConnectionHeaders(headers http.Header) {
	for _, name := range []string{"keep-alive", "proxy-connection", "transfer-encoding", "upgrade"} {
		headers.Del(name)
	}
	connection := headers.Get("connection")
	headers.Del("connection")
	for _, b := range []byte(connection) {
		if b != 9 && (b < 32 || b > 126) {
			return
		}
	}
	for _, name := range strings.Split(connection, ",") {
		name = strings.TrimSpace(name)
		headers.Del(name)
		if strings.EqualFold(name, "user-agent") {
			headers["User-Agent"] = nil
		}
	}
}
