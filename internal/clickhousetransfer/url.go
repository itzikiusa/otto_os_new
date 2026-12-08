package clickhousetransfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"otto/internal/aws"
)

// TransferError exposes phase/status without serializing a presigned URL or an
// upstream body. Unwrap retains cancellation identity for structured callers.
type TransferError struct {
	Phase  string
	Status int
	cause  error
}

func (e *TransferError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s failed (HTTP %d)", e.Phase, e.Status)
	}
	return e.Phase + " failed"
}
func (e *TransferError) Unwrap() error { return e.cause }
func failure(phase string, err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		err = u.Err
	}
	return &TransferError{Phase: phase, cause: err}
}

type URLTransport struct {
	client         *http.Client
	ownedTransport *http.Transport
}

func NewURLTransport(client *http.Client) (*URLTransport, error) {
	if client == nil {
		return nil, errors.New("transfer URL client is required")
	}
	copy := *client
	var owned *http.Transport
	transport := client.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	if base, ok := transport.(*http.Transport); ok {
		raw := base.Clone()
		raw.DisableCompression = true
		copy.Transport = raw
		owned = raw
	}
	copy.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &URLTransport{client: &copy, ownedTransport: owned}, nil
}
func request(ctx context.Context, s aws.S3SignedURL, method string, body io.Reader) (*http.Request, error) {
	if s.Method != method {
		return nil, errors.New("URL grant method does not match transfer direction")
	}
	u, e := url.Parse(s.URL)
	if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
		return nil, errors.New("invalid transfer URL")
	}
	req, e := http.NewRequestWithContext(ctx, method, s.URL, body)
	if e != nil {
		return nil, failure("create URL request", e)
	}
	hasEncoding := false
	for key, value := range s.Headers {
		if strings.EqualFold(key, "accept-encoding") {
			hasEncoding = true
		}
		switch strings.ToLower(key) {
		case "host":
			req.Host = value
		case "content-length":
		default:
			req.Header.Set(key, value)
		}
	}
	if !hasEncoding {
		req.Header.Set("Accept-Encoding", "identity")
	}
	return req, nil
}

type URLDownload struct {
	Body        io.ReadCloser
	Length      *uint64
	ContentType string
}
type downloadBody struct {
	io.ReadCloser
	ctx context.Context
}

func (b downloadBody) Read(p []byte) (int, error) {
	n, e := b.ReadCloser.Read(p)
	if n > 0 {
		report(b.ctx, "reading", uint64(n))
	}
	if e != nil && !errors.Is(e, io.EOF) {
		return n, failure("URL download", e)
	}
	return n, e
}
func (t *URLTransport) Download(ctx context.Context, s aws.S3SignedURL) (URLDownload, error) {
	req, e := request(ctx, s, http.MethodGet, nil)
	if e != nil {
		return URLDownload{}, e
	}
	resp, e := t.client.Do(req)
	if e != nil {
		return URLDownload{}, failure("URL download", e)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		_ = resp.Body.Close()
		return URLDownload{}, &TransferError{Phase: "URL download", Status: resp.StatusCode}
	}
	var length *uint64
	if resp.ContentLength >= 0 {
		v := uint64(resp.ContentLength)
		length = &v
	}
	return URLDownload{Body: downloadBody{ReadCloser: resp.Body, ctx: ctx}, Length: length, ContentType: resp.Header.Get("Content-Type")}, nil
}

type URLUploadResult struct {
	Bytes uint64
	ETag  string
}

// exactBody probes EOF before returning its final payload chunk. An overlong,
// short or interrupted source cannot be reported as a completed PUT. A remote
// may already have accepted a prefix, so callers must not automatically retry.
type exactBody struct {
	ctx       context.Context
	source    io.ReadCloser
	remaining uint64
	bytes     uint64
	verified  bool
	readErr   error
	mu        sync.Mutex
	once      sync.Once
	closed    atomic.Bool
}

func (b *exactBody) probe() error {
	var one [1]byte
	for n := 0; n < 100; n++ {
		got, e := b.source.Read(one[:])
		if got > 0 {
			return errors.New("upload body exceeds declared length")
		}
		if e != nil {
			if errors.Is(e, io.EOF) {
				b.verified = true
				return io.EOF
			}
			return e
		}
	}
	return io.ErrNoProgress
}
func (b *exactBody) Read(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if len(p) == 0 {
		return 0, nil
	}
	if b.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	if b.readErr != nil {
		return 0, b.readErr
	}
	if b.verified {
		return 0, io.EOF
	}
	if b.remaining == 0 {
		e := b.probe()
		if e != io.EOF {
			b.readErr = e
		}
		return 0, e
	}
	if uint64(len(p)) > b.remaining {
		p = p[:int(b.remaining)]
	}
	n, e := b.source.Read(p)
	b.bytes += uint64(n)
	if n > 0 {
		report(b.ctx, "uploading", uint64(n))
	}
	b.remaining -= uint64(n)
	if e != nil {
		if errors.Is(e, io.EOF) {
			if b.remaining != 0 {
				e = io.ErrUnexpectedEOF
			} else {
				b.verified = true
			}
		}
		if e != io.EOF {
			b.readErr = e
		}
		return n, e
	}
	if b.remaining == 0 {
		e = b.probe()
		if e != io.EOF {
			b.readErr = e
		}
		return n, e
	}
	return n, nil
}
func (b *exactBody) Close() error {
	var e error
	b.once.Do(func() { b.closed.Store(true); e = b.source.Close() })
	b.mu.Lock()
	b.mu.Unlock()
	return e
}
func (t *URLTransport) Upload(ctx context.Context, s aws.S3SignedURL, source io.ReadCloser, length uint64) (URLUploadResult, error) {
	if source == nil {
		return URLUploadResult{}, errors.New("upload body is required")
	}
	body := &exactBody{source: source, remaining: length, ctx: ctx}
	defer body.Close()
	stop := context.AfterFunc(ctx, func() { _ = body.Close() })
	defer stop()
	if length > math.MaxInt64 {
		return URLUploadResult{}, errors.New("upload length exceeds HTTP signed length range")
	}
	req, e := request(ctx, s, http.MethodPut, body)
	if e != nil {
		return URLUploadResult{}, e
	}
	for k, v := range s.Headers {
		if strings.EqualFold(k, "content-length") {
			n, e := strconv.ParseUint(v, 10, 64)
			if e != nil || n != length {
				return URLUploadResult{}, errors.New("signed Content-Length does not match upload length")
			}
		}
	}
	req.ContentLength = int64(length)
	if length == 0 {
		_, e = body.Read(make([]byte, 1))
		if e != io.EOF {
			return URLUploadResult{}, failure("URL upload length", e)
		}
		req.Body = http.NoBody
	}
	resp, e := t.client.Do(req)
	if e != nil {
		if ctx.Err() != nil {
			e = ctx.Err()
		}
		return URLUploadResult{}, failure("URL upload", e)
	}
	_ = resp.Body.Close()
	_ = body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return URLUploadResult{}, &TransferError{Phase: "URL upload", Status: resp.StatusCode}
	}
	body.mu.Lock()
	defer body.mu.Unlock()
	if ctx.Err() != nil {
		return URLUploadResult{}, failure("URL upload", ctx.Err())
	}
	if body.readErr != nil {
		return URLUploadResult{}, failure("URL upload length", body.readErr)
	}
	if body.bytes != length || !body.verified {
		return URLUploadResult{}, failure("URL upload incomplete", io.ErrUnexpectedEOF)
	}
	return URLUploadResult{Bytes: body.bytes, ETag: resp.Header.Get("ETag")}, nil
}

// Close releases only the idle pool this adapter cloned; it does not close a
// caller's custom shared RoundTripper or alter its network policy.
func (t *URLTransport) Close() error {
	if t.ownedTransport != nil {
		t.ownedTransport.CloseIdleConnections()
	}
	return nil
}
