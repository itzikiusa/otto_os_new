// Package hostguard implements the incoming Host-header rebinding boundary and
// source CORS policy. Incoming IP literals deliberately remain unrestricted;
// outbound SSRF classification belongs to netguard and is not applied here.
package hostguard

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"

	"otto/internal/netguard"
)

// SettingsReader returns decoded JSON values, preserving absent, non-string,
// and unreadable settings as distinct source behaviors.
type SettingsReader interface {
	GetSetting(context.Context, string) (any, bool, error)
}
type Options struct {
	// AllowWailsNativeOrigin is an explicit owned-desktop boot input. It does
	// not change the source/default HTTP origin policy or grant opaque origins.
	AllowWailsNativeOrigin bool
	LookupEnv              func(string) string
	LocalHostname          func(context.Context) (string, error)
	Now                    func() time.Time
	Settings               SettingsReader
	PeerIP                 func(*http.Request) (netip.Addr, bool)
}
type Guard struct {
	allowWailsNativeOrigin bool
	extra                  []string
	own                    []string
	settings               SettingsReader
	now                    func() time.Time
	peer                   func(*http.Request) (netip.Addr, bool)
	mu                     sync.Mutex
	cache                  *cachedSettings
}
type cachedSettings struct {
	at    time.Time
	share *string
	trust ClientIPTrust
}

// New snapshots configured hosts and warms the own-mDNS probe once, matching
// source HostGuardState construction. Tests supply probes rather than invoking
// installed macOS tools. Reuse the Guard across the application's routers.
func New(opts Options) *Guard {
	getenv := opts.LookupEnv
	if getenv == nil {
		getenv = os.Getenv
	}
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	peer := opts.PeerIP
	if peer == nil {
		peer = socketPeer
	}
	g := &Guard{allowWailsNativeOrigin: opts.AllowWailsNativeOrigin, extra: ParseHostList(getenv("OTTO_ALLOWED_HOSTS")), own: []string{"otto.local"}, settings: opts.Settings, now: now, peer: peer}
	probe := opts.LocalHostname
	if probe == nil && runtime.GOOS == "darwin" {
		probe = func(ctx context.Context) (string, error) {
			out, err := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "LocalHostName").Output()
			return string(out), err
		}
	}
	if probe != nil {
		if name, err := probe(context.Background()); err == nil {
			name = asciiLower(strings.TrimSpace(name))
			if name != "" {
				g.own = append(g.own, name+".local")
			}
		}
	}
	return g
}
func asciiLower(raw string) string {
	b := []byte(raw)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 'a' - 'A'
		}
	}
	return string(b)
}
func ParseHostList(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		part = asciiLower(strings.TrimRight(strings.TrimSpace(part), "."))
		if part != "" {
			out = append(out, part)
		}
	}
	return out
}
func HostOf(authority string) string {
	a := strings.TrimSpace(authority)
	host := a
	if strings.HasPrefix(a, "[") {
		if end := strings.IndexByte(a, ']'); end >= 0 {
			host = a[:end+1]
		}
	} else if i := strings.LastIndexByte(a, ':'); i >= 0 {
		digits := true
		for _, b := range []byte(a[i+1:]) {
			if b < '0' || b > '9' {
				digits = false
				break
			}
		}
		if digits {
			host = a[:i]
		}
	}
	return asciiLower(strings.TrimRight(host, "."))
}
func IsIPLiteral(host string) bool {
	if strings.HasPrefix(host, "[") && strings.HasSuffix(host, "]") {
		ip, err := netip.ParseAddr(host[1 : len(host)-1])
		return err == nil && ip.Is6() && ip.Zone() == ""
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4()
}
func IsLoopbackName(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || host == "[::1]" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Is4() && ip.IsLoopback()
}
func TailscaleNameAllowed(host string, extra []string) bool {
	if !strings.HasSuffix(host, ".ts.net") {
		return false
	}
	pinned := false
	for _, name := range extra {
		if strings.HasSuffix(name, ".ts.net") {
			pinned = true
			if name == host {
				return true
			}
		}
	}
	return !pinned
}
func HostAllowedIn(host string, extra, own []string) bool {
	if IsIPLiteral(host) || IsLoopbackName(host) || TailscaleNameAllowed(host, extra) {
		return true
	}
	for _, name := range own {
		if name == host {
			return true
		}
	}
	for _, name := range extra {
		if name == host {
			return true
		}
	}
	return false
}
func (g *Guard) HostAllowed(host string) bool { return HostAllowedIn(host, g.extra, g.own) }

type ClientIPTrust struct {
	mode   uint8
	header string
}

func validHeaderName(raw string) bool {
	if raw == "" {
		return false
	}
	for _, b := range []byte(raw) {
		if b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", rune(b)) {
			continue
		}
		return false
	}
	return true
}
func ParseClientIPTrust(raw *string) ClientIPTrust {
	if raw == nil {
		return ClientIPTrust{}
	}
	value := asciiLower(strings.TrimSpace(*raw))
	if value == "" || value == "none" || value == "off" || !validHeaderName(value) {
		return ClientIPTrust{mode: 1}
	}
	return ClientIPTrust{mode: 2, header: value}
}
func (t ClientIPTrust) HeaderFor(host string, share *string) string {
	switch t.mode {
	case 1:
		return ""
	case 2:
		return t.header
	default:
		if share != nil && *share == host && !strings.HasSuffix(host, ".ts.net") {
			return "cf-connecting-ip"
		}
		return ""
	}
}
func visibleHeader(raw string) bool {
	for _, b := range []byte(raw) {
		if !(b >= 32 && b < 127 || b == '\t') {
			return false
		}
	}
	return true
}
func requestHost(r *http.Request) (string, bool) {
	if r.Host != "" {
		return r.Host, true
	}
	if values, ok := r.Header["Host"]; ok && len(values) > 0 {
		return values[0], true
	}
	return "", false
}
func (g *Guard) guardSettings(ctx context.Context) (*string, ClientIPTrust) {
	now := g.now()
	g.mu.Lock()
	if g.cache != nil && now.Sub(g.cache.at) < 15*time.Second {
		host, trust := g.cache.share, g.cache.trust
		g.mu.Unlock()
		return host, trust
	}
	g.mu.Unlock()
	var share *string
	trust := ClientIPTrust{}
	if g.settings != nil {
		if value, present, err := g.settings.GetSetting(ctx, "share_base_url"); err == nil && present {
			if raw, ok := value.(string); ok {
				if parsed, err := netguard.ParseURL(strings.TrimSpace(raw)); err == nil && parsed.Hostname() != "" {
					host := parsed.Hostname()
					if strings.Contains(host, ":") {
						host = "[" + host + "]"
					}
					host = asciiLower(host)
					share = &host
				}
			}
		}
		value, present, err := g.settings.GetSetting(ctx, "trusted_client_ip_header")
		if err != nil {
			trust = ClientIPTrust{mode: 1}
		} else if present {
			raw, _ := value.(string)
			trust = ParseClientIPTrust(&raw)
		}
	}
	g.mu.Lock()
	g.cache = &cachedSettings{at: g.now(), share: share, trust: trust}
	g.mu.Unlock()
	return share, trust
}

const badHostMessage = "this daemon does not serve that Host name — set it as the Public link domain (share_base_url) or list it in OTTO_ALLOWED_HOSTS"

func misdirected(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusMisdirectedRequest)
	body, _ := json.Marshal(struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}{"bad_host", badHostMessage})
	w.Write(body)
}
func (g *Guard) StaticMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if raw, present := requestHost(r); present && (!visibleHeader(raw) || !g.HostAllowed(HostOf(raw))) {
			misdirected(w)
			return
		}
		next.ServeHTTP(w, r)
	})
}
func (g *Guard) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var host *string
		trusted := ""
		if raw, present := requestHost(r); present {
			if !visibleHeader(raw) {
				misdirected(w)
				return
			}
			name := HostOf(raw)
			static := g.HostAllowed(name)
			candidate := !IsLoopbackName(name) && !IsIPLiteral(name)
			var share *string
			trust := ClientIPTrust{mode: 1}
			if !static || candidate {
				share, trust = g.guardSettings(r.Context())
			}
			if !static && (share == nil || *share != name) {
				misdirected(w)
				return
			}
			if candidate {
				trusted = trust.HeaderFor(name, share)
			}
			host = &name
		}
		if peer, ok := g.peer(r); ok {
			forwarded := ""
			if trusted != "" {
				forwarded = r.Header.Get(trusted)
				if !visibleHeader(forwarded) {
					forwarded = ""
				}
			}
			ip := ResolveClientIP(peer, trusted != "", forwarded)
			local := rustLoopback(peer) && (host == nil || IsLoopbackName(*host))
			r = r.WithContext(context.WithValue(r.Context(), clientIPKey{}, ClientIP{IP: ip, Local: local}))
		}
		next.ServeHTTP(w, r)
	})
}
func rustLoopback(ip netip.Addr) bool { return !ip.Is4In6() && ip.IsLoopback() }
func socketPeer(r *http.Request) (netip.Addr, bool) {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return netip.Addr{}, false
	}
	ip, err := netip.ParseAddr(host)
	// Rust SocketAddr::ip returns only the address, excluding IPv6 scope IDs.
	if err == nil && ip.Is6() {
		ip = ip.WithZone("")
	}
	return ip, err == nil
}
func ResolveClientIP(peer netip.Addr, viaTrustedTunnel bool, forwarded string) netip.Addr {
	if rustLoopback(peer) && viaTrustedTunnel {
		if i := strings.LastIndexByte(forwarded, ','); i >= 0 {
			forwarded = forwarded[i+1:]
		}
		if ip, err := netip.ParseAddr(strings.TrimSpace(forwarded)); err == nil && ip.Zone() == "" {
			return ip
		}
	}
	return peer
}

type ClientIP struct {
	IP    netip.Addr
	Local bool
}
type clientIPKey struct{}

func ClientIPFromContext(ctx context.Context) (ClientIP, bool) {
	ip, ok := ctx.Value(clientIPKey{}).(ClientIP)
	return ip, ok
}
