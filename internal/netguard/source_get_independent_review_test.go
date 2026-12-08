package netguard

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Pinned reqwest0.13.5 ClientBuilder::new inserts Accept: */* and no UA.
// The browser reader uses that builder without adding either header itself.
func TestIndependentSourceGETReaderDefaultHeaders(t *testing.T) {
	for _, path := range []string{"/ordinary", "/malformed%%tail"} {
		t.Run(path, func(t *testing.T) {
			g := sourcePercentGuard("8.8.8.8")
			observed := make(chan http.Header, 1)
			g.DialContext = func(context.Context, string, string) (net.Conn, error) {
				a, b := net.Pipe()
				done := make(chan struct{})
				t.Cleanup(func() { a.Close(); b.Close(); <-done })
				go func() {
					defer close(done)
					defer b.Close()
					_, headers, _ := sourceReadHeaders(bufio.NewReader(b))
					observed <- headers
					_, _ = io.WriteString(b, "HTTP/1.1 200 OK\r\nContent-Length: 0\r\n\r\n")
				}()
				return a, nil
			}
			base := g.NewClientWithOptions(ClientOptions{DisableCompression: true})
			defer base.CloseIdleConnections()
			transport, err := NewSourceGETTransport(SourceGETTransportOptions{Guard: g, Base: base.Transport})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			request, err := NewSourceGETRequest(ctx, "http://public.example"+path)
			if err != nil {
				t.Fatal(err)
			}
			request.Header["User-Agent"] = []string{""} // current reader's stdlib-UA suppression
			response, err := transport.RoundTrip(request)
			if err != nil {
				t.Fatal(err)
			}
			response.Body.Close()
			headers := <-observed
			if headers.Get("Accept") != "*/*" {
				t.Errorf("source default Accept missing: %v", headers)
			}
			if _, present := headers["User-Agent"]; present {
				t.Errorf("source reader has no UA field, including empty UA: %v", headers)
			}
		})
	}
}

// Locked Hyper's httparse parser accepts LF-only newlines and leading empty
// lines (httparse Response::parse_with_config + skip_empty_lines).
func TestIndependentSourceGETResponseSourceLineEndings(t *testing.T) {
	for name, wire := range map[string]string{
		"lf":           "HTTP/1.1 200 OK\nContent-Length: 2\n\nok",
		"leading-crlf": "\r\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok",
		"leading-lf":   "\nHTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok",
	} {
		t.Run(name, func(t *testing.T) {
			request, _ := NewSourceGETRequest(context.Background(), "http://public.example/a%%tail")
			response, err := readSourceGETResponse(bufio.NewReader(strings.NewReader(wire)), request)
			if err != nil {
				t.Fatal("source-valid response rejected", err)
			}
			defer response.Body.Close()
			body, err := io.ReadAll(response.Body)
			if err != nil || response.StatusCode != 200 || string(body) != "ok" {
				t.Fatal(response.StatusCode, string(body), err)
			}
		})
	}
}
