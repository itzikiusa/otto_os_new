package gitservice

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/serdejson"
	"strconv"
	"strings"
	"time"
)

type ProviderHTTPOptions struct {
	Client              *http.Client
	Cache               *ProviderPageCache
	SameOriginRedirects bool
	Sleep               func(context.Context, time.Duration) error
}
type ProviderHTTP struct {
	provider string
	client   *http.Client
	cache    *ProviderPageCache
	sleep    func(context.Context, time.Duration) error
}

func NewProviderHTTP(provider string, options ProviderHTTPOptions) *ProviderHTTP {
	client := http.Client{Timeout: 20 * time.Second}
	if options.Client != nil {
		client = *options.Client
		if client.Timeout == 0 {
			client.Timeout = 20 * time.Second
		}
	}
	previous := client.CheckRedirect
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("too many redirects")
		}
		if len(via) == 0 {
			return http.ErrUseLastResponse
		}
		same := ProviderSameOrigin(via[0].URL, req.URL.String())
		if options.SameOriginRedirects && !same {
			return http.ErrUseLastResponse
		}
		if !same {
			req.Header.Del("Authorization")
			req.Header.Del("Cookie")
			req.Header.Del("Proxy-Authorization")
		}
		if previous != nil {
			return previous(req, via)
		}
		return nil
	}
	memo := options.Cache
	if memo == nil {
		memo = defaultProviderPages
	}
	sleep := options.Sleep
	if sleep == nil {
		sleep = func(ctx context.Context, d time.Duration) error {
			timer := time.NewTimer(d)
			defer timer.Stop()
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-timer.C:
				return nil
			}
		}
	}
	return &ProviderHTTP{provider, &client, memo, sleep}
}
func ProviderSameOrigin(origin *url.URL, next string) bool {
	if origin == nil {
		return false
	}
	parsed, err := url.Parse(next)
	if err != nil || !parsed.IsAbs() {
		return false
	}
	a, err := HTTPOrigin(origin.String())
	if err != nil {
		return false
	}
	b, err := HTTPOrigin(parsed.String())
	return err == nil && a == b
}
func providerRead(method string) bool { return method == http.MethodGet || method == http.MethodHead }
func (p *ProviderHTTP) transportError(err error) error {
	return core.Error{Kind: core.Upstream, Detail: p.provider + ": " + err.Error()}
}
func providerConnectFailure(err error) bool {
	var network *net.OpError
	return errors.As(err, &network) && network.Op == "dial"
}
func (p *ProviderHTTP) send(req *http.Request, allow304 bool) (response *http.Response, resultErr error) {
	write := !providerRead(req.Method)
	if write {
		defer func() {
			if resultErr != nil {
				p.cache.Invalidate(req.URL.String())
			}
		}()
	}
	current := req.Clone(req.Context())
	if current.Header.Get("User-Agent") == "" {
		current.Header.Set("User-Agent", "otto-ade/0.1")
	}
	retry := req.Body == nil || req.Body == http.NoBody || req.GetBody != nil
	do := func(next *http.Request) (*http.Response, error) {
		response, err := p.client.Do(next)
		if err != nil {
			return nil, err
		}
		return response, nil
	}
	cloneRetry := func() (*http.Request, error) {
		copy := current.Clone(current.Context())
		if req.GetBody != nil {
			body, err := req.GetBody()
			if err != nil {
				return nil, err
			}
			copy.Body = body
		}
		return copy, nil
	}
	resp, err := do(current)
	if err != nil {
		if providerConnectFailure(err) && retry {
			retry = false
			if err = p.sleep(req.Context(), 700*time.Millisecond); err != nil {
				return nil, p.transportError(err)
			}
			next, e := cloneRetry()
			if e != nil {
				return nil, p.transportError(e)
			}
			resp, err = do(next)
		}
		if err != nil {
			return nil, p.transportError(err)
		}
	}
	wait, limited := ProviderRateLimitWait(resp.StatusCode, resp.Header, time.Now())
	delay := time.Duration(0)
	again := false
	if limited {
		if wait > 30 {
			resp.Body.Close()
			return nil, p.rateLimited(wait)
		}
		delay = time.Duration(wait) * time.Second
		again = retry
	} else if resp.StatusCode >= 500 && resp.StatusCode <= 599 && providerRead(req.Method) {
		delay = 700 * time.Millisecond
		again = retry
	}
	if again {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
		resp.Body.Close()
		if err = p.sleep(req.Context(), delay); err != nil {
			return nil, p.transportError(err)
		}
		next, e := cloneRetry()
		if e != nil {
			return nil, p.transportError(e)
		}
		resp, err = do(next)
		if err != nil {
			return nil, p.transportError(err)
		}
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 || allow304 && resp.StatusCode == 304 {
		if write {
			target := req.URL.String()
			if resp.Request != nil {
				target = resp.Request.URL.String()
			}
			p.cache.Invalidate(target)
		}
		return resp, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return nil, p.StatusError(resp.StatusCode, resp.Header, lossyUTF8(body))
}
func (p *ProviderHTTP) Send(req *http.Request) (*http.Response, error) { return p.send(req, false) }
func (p *ProviderHTTP) SendRaw(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	if copy.Header.Get("User-Agent") == "" {
		copy.Header.Set("User-Agent", "otto-ade/0.1")
	}
	resp, err := p.client.Do(copy)
	if err != nil {
		return nil, p.transportError(err)
	}
	if !providerRead(req.Method) && resp.StatusCode >= 200 && resp.StatusCode < 300 {
		target := req.URL.String()
		if resp.Request != nil {
			target = resp.Request.URL.String()
		}
		p.cache.Invalidate(target)
	}
	return resp, nil
}
func (p *ProviderHTTP) IntoResult(resp *http.Response) (*http.Response, error) {
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, nil
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)
	return nil, p.StatusError(resp.StatusCode, resp.Header, lossyUTF8(body))
}
func (p *ProviderHTTP) Text(req *http.Request) (string, error) {
	resp, err := p.Send(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return "", core.Error{Kind: core.Upstream, Detail: p.provider + ": body read: " + err.Error()}
	}
	return lossyUTF8(body), nil
}
func (p *ProviderHTTP) JSON(req *http.Request) (json.RawMessage, error) {
	resp, err := p.Send(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": bad json: " + err.Error()}
	}
	if _, err := serdejson.ParseValue(body); err != nil {
		return nil, core.Error{Kind: core.Upstream, Detail: p.provider + ": bad json: " + err.Error()}
	}
	return json.RawMessage(body), nil
}
func (p *ProviderHTTP) OK(req *http.Request) error {
	resp, err := p.Send(req)
	if resp != nil {
		resp.Body.Close()
	}
	return err
}
func ProviderRateLimitWait(status int, headers http.Header, now time.Time) (uint64, bool) {
	retryValues := headers.Values("Retry-After")
	retry := ""
	if len(retryValues) > 0 {
		retry = strings.TrimSpace(retryValues[0])
	}
	limited := status == 429 || status == 403 && (strings.TrimSpace(headers.Get("X-Ratelimit-Remaining")) == "0" || len(retryValues) > 0)
	if !limited {
		return 0, false
	}
	if len(retryValues) > 0 {
		if seconds, err := strconv.ParseUint(strings.TrimPrefix(retry, "+"), 10, 64); err == nil {
			return seconds, true
		}
		if at, err := http.ParseTime(retry); err == nil {
			if at.Unix() <= now.Unix() {
				return 0, true
			}
			return uint64(at.Unix() - now.Unix()), true
		}
	}
	if reset, err := strconv.ParseInt(strings.TrimSpace(headers.Get("X-Ratelimit-Reset")), 10, 64); err == nil {
		if reset <= now.Unix() {
			return 0, true
		}
		return uint64(reset - now.Unix()), true
	}
	return 1, true
}
func (p *ProviderHTTP) rateLimited(wait uint64) error {
	return core.Error{Kind: core.Upstream, Detail: fmt.Sprintf("%s rate limited — retry in %ds", p.provider, wait)}
}
func (p *ProviderHTTP) StatusError(status int, headers http.Header, body string) error {
	if wait, limited := ProviderRateLimitWait(status, headers, time.Now()); limited {
		return p.rateLimited(wait)
	}
	message := fmt.Sprintf("%s %d: %s", p.provider, status, providerMessage(body))
	kind := core.Upstream
	switch status {
	case 401, 403:
		kind = core.Forbidden
		message += " — the " + p.provider + " credential was rejected; check the git account's token/scopes"
	case 404:
		kind = core.NotFound
	case 405, 409, 422:
		kind = core.Conflict
	}
	return core.Error{Kind: kind, Detail: message}
}
func providerMessage(body string) string {
	var object map[string]json.RawMessage
	_, parseErr := serdejson.ParseValue([]byte(body))
	if parseErr == nil && json.Unmarshal([]byte(body), &object) == nil {
		if value, ok := object["message"]; ok {
			return providerValueMessage(value)
		}
		if value, ok := object["error"]; ok {
			var nested map[string]json.RawMessage
			if json.Unmarshal(value, &nested) == nil {
				if value, ok := nested["message"]; ok {
					return providerValueMessage(value)
				}
			}
			return providerValueMessage(value)
		}
		if value, ok := object["errors"]; ok {
			var errors []map[string]json.RawMessage
			if json.Unmarshal(value, &errors) == nil && len(errors) > 0 {
				if value, ok := errors[0]["message"]; ok {
					return providerValueMessage(value)
				}
			}
		}
	}
	body = strings.TrimSpace(body)
	if body == "" {
		return "no error body"
	}
	return limitProviderText(body, 200)
}
func providerValueMessage(raw json.RawMessage) string {
	var value string
	if len(raw) > 0 && raw[0] == '"' && json.Unmarshal(raw, &value) == nil {
		return value
	}
	var data any
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.UseNumber()
	if decoder.Decode(&data) == nil {
		data = normalizeProviderJSON(data)
		encoded, _ := json.Marshal(data)
		return limitProviderText(string(encoded), 200)
	}
	return limitProviderText(string(raw), 200)
}
func limitProviderText(text string, max int) string {
	runes := []rune(text)
	if len(runes) > max {
		return string(runes[:max])
	}
	return text
}
func ProviderNextLink(headers http.Header) *string {
	for _, part := range strings.Split(headers.Get("Link"), ",") {
		part = strings.TrimSpace(part)
		if strings.Contains(part, `rel="next"`) {
			value := strings.Trim(strings.TrimSpace(strings.SplitN(part, ";", 2)[0]), "<>")
			return &value
		}
	}
	return nil
}
func providerNextPageURL(raw string, headers http.Header) *string {
	page := strings.TrimSpace(headers.Get("X-Next-Page"))
	if page == "" {
		return nil
	}
	for _, c := range []byte(page) {
		if c < '0' || c > '9' {
			return nil
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	query := u.Query()
	query.Del("page")
	query.Add("page", page)
	u.RawQuery = query.Encode()
	value := u.String()
	return &value
}

func normalizeProviderJSON(value any) any {
	switch typed := value.(type) {
	case json.Number:
		if number, err := serdejson.NormalizeNumber(string(typed)); err == nil {
			return number
		}
	case map[string]any:
		for key, value := range typed {
			typed[key] = normalizeProviderJSON(value)
		}
	case []any:
		for i, value := range typed {
			typed[i] = normalizeProviderJSON(value)
		}
	}
	return value
}
