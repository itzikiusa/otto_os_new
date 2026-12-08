package k8s

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func independentRawUnix(t *testing.T, raw string) *unixHTTPClient {
	t.Helper()
	c, _, _ := privateUnixHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, raw)
	}))
	return c
}
func TestIndependentUnixResponseSourceHeaderLimits(t *testing.T) {
	cases := map[string]string{
		"101fields":     "HTTP/1.1 200 OK\r\n" + strings.Repeat("X-A: v\r\n", 101) + "Content-Length: 0\r\nConnection: close\r\n\r\n",
		"oversizedhead": "HTTP/1.1 200 OK\r\nX-Big: " + strings.Repeat("x", 512*1024) + "\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
		"obsoletefold":  "HTTP/1.1 200 OK\r\nX-A: one\r\n two\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			c := independentRawUnix(t, raw)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/fixture", nil)
			resp, err := c.RoundTrip(req)
			if resp != nil {
				resp.Body.Close()
			}
			if err == nil {
				t.Error("source default Hyper parser rejects this response head; custom client accepted it")
			}
		})
	}
}
func TestIndependentUnixSourceForwardedResponseHeaders(t *testing.T) {
	raw := "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nTrailer: X-End\r\nPragma: no-cache\r\nConnection: close\r\n\r\n2\r\nok\r\n0\r\nX-End: done\r\n\r\n"
	c := independentRawUnix(t, raw)
	processCtx, stop := context.WithCancel(context.Background())
	defer stop()
	g := &KubeProxy{transport: c, process: &logProcess{ctx: processCtx}}
	result, err := g.Request(context.Background(), "GET", "/fixture", nil, nil, time.Second, 32)
	if err != nil {
		t.Fatal(err)
	}
	if string(result.Body) != "ok" || result.Truncated {
		t.Fatal("bad body", result)
	}
	headers := map[string]string{}
	for _, p := range result.Headers {
		headers[p[0]] = p[1]
	}
	if headers["transfer-encoding"] != "chunked" {
		t.Error("source RawResponse preserves Transfer-Encoding")
	}
	if headers["trailer"] != "X-End" {
		t.Error("source RawResponse preserves Trailer header")
	}
	if _, ok := headers["cache-control"]; ok {
		t.Error("source RawResponse does not invent Cache-Control from Pragma")
	}
}
func TestIndependentUnixShutdownWithUnconsumedBody(t *testing.T) {
	c, _, _ := privateUnixHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		<-r.Context().Done()
	}))
	req, _ := http.NewRequest("GET", "http://localhost/fixture", nil)
	resp, err := c.RoundTrip(req)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { c.CloseIdleConnections(); close(done) }()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Error("shutdown waits on caller to read/close an already canceled body")
	}
	resp.Body.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("shutdown still blocked after body close")
	}
}
func TestIndependentUnixDeadlineHeaderAndBody(t *testing.T) {
	for _, headers := range []bool{false, true} {
		t.Run(map[bool]string{false: "header", true: "body"}[headers], func(t *testing.T) {
			c, _, _ := privateUnixHTTP(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if headers {
					w.WriteHeader(200)
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}))
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/fixture", nil)
			started := time.Now()
			resp, err := c.RoundTrip(req)
			if err == nil {
				_, err = io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			if err == nil {
				t.Error("incomplete request succeeded")
			}
			if time.Since(started) > time.Second {
				t.Error("deadline not honored")
			}
		})
	}
}
func TestIndependentUnixNoBodyStatusesAndGzip(t *testing.T) {
	for _, status := range []string{"204 No Content", "304 Not Modified", "101 Switching Protocols"} {
		t.Run(status, func(t *testing.T) {
			c := independentRawUnix(t, "HTTP/1.1 "+status+"\r\nConnection: close\r\n\r\n")
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/fixture", nil)
			resp, err := c.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			body, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || len(body) != 0 {
				t.Fatal(body, err)
			}
		})
	}
	t.Run("head", func(t *testing.T) {
		c := independentRawUnix(t, "HTTP/1.1 200 OK\r\nContent-Length: 999\r\nConnection: close\r\n\r\n")
		req, _ := http.NewRequest("HEAD", "http://localhost/fixture", nil)
		resp, err := c.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || len(b) != 0 {
			t.Fatal(b, err)
		}
	})
	t.Run("gzip-kept-opaque", func(t *testing.T) {
		data := "\x1f\x8bfixture"
		c := independentRawUnix(t, "HTTP/1.1 200 OK\r\nContent-Encoding: gzip\r\nContent-Length: 9\r\nConnection: close\r\n\r\n"+data)
		req, _ := http.NewRequest("GET", "http://localhost/fixture", nil)
		resp, err := c.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(b) != data || resp.Header.Get("Content-Encoding") != "gzip" {
			t.Fatal(b, err)
		}
	})
}

func TestIndependentUnixSourceTransferCodings(t *testing.T) {
	for _, tc := range []struct{ name, header, body string }{
		{"stacked", "Transfer-Encoding: gzip, chunked\r\n", "2\r\nok\r\n0\r\n\r\n"},
		{"close-delimited", "Transfer-Encoding: gzip\r\n", "ok"},
		{"split-fields", "Transfer-Encoding: gzip\r\nTransfer-Encoding: chunked\r\n", "2\r\nok\r\n0\r\n\r\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := independentRawUnix(t, "HTTP/1.1 200 OK\r\n"+tc.header+"Connection: close\r\n\r\n"+tc.body)
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			req, _ := http.NewRequestWithContext(ctx, "GET", "http://localhost/fixture", nil)
			resp, err := c.RoundTrip(req)
			if err != nil {
				t.Fatalf("source Hyper accepts response transfer coding: %v", err)
			}
			b, err := io.ReadAll(resp.Body)
			resp.Body.Close()
			if err != nil || string(b) != "ok" {
				t.Fatal(string(b), err)
			}
		})
	}
}
func TestIndependentUnixMalformedBodyRetires(t *testing.T) {
	for _, raw := range []string{
		"HTTP/1.1 200 OK\r\nContent-Length: 3\r\nConnection: close\r\n\r\nab",
		"HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\nz\r\nok\r\n0\r\n\r\n",
	} {
		c := independentRawUnix(t, raw)
		req, _ := http.NewRequest("GET", "http://localhost/fixture", nil)
		resp, err := c.RoundTrip(req)
		if err == nil {
			_, err = io.ReadAll(resp.Body)
			resp.Body.Close()
		}
		if err == nil {
			t.Error("malformed/incomplete body accepted")
		}
		c.mu.Lock()
		idle := len(c.idle)
		c.mu.Unlock()
		if idle != 0 {
			t.Error("bad framing connection reused")
		}
	}
}

func TestIndependentUnixSourceTrailerBoundaries(t *testing.T) {
	for _, tc := range []struct {
		name, trailers string
		valid          bool
	}{
		{"valid8KiB", "X-Large: " + strings.Repeat("x", 8*1024) + "\r\n", true},
		{"101fields", strings.Repeat("X-A: v\r\n", 101), false},
		{"obsoletefold", "X-A: one\r\n two\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := independentRawUnix(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n2\r\nok\r\n0\r\n"+tc.trailers+"\r\n")
			req, _ := http.NewRequest("GET", "http://localhost/fixture", nil)
			resp, err := c.RoundTrip(req)
			if err == nil {
				_, err = io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			if tc.valid && err != nil {
				t.Fatalf("source accepts trailer under16KiB/100fields: %v", err)
			}
			if !tc.valid && err == nil {
				t.Error("source rejects this malformed/over-count trailer")
			}
		})
	}
}
func TestIndependentUnixSourceChunkExtension8KiB(t *testing.T) {
	c := independentRawUnix(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n2;"+strings.Repeat("x", 8*1024)+"\r\nok\r\n0\r\n\r\n")
	req, _ := http.NewRequest("GET", "http://localhost/fixture", nil)
	resp, err := c.RoundTrip(req)
	if err == nil {
		_, err = io.ReadAll(resp.Body)
		resp.Body.Close()
	}
	if err != nil {
		t.Fatalf("source accepts chunk extensions below cumulative16KiB cap: %v", err)
	}
}

func TestUnixHTTPExactChunkAndTrailerLimits(t *testing.T) {
	for _, tc := range []struct {
		name, body string
		valid      bool
	}{
		{"extensions-limit-minus-one", "1;" + strings.Repeat("x", unixHTTPChunkExtensionsLimit-1) + "\r\na\r\n0\r\n\r\n", true},
		{"extensions-at-limit", "1;" + strings.Repeat("x", unixHTTPChunkExtensionsLimit) + "\r\na\r\n0\r\n\r\n", false},
		{"extensions-cumulative", "1;" + strings.Repeat("x", 8192) + "\r\na\r\n1;" + strings.Repeat("x", 8192) + "\r\nb\r\n0\r\n\r\n", false},
		{"trailers100", "0\r\n" + strings.Repeat("X: v\r\n", 100) + "\r\n", true},
		{"trailers-limit-minus-one", "0\r\nX: " + strings.Repeat("v", unixHTTPTrailersLimit-8) + "\r\n\r\n", true},
		{"trailers-at-limit", "0\r\nX: " + strings.Repeat("v", unixHTTPTrailersLimit-7) + "\r\n\r\n", false},
		{"size-whitespace", "1 \t ;x\r\na\r\n0\r\n\r\n", true},
		{"size-digit-after-whitespace", "1 1\r\na\r\n0\r\n\r\n", false},
		{"size-overflow", "10000000000000000\r\na\r\n0\r\n\r\n", false},
		{"extension-plain-lf", "1;x\ny\r\na\r\n0\r\n\r\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := independentRawUnix(t, "HTTP/1.1 200 OK\r\nTransfer-Encoding: chunked\r\nConnection: close\r\n\r\n"+tc.body)
			req, _ := http.NewRequest("GET", "http://localhost/fixture", nil)
			resp, err := c.RoundTrip(req)
			if err == nil {
				_, err = io.ReadAll(resp.Body)
				resp.Body.Close()
			}
			if tc.valid && err != nil {
				t.Fatal(err)
			}
			if !tc.valid && err == nil {
				t.Fatal("source malformed/over-limit framing accepted")
			}
		})
	}
}

func TestIndependentUnixSourceStatusLineGrammar(t *testing.T) {
	for _, line := range []string{"HTTP/2.0 200 OK", "HTTP/1.1 099 Invalid"} {
		t.Run(line, func(t *testing.T) {
			c := independentRawUnix(t, line+"\r\nContent-Length: 0\r\nConnection: close\r\n\r\n")
			req, _ := http.NewRequest("GET", "http://localhost/fixture", nil)
			resp, err := c.RoundTrip(req)
			if resp != nil {
				resp.Body.Close()
			}
			if err == nil {
				t.Error("source HTTP/1 parser rejects this version/status")
			}
		})
	}
}
