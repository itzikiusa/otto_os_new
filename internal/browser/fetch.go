package browser

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"otto/internal/netguard"
	"otto/internal/rustutf8"
	"strings"
	"time"
)

type Fetcher struct {
	client *http.Client
	guard  *netguard.Guard
	budget time.Duration
}

func NewFetcher(guard *netguard.Guard) *Fetcher {
	if guard == nil {
		guard = &netguard.Guard{}
	}
	return &Fetcher{client: guard.NewClientWithOptions(netguard.ClientOptions{DisableCompression: true}), guard: guard, budget: PageTimeoutSeconds * time.Second}
}
func IsPageContentType(contentType string) bool {
	mime := asciiLower(strings.TrimSpace(strings.SplitN(contentType, ";", 2)[0]))
	return mime == "" || strings.HasPrefix(mime, "text/") || mime == "application/xhtml+xml" || mime == "application/xml" || mime == "application/json" || strings.HasSuffix(mime, "+xml") || strings.HasSuffix(mime, "+json")
}
func (f *Fetcher) FetchRaw(parent context.Context, raw string) (string, error) {
	ctx, cancel := context.WithTimeout(parent, f.budget)
	defer cancel()
	secs := uint64(f.budget / time.Second)
	if secs < 1 {
		secs = 1
	}
	failure := func(err error) error {
		if parent.Err() != nil {
			return parent.Err()
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return &EngineError{Kind: Timeout, Seconds: secs}
		}
		return &EngineError{Kind: Navigation, Message: err.Error()}
	}
	req, err := netguard.NewSourceGETRequest(ctx, raw)
	if err != nil {
		return "", failure(err)
	}
	// The source plain reader adds neither a browser UA nor automatic gzip.
	req.Header["User-Agent"] = []string{""}
	transport, err := netguard.NewSourceGETTransport(netguard.SourceGETTransportOptions{Guard: f.guard, Base: f.client.Transport})
	if err != nil {
		return "", failure(err)
	}
	resp, err := netguard.DoSourceGET(transport, req)
	if err != nil {
		return "", failure(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); headerText(ct) && !IsPageContentType(ct) {
		return "", &EngineError{Kind: Navigation, Message: fmt.Sprintf("not a web page (%s) — the reader shows HTML and text; download it instead", strings.TrimSpace(strings.SplitN(ct, ";", 2)[0]))}
	}
	// A non-2xx status is deliberately not an error in the source reader.
	// Read no more than cap+1; the absolute request context covers all chunks.
	buf, err := io.ReadAll(io.LimitReader(resp.Body, PageByteCap+1))
	if err != nil {
		return "", failure(err)
	}
	if len(buf) > PageByteCap {
		return "", &EngineError{Kind: TooLarge, Limit: PageByteCap}
	}
	return rustutf8.Lossy(buf), nil
}
func (f *Fetcher) Close() { f.client.CloseIdleConnections() }

type Fallback struct {
	fetcher   *Fetcher
	extractor Extractor
}

func NewFallback(guard *netguard.Guard, extractor Extractor) (*Fallback, error) {
	if extractor == nil {
		return nil, fmt.Errorf("browser: source-compatible extractor is required")
	}
	return &Fallback{fetcher: NewFetcher(guard), extractor: extractor}, nil
}
func (f *Fallback) FetchPage(ctx context.Context, raw string) (Page, error) {
	html, err := f.fetcher.FetchRaw(ctx, raw)
	if err != nil {
		return Page{}, err
	}
	return f.extractor.Extract(ctx, raw, html, true, f.Name())
}
func (f *Fallback) Login(context.Context, string, string, string) (bool, error) {
	return false, UnsupportedLogin()
}
func (f *Fallback) Name() string      { return "fallback" }
func (f *Fallback) Usable() bool      { return true }
func (f *Fallback) OwnsProcess() bool { return false }
func (f *Fallback) Close()            { f.fetcher.Close() }

// Rust HeaderValue::to_str ignores a Content-Type containing non-visible bytes.
func headerText(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] != '\t' && (s[i] < 32 || s[i] >= 127) {
			return false
		}
	}
	return true
}

func asciiLower(s string) string {
	buf := []byte(s)
	for i, c := range buf {
		if c >= 'A' && c <= 'Z' {
			buf[i] = c + ('a' - 'A')
		}
	}
	return string(buf)
}
