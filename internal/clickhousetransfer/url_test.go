package clickhousetransfer

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"otto/internal/aws"
	"otto/internal/netguard"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestURLExactBytesHeadersMethodAndEscapedPath(t *testing.T) {
	payload := []byte{0xff, 0, 1, '\n', 0xc3}
	rawPath := "/bucket/a%2Fb//../literal%252F?X-Amz-Signature=secret&x=a%2Bb"
	var received []byte
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI != rawPath || r.Host != "signed.example" || r.Header.Get("X-Custom") != "exact  value" {
			t.Errorf("request mutation: %s %s %q", r.RequestURI, r.Host, r.Header.Get("X-Custom"))
		}
		if r.Method == "GET" {
			w.Header().Set("Content-Encoding", "gzip")
			_, _ = w.Write(payload)
			return
		}
		if r.Method != "PUT" || r.ContentLength != int64(len(payload)) {
			t.Errorf("method/length %s %d", r.Method, r.ContentLength)
		}
		received, _ = io.ReadAll(r.Body)
		w.WriteHeader(200)
	}))
	defer peer.Close()
	tr, e := NewURLTransport(peer.Client())
	if e != nil {
		t.Fatal(e)
	}
	signed := aws.S3SignedURL{Method: "GET", URL: peer.URL + rawPath, Headers: map[string]string{"host": "signed.example", "x-custom": "exact  value"}}
	dl, e := tr.Download(context.Background(), signed)
	if e != nil {
		t.Fatal(e)
	}
	got, e := io.ReadAll(dl.Body)
	_ = dl.Body.Close()
	if e != nil || !bytes.Equal(got, payload) {
		t.Fatalf("binary download %x %v", got, e)
	}
	signed.Method = "PUT"
	signed.Headers["content-length"] = "5"
	res, e := tr.Upload(context.Background(), signed, io.NopCloser(bytes.NewReader(payload)), uint64(len(payload)))
	if e != nil || res.Bytes != uint64(len(payload)) || !bytes.Equal(received, payload) {
		t.Fatalf("upload %+v %x %v", res, received, e)
	}
}
func TestURLRefusesRedirectAndRedactsEveryFailure(t *testing.T) {
	var destinationCalls int
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { destinationCalls++; w.WriteHeader(200) }))
	defer target.Close()
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/redirect" {
			http.Redirect(w, r, target.URL+"?X-Amz-Signature=secret", 307)
			return
		}
		w.WriteHeader(403)
		_, _ = w.Write([]byte("secret upstream details X-Amz-Security-Token=private"))
	}))
	defer peer.Close()
	tr, _ := NewURLTransport(peer.Client())
	for _, path := range []string{"/denied", "/redirect"} {
		_, e := tr.Download(context.Background(), aws.S3SignedURL{Method: "GET", URL: peer.URL + path + "?X-Amz-Signature=secret"})
		if e == nil || strings.Contains(e.Error(), "secret") || strings.Contains(e.Error(), "private") || strings.Contains(e.Error(), "Signature") {
			t.Fatalf("unsafe error %v", e)
		}
	}
	if destinationCalls != 0 {
		t.Fatal("signed request silently redirected")
	}
	if _, e := tr.Download(context.Background(), aws.S3SignedURL{Method: "PUT", URL: peer.URL}); e == nil {
		t.Fatal("GET accepted PUT grant")
	}
}
func TestURLExactLengthShortLongZeroAndSignedMismatch(t *testing.T) {
	var calls int
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_, _ = io.Copy(io.Discard, r.Body)
		w.WriteHeader(200)
	}))
	defer peer.Close()
	tr, _ := NewURLTransport(peer.Client())
	for _, tc := range []struct {
		body   string
		length uint64
	}{{"short", 8}, {"toolong", 3}, {"x", 0}} {
		_, e := tr.Upload(context.Background(), aws.S3SignedURL{Method: "PUT", URL: peer.URL}, io.NopCloser(strings.NewReader(tc.body)), tc.length)
		if e == nil {
			t.Fatalf("accepted length %+v", tc)
		}
	}
	if _, e := tr.Upload(context.Background(), aws.S3SignedURL{Method: "PUT", URL: peer.URL, Headers: map[string]string{"content-length": "9"}}, io.NopCloser(strings.NewReader("ok")), 2); e == nil {
		t.Fatal("signed length mismatch")
	}
	res, e := tr.Upload(context.Background(), aws.S3SignedURL{Method: "PUT", URL: peer.URL}, io.NopCloser(strings.NewReader("")), 0)
	if e != nil || res.Bytes != 0 {
		t.Fatalf("empty PUT %+v %v", res, e)
	}
	_ = calls
}
func TestURLCancellationUnblocksDownload(t *testing.T) {
	ready := make(chan struct{})
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		close(ready)
		<-r.Context().Done()
	}))
	defer peer.Close()
	tr, _ := NewURLTransport(peer.Client())
	ctx, cancel := context.WithCancel(context.Background())
	dl, e := tr.Download(ctx, aws.S3SignedURL{Method: "GET", URL: peer.URL + "?X-Amz-Signature=secret"})
	if e != nil {
		t.Fatal(e)
	}
	<-ready
	done := make(chan error, 1)
	go func() { _, e := io.ReadAll(dl.Body); done <- e }()
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("cancel lost %v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled read remained blocked")
	}
	_ = dl.Body.Close()
}

func TestSignedEmptyAcceptEncodingIsNotRewritten(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Values("Accept-Encoding"); len(got) != 1 || got[0] != "" {
			t.Errorf("signed empty header changed: %#v", got)
		}
		_, _ = w.Write([]byte{0xff, 0})
	}))
	defer peer.Close()
	tr, _ := NewURLTransport(peer.Client())
	dl, e := tr.Download(context.Background(), aws.S3SignedURL{Method: "GET", URL: peer.URL, Headers: map[string]string{"accept-encoding": ""}})
	if e != nil {
		t.Fatal(e)
	}
	_, e = io.Copy(io.Discard, dl.Body)
	_ = dl.Body.Close()
	if e != nil {
		t.Fatal(e)
	}
}
func TestUploadCancellationClosesBlockedSource(t *testing.T) {
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.Copy(io.Discard, r.Body) }))
	defer peer.Close()
	tr, _ := NewURLTransport(peer.Client())
	source, sink := io.Pipe()
	defer sink.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := tr.Upload(ctx, aws.S3SignedURL{Method: "PUT", URL: peer.URL}, source, 1024); done <- e }()
	cancel()
	select {
	case e := <-done:
		if !errors.Is(e, context.Canceled) {
			t.Fatalf("cancellation not retained %v", e)
		}
	case <-time.After(time.Second):
		t.Fatal("upload cancellation retained blocked source")
	}
}

func TestUploadProgressCountsActualConsumedBodyBytes(t *testing.T) {
	payload := bytes.Repeat([]byte{0xff, 0, 1, 2}, 32*1024)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, e := io.Copy(io.Discard, r.Body)
		if e != nil || n != int64(len(payload)) {
			t.Errorf("peer received %d %v", n, e)
		}
	}))
	defer peer.Close()
	tr, _ := NewURLTransport(peer.Client())
	var observed atomic.Uint64
	ctx := context.WithValue(context.Background(), progressKey{}, func(p progressUpdate) {
		if p.stage != "uploading" {
			t.Errorf("unexpected progress stage %s", p.stage)
		}
		observed.Add(p.bytes)
	})
	if _, e := tr.Upload(ctx, aws.S3SignedURL{Method: "PUT", URL: peer.URL}, io.NopCloser(bytes.NewReader(payload)), uint64(len(payload))); e != nil {
		t.Fatal(e)
	}
	if observed.Load() != uint64(len(payload)) {
		t.Fatalf("progress claimed %d consumed bytes, actual%d", observed.Load(), len(payload))
	}
}

type fixturePublicResolver struct{}

func (fixturePublicResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("8.8.8.8")}, nil
}
func TestGuardedPublicSignedURLPreservesTargetAndEncodedArtifact(t *testing.T) {
	var artifact bytes.Buffer
	zipper := gzip.NewWriter(&artifact)
	_, _ = zipper.Write([]byte{0xff, 0, 1, 2})
	_ = zipper.Close()
	type observed struct{ uri, host, encoding string }
	seen := make(chan observed, 1)
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen <- observed{r.RequestURI, r.Host, r.Header.Get("Accept-Encoding")}
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(artifact.Bytes())
	}))
	defer peer.Close()
	endpoint, _ := url.Parse(peer.URL)
	guard := &netguard.Guard{Resolver: fixturePublicResolver{}, Proxy: func(*http.Request) (*url.URL, error) { return nil, nil }, DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
		if address != net.JoinHostPort("8.8.8.8", endpoint.Port()) {
			t.Errorf("unvetted destination dial %s", address)
		}
		return (&net.Dialer{}).DialContext(ctx, network, endpoint.Host)
	}}
	client := guard.NewClientWithOptions(netguard.ClientOptions{PreserveSignedURLBytes: true, DisableCompression: true})
	client.Timeout = 2 * time.Second
	defer client.CloseIdleConnections()
	transport, e := NewURLTransport(client)
	if e != nil {
		t.Fatal(e)
	}
	defer transport.Close()
	host := "PUBLIC.EXAMPLE:" + endpoint.Port()
	target := "/bucket/a%2Fb//../literal%252F?X-Amz-Signature=fixture&x=a%2Bb"
	download, e := transport.Download(context.Background(), aws.S3SignedURL{Method: "GET", URL: "http://" + host + target, Headers: map[string]string{"host": host, "accept-encoding": ""}})
	if e != nil {
		t.Fatal(e)
	}
	raw, e := io.ReadAll(download.Body)
	_ = download.Body.Close()
	actual := <-seen
	if e != nil || !bytes.Equal(raw, artifact.Bytes()) || actual.uri != target || actual.host != host || actual.encoding != "" {
		t.Fatalf("guarded signed transfer changed target/header/artifact: uri%q host%q encoding%q raw%v error%v", actual.uri, actual.host, actual.encoding, bytes.Equal(raw, artifact.Bytes()), e)
	}
}
