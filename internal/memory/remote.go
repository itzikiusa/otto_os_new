package memory

import (
	"bytes"
	"context"
	"errors"
	whatwg "github.com/nlnwa/whatwg-url/url"
	"io"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/rustutf8"
	"strconv"
	"strings"
	"sync"
)

// RemoteClient owns requests to the shared memory host. Caller identity is the
// bearer token; a local viewer/by field is never an impersonation credential.
type RemoteClient struct {
	base, token string
	http        *http.Client
	cancel      context.CancelFunc
	lifetime    context.Context
	mu          sync.Mutex
	closed      bool
	jobs        sync.WaitGroup
}

func NewRemoteClient(base, token string) *RemoteClient {
	ctx, cancel := context.WithCancel(context.Background())
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DisableCompression = true
	client := &http.Client{Transport: transport, CheckRedirect: func(r *http.Request, via []*http.Request) error {
		if len(via) > 10 {
			return errors.New("too many redirects")
		}
		// reqwest resolves redirect targets with url::Url before authority
		// comparison; normalize the actual next URL, not fixture strings.
		canonical, err := whatwg.Parse(r.URL.String())
		if err != nil {
			return errors.New("invalid redirect URL")
		}
		normalized, err := url.Parse(canonical.Href(false))
		if err != nil {
			return errors.New("invalid redirect URL")
		}
		r.URL = normalized
		old := via[len(via)-1].URL
		if via[len(via)-1].Header.Get("Authorization") == "" || old.Scheme != r.URL.Scheme || old.Hostname() != r.URL.Hostname() || remoteEffectivePort(old) != remoteEffectivePort(r.URL) {
			r.Header.Del("Authorization")
		}
		return nil
	}}
	return &RemoteClient{base: strings.TrimRight(base, "/"), token: token, http: client, lifetime: ctx, cancel: cancel}
}
func (c *RemoteClient) Close() error {
	c.mu.Lock()
	c.closed = true
	c.cancel()
	c.mu.Unlock()
	c.jobs.Wait()
	c.http.CloseIdleConnections()
	return nil
}
func (c *RemoteClient) url(ws, suffix string) string {
	return c.base + "/api/v1/workspaces/" + ws + "/" + suffix
}
func (c *RemoteClient) request(ctx context.Context, method, endpoint string, body any, out any, deleteOnly bool) error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return remoteUpstream("remote memory: client closed")
	}
	c.jobs.Add(1)
	c.mu.Unlock()
	defer c.jobs.Done()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(c.lifetime, cancel)
	defer stop()
	var reader io.Reader
	if body != nil {
		data, e := MarshalWire(body)
		if e != nil {
			return remoteUpstream("remote memory: builder error")
		}
		reader = bytes.NewReader(data)
	}
	parsedEndpoint, err := whatwg.Parse(endpoint)
	if err != nil {
		return remoteUpstream("remote memory: builder error")
	}
	req, err := http.NewRequestWithContext(ctx, method, parsedEndpoint.Href(false), reader)
	if err != nil {
		return remoteUpstream("remote memory: " + err.Error())
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "*/*")
	req.Header.Set("User-Agent", "")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return remoteUpstream("remote memory: " + err.Error())
	}
	defer resp.Body.Close()
	if deleteOnly {
		if resp.StatusCode >= 200 && resp.StatusCode < 300 {
			return nil
		}
		return remoteUpstream("remote memory delete " + remoteStatusDisplay(resp.StatusCode))
	}
	data, readErr := io.ReadAll(resp.Body)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if readErr != nil {
			data = nil
		}
		return remoteUpstream("remote memory " + remoteStatusDisplay(resp.StatusCode) + ": " + rustutf8.Lossy(data))
	}
	if readErr != nil {
		return remoteUpstream("remote memory decode: error decoding response body")
	}
	if err = decodeRemote(data, out); err != nil {
		return remoteUpstream("remote memory decode: error decoding response body")
	}
	return nil
}
func (c *RemoteClient) Save(ctx context.Context, ws string, items []NewMemory) ([]Memory, error) {
	out := make([]Memory, 0, len(items))
	for _, it := range items {
		normalizeRemoteNew(&it)
		var m Memory
		if e := c.request(ctx, "POST", c.url(ws, "memories"), it, &m, false); e != nil {
			return nil, e
		}
		out = append(out, m)
	}
	return out, nil
}
func (c *RemoteClient) Get(ctx context.Context, ws, id string) (m Memory, e error) {
	e = c.request(ctx, "GET", c.url(ws, "memories/"+id), nil, &m, false)
	return
}
func (c *RemoteClient) List(ctx context.Context, ws string, f ListFilter) (out []Memory, e error) {
	q := []string{}
	add := func(k string, v *string) {
		if v != nil {
			q = append(q, k+"="+url.QueryEscape(*v))
		}
	}
	add("collection", f.Collection)
	add("kind", f.Kind)
	add("story_id", f.StoryID)
	if f.Limit > 0 {
		q = append(q, "limit="+strconv.FormatInt(f.Limit, 10))
	}
	parsed, parseErr := whatwg.Parse(c.url(ws, "memories"))
	if parseErr != nil {
		return nil, remoteUpstream("remote memory: builder error")
	}
	endpoint, parseErr := url.Parse(parsed.Href(false))
	if parseErr != nil {
		return nil, remoteUpstream("remote memory: builder error")
	}
	if len(q) > 0 {
		if endpoint.RawQuery != "" {
			endpoint.RawQuery += "&"
		}
		endpoint.RawQuery += strings.Join(q, "&")
	}
	u := endpoint.String()
	e = c.request(ctx, "GET", u, nil, &out, false)
	return
}
func (c *RemoteClient) Update(ctx context.Context, ws, id string, p MemoryPatch) (m Memory, e error) {
	p.Confidence = finitePointer(p.Confidence)
	p.Salience = finitePointer(p.Salience)
	e = c.request(ctx, "PATCH", c.url(ws, "memories/"+id), p, &m, false)
	return
}
func (c *RemoteClient) Forget(ctx context.Context, ws, id string) error {
	return c.request(ctx, "DELETE", c.url(ws, "memories/"+id), nil, nil, true)
}
func (c *RemoteClient) Search(ctx context.Context, ws string, q MemoryQuery) (out []MemoryHit, e error) {
	if q.Mode == "" {
		q.Mode = Hybrid
	}
	if q.Kinds == nil {
		q.Kinds = []string{}
	}
	if q.Tags == nil {
		q.Tags = []string{}
	}
	if q.Entities == nil {
		q.Entities = []string{}
	}
	q.RecencyHalfLifeDays = finitePointer(q.RecencyHalfLifeDays)
	e = c.request(ctx, "POST", c.url(ws, "memory/search"), q, &out, false)
	return
}
func (c *RemoteClient) RecallBrief(ctx context.Context, ws, story string, o RecallOpts) (out RecallBrief, e error) {
	body := struct {
		Story  string  `json:"story_id"`
		Focus  *string `json:"focus"`
		Budget uint64  `json:"token_budget"`
	}{story, o.Focus, o.TokenBudget}
	e = c.request(ctx, "POST", c.url(ws, "memory/recall"), body, &out, false)
	return
}
func (c *RemoteClient) Links(ctx context.Context, ws, id string) (out []MemoryLink, e error) {
	e = c.request(ctx, "GET", c.url(ws, "memories/"+id+"/links"), nil, &out, false)
	return
}

func remoteUpstream(message string) error { return core.Error{Kind: core.Upstream, Detail: message} }

func remoteEffectivePort(u *url.URL) string {
	if p := u.Port(); p != "" {
		return p
	}
	switch u.Scheme {
	case "http":
		return "80"
	case "https":
		return "443"
	}
	return ""
}

// http::StatusCode Display uses canonical reasons, ignoring the peer's phrase.
func remoteStatusDisplay(code int) string {
	reason := http.StatusText(code)
	switch code {
	case 413:
		reason = "Payload Too Large"
	case 414:
		reason = "URI Too Long"
	case 416:
		reason = "Range Not Satisfiable"
	}
	if reason == "" {
		reason = "<unknown status code>"
	}
	return strconv.Itoa(code) + " " + reason
}
