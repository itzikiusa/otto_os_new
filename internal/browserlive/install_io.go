package browserlive

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"os"
	"os/exec"
	"otto/internal/netguard"
	"strings"
	"sync"
	"time"
)

// HTTPFetcher uses the shared guarded transport: redirects and every DNS
// answer are checked, including the address actually used for the connection.
type HTTPFetcher struct{ Client *http.Client }

func NewHTTPFetcher() *HTTPFetcher {
	client := netguard.NewClient()
	client.Transport = connectDeadlineTransport{base: client.Transport, timeout: 30 * time.Second}
	return &HTTPFetcher{Client: client}
}
func (f HTTPFetcher) Open(ctx context.Context, url string) (*uint64, DownloadStream, error) {
	client := f.Client
	if client == nil {
		client = NewHTTPFetcher().Client
	}
	request, e := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if e != nil {
		return nil, nil, fmt.Errorf("download request failed: %w", e)
	}
	response, e := client.Do(request)
	if e != nil {
		return nil, nil, fmt.Errorf("download request failed: %w", e)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		_ = response.Body.Close()
		return nil, nil, fmt.Errorf("download failed: HTTP %s", response.Status)
	}
	var length *uint64
	if response.ContentLength >= 0 {
		n := uint64(response.ContentLength)
		length = &n
	}
	return length, &httpDownloadStream{body: response.Body}, nil
}

type httpDownloadStream struct {
	body     io.ReadCloser
	once     sync.Once
	closeErr error
	pending  error
}

func (s *httpDownloadStream) Close() error {
	s.once.Do(func() { s.closeErr = s.body.Close() })
	return s.closeErr
}
func (s *httpDownloadStream) Next(ctx context.Context) ([]byte, error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	if s.pending != nil {
		e := s.pending
		s.pending = nil
		if errors.Is(e, io.EOF) {
			return nil, nil
		}
		return nil, e
	}
	stop := context.AfterFunc(ctx, func() { _ = s.Close() })
	defer stop()
	buffer := make([]byte, 32*1024)
	n, e := s.body.Read(buffer)
	if n > 0 {
		s.pending = e
		return buffer[:n], nil
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if errors.Is(e, io.EOF) {
		return nil, nil
	}
	return buffer[:0], e
}

// Ditto preserves the app bundle symlinks and code signature; generic archive
// unpackers do not preserve Chromium's Versions/Current bundle links.
type DittoExtractor struct {
	Run func(context.Context, string, ...string) ([]byte, error)
}

func (d DittoExtractor) Extract(ctx context.Context, archive, destination string) error {
	if e := os.MkdirAll(destination, 0777); e != nil {
		return fmt.Errorf("create %s: %w", destination, e)
	}
	run := d.Run
	if run == nil {
		run = func(ctx context.Context, name string, args ...string) ([]byte, error) {
			command := exec.CommandContext(ctx, name, args...)
			return command.Output()
		}
	}
	stderr, e := run(ctx, "/usr/bin/ditto", "-x", "-k", archive, destination)
	if e != nil {
		var exit *exec.ExitError
		if errors.As(e, &exit) {
			stderr = exit.Stderr
		}
		return fmt.Errorf("ditto failed: %s", strings.TrimSpace(string(stderr)))
	}
	return nil
}

// The source installer has a connection deadline, not a total request deadline:
// slow archive transfers keep their independent sixty-second per-chunk budget.
type connectDeadlineTransport struct {
	base    http.RoundTripper
	timeout time.Duration
}

func (t connectDeadlineTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithCancel(request.Context())
	timer := time.AfterFunc(t.timeout, cancel)
	trace := &httptrace.ClientTrace{GetConn: func(string) {}, GotConn: func(httptrace.GotConnInfo) { timer.Stop() }}
	request = request.Clone(httptrace.WithClientTrace(ctx, trace))
	response, e := t.base.RoundTrip(request)
	timer.Stop()
	if e != nil {
		cancel()
		return nil, e
	}
	response.Body = &cancelDownloadBody{ReadCloser: response.Body, cancel: cancel}
	return response, nil
}

type cancelDownloadBody struct {
	io.ReadCloser
	cancel context.CancelFunc
}

func (b *cancelDownloadBody) Close() error { defer b.cancel(); return b.ReadCloser.Close() }
