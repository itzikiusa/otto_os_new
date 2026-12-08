package netguard

import (
	"net/http"
	"net/netip"
	"net/url"
	"strings"
)

// EnvironmentProxy snapshots the source reqwest/hyper-util environment policy.
// lookup is normally os.LookupEnv; injection keeps tests isolated from global
// environment and Go's cached http.ProxyFromEnvironment selection. An existing
// uppercase variable (even empty) takes precedence over lowercase. The source
// build disables platform system-proxy discovery, but supports ALL_PROXY.
func EnvironmentProxy(lookup func(string) (string, bool)) func(*http.Request) (*url.URL, error) {
	first := func(names ...string) string {
		for _, name := range names {
			if val, ok := lookup(name); ok {
				return val
			}
		}
		return ""
	}
	if _, cgi := lookup("REQUEST_METHOD"); cgi {
		return func(*http.Request) (*url.URL, error) { return nil, nil }
	}
	all := parseEnvironmentProxy(first("ALL_PROXY", "all_proxy"))
	hp := parseEnvironmentProxy(first("HTTP_PROXY", "http_proxy"))
	if hp == nil {
		hp = all
	}
	sp := parseEnvironmentProxy(first("HTTPS_PROXY", "https_proxy"))
	if sp == nil {
		sp = all
	}
	no := strings.Split(first("NO_PROXY", "no_proxy"), ",")
	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		host := req.URL.Hostname()
		ip, ipErr := netip.ParseAddr(host)
		for _, entry := range no {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			if prefix, err := netip.ParsePrefix(entry); err == nil {
				if ipErr == nil && prefix.Contains(ip) {
					return nil, nil
				}
				continue
			}
			if addr, err := netip.ParseAddr(entry); err == nil {
				if ipErr == nil && addr == ip {
					return nil, nil
				}
				continue
			}
			// Source wildcard matches hostnames only; literal IPs use IP/CIDR rules.
			if ipErr != nil {
				domain := strings.TrimPrefix(entry, ".")
				if entry == "*" || strings.EqualFold(host, domain) || strings.HasSuffix(strings.ToLower(host), "."+strings.ToLower(domain)) {
					return nil, nil
				}
			}
		}
		var selected *url.URL
		switch req.URL.Scheme {
		case "http":
			selected = hp
		case "https":
			selected = sp
		}
		if selected == nil {
			return nil, nil
		}
		clone := *selected
		return &clone, nil
	}
}
func parseEnvironmentProxy(raw string) *url.URL {
	if raw == "" {
		return nil
	}
	if !strings.Contains(raw, "://") {
		raw = "http://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return nil
	}
	switch u.Scheme {
	case "http", "https", "socks4", "socks4a", "socks5", "socks5h":
	default:
		return nil
	}
	u.Path = ""
	u.RawPath = ""
	u.RawQuery = ""
	u.ForceQuery = false
	u.Fragment = ""
	return u
}
