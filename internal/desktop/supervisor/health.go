package supervisor

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"otto/internal/serdejson"
)

// HealthClient reuses one owned transport for source health/meta probes. No
// authenticated request or daemon ownership is inferred from these responses.
type HealthClient struct {
	origin    string
	client    *http.Client
	transport *http.Transport
}

func NewHealthClient(origin string) (*HealthClient, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, errors.New("supervisor requires an explicit loopback HTTP origin")
	}
	ip := net.ParseIP(u.Hostname())
	port, e := strconv.ParseUint(u.Port(), 10, 16)
	if ip == nil || !ip.IsLoopback() || e != nil || port == 0 {
		return nil, errors.New("supervisor requires a bound loopback IP port")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	return &HealthClient{origin: origin, transport: transport, client: &http.Client{Transport: transport, Timeout: 2 * time.Second}}, nil
}
func (c *HealthClient) Health(ctx context.Context) bool {
	r, err := http.NewRequestWithContext(ctx, "GET", c.origin+"/api/v1/health", nil)
	if err != nil {
		return false
	}
	response, err := c.client.Do(r)
	if err != nil {
		return false
	}
	defer response.Body.Close()
	return response.StatusCode >= 200 && response.StatusCode < 300
}
func (c *HealthClient) Version(ctx context.Context) *string {
	r, err := http.NewRequestWithContext(ctx, "GET", c.origin+"/api/v1/meta", nil)
	if err != nil {
		return nil
	}
	response, err := c.client.Do(r)
	if err != nil {
		return nil
	}
	defer response.Body.Close()
	// reqwest Response.json does not add error_for_status, so neither does this.
	raw, err := io.ReadAll(response.Body)
	if err != nil {
		return nil
	}
	normalized, err := serdejson.ParseValue(raw)
	if err != nil {
		return nil
	}
	var value map[string]json.RawMessage
	if json.Unmarshal(normalized, &value) != nil {
		return nil
	}
	var version string
	if len(value["version"]) == 0 || string(value["version"]) == "null" || json.Unmarshal(value["version"], &version) != nil {
		return nil
	}
	return &version
}
func (c *HealthClient) CloseIdleConnections() {
	if c != nil {
		c.transport.CloseIdleConnections()
	}
}
