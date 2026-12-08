package channels

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"otto/internal/netguard"
	"time"
)

func jsonWire(v any) ([]byte, error) {
	var out bytes.Buffer
	e := json.NewEncoder(&out)
	e.SetEscapeHTML(false)
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(out.Bytes(), []byte{'\n'}), nil
}
func buildHTTPClient(timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// The source workspace disables reqwest compression features. Preserve raw
	// unsolicited compressed responses and send no automatic Accept-Encoding.
	transport.DisableCompression = true
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	transport.Proxy = netguard.EnvironmentProxy(os.LookupEnv)
	return &http.Client{Transport: transport, Timeout: timeout, CheckRedirect: netguard.SourceRedirectPolicy}
}
func postJSON(ctx context.Context, c *http.Client, url string, value any, headers http.Header) (*http.Response, error) {
	b, e := jsonWire(value)
	if e != nil {
		return nil, e
	}
	r, e := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(b))
	if e != nil {
		return nil, e
	}
	r.Header = headers.Clone()
	if r.Header == nil {
		r.Header = make(http.Header)
	}
	r.Header.Set("Content-Type", "application/json")
	return c.Do(r)
}
func statusError(resp *http.Response) error {
	if resp.StatusCode < 400 || resp.StatusCode >= 600 {
		return nil
	}
	kind := "client"
	if resp.StatusCode >= 500 {
		kind = "server"
	}
	return fmt.Errorf("HTTP status %s error (%s) for url (%s)", kind, resp.Status, resp.Request.URL.String())
}
func responseBytes(resp *http.Response) ([]byte, error) {
	defer resp.Body.Close()
	return io.ReadAll(resp.Body)
}
