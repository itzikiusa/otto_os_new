package meta

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"otto/internal/core"
	"otto/internal/netguard"
	"strings"
	"time"
)

// ResolveWalkthrough permits one HEAD at the rebuilt GitHub origin. Returned
// HTTPS redirects are reported to the caller, never followed by this service.
func ResolveWalkthrough(ctx context.Context, raw string) (string, error) {
	return resolveWalkthroughUsing(ctx, raw, nil, netguard.CheckURL)
}
func resolveWalkthroughUsing(ctx context.Context, raw string, client *http.Client, check func(context.Context, string) error) (string, error) {
	parsed, e := netguard.ParseURL(strings.TrimSpace(raw))
	if e != nil || parsed.Scheme != "https" || parsed.Hostname() != "github.com" || parsed.Port() != "" {
		return "", core.Error{Kind: core.Invalid, Detail: "only github.com walkthrough assets can be resolved"}
	}
	safe := (&url.URL{Scheme: "https", Host: "github.com", Path: parsed.Path, RawPath: parsed.RawPath, RawQuery: parsed.RawQuery, ForceQuery: parsed.ForceQuery}).String()
	upstream := func(e error) (string, error) { return "", core.Error{Kind: core.Upstream, Detail: e.Error()} }
	if e = check(ctx, safe); e != nil {
		return upstream(e)
	}
	if client == nil {
		client = netguard.NewClient()
		defer client.CloseIdleConnections()
	}
	// Keep any borrowed test adapter immutable; the actual production transport
	// still resolves and vets each dial, so preflight cannot enable DNS rebinding.
	owned := *client
	owned.Timeout = 10 * time.Second
	owned.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	req, e := http.NewRequestWithContext(ctx, "HEAD", safe, nil)
	if e != nil {
		return upstream(e)
	}
	req.Header.Set("User-Agent", "otto-walkthroughs")
	resp, e := owned.Do(req)
	if e != nil {
		return upstream(e)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		values := resp.Header.Values("Location")
		location := ""
		valid := len(values) > 0
		if valid {
			location = values[0]
		}
		for i := 0; i < len(location); i++ {
			b := location[i]
			if b >= 127 || b < 32 && b != '\t' {
				valid = false
				break
			}
		}
		if !valid {
			return upstream(errors.New("redirect without Location"))
		}
		if !strings.HasPrefix(location, "https://") {
			return upstream(errors.New("redirect target is not https"))
		}
		return location, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		reason := http.StatusText(resp.StatusCode)
		if reason == "" {
			reason = "<unknown status code>"
		}
		return upstream(fmt.Errorf("%s: HTTP %d %s", safe, resp.StatusCode, reason))
	}
	return safe, nil
}
