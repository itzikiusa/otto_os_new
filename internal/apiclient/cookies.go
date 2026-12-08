package apiclient

import (
	"context"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/idna"
	"otto/internal/netguard"
)

// CookieView mirrors source iter_any: expired generations remain visible until
// the caller clears its own workspace jar. Values never cross a caller scope.
type CookieView struct {
	Domain string `json:"domain"`
	Name   string `json:"name"`
	Path   string `json:"path"`
	Value  string `json:"value"`
}
type inspectableCookieJar struct {
	mu      sync.Mutex
	jar     *cookiejar.Jar
	entries map[string]CookieView
}

func newInspectableCookieJar() (*inspectableCookieJar, error) {
	j, e := cookiejar.New(nil)
	if e != nil {
		return nil, e
	}
	return &inspectableCookieJar{jar: j, entries: map[string]CookieView{}}, nil
}

// cookie_store uses URL/IDNA canonical hosts and the encoded URL path, not
// net/url's decoded Path. Keep raw cookie attributes separately for listing.
var sourceCookieIDNA = idna.New(idna.MapForLookup(), idna.Transitional(false), idna.StrictDomainName(false), idna.VerifyDNSLength(false), idna.ValidateLabels(true), idna.CheckHyphens(false))

func sourceCookieURL(u *url.URL) *url.URL {
	if u == nil {
		return nil
	}
	v, e := netguard.ParseURL(u.String())
	if e != nil {
		return nil
	}
	v.Path = v.EscapedPath()
	v.RawPath = ""
	return v
}
func sourceTransportCookie(c *http.Cookie) (*http.Cookie, bool) {
	if c == nil {
		return nil, false
	}
	v := *c
	if c.Domain != "" {
		d, e := sourceCookieIDNA.ToASCII(strings.TrimSpace(strings.TrimPrefix(c.Domain, ".")))
		if e != nil {
			return nil, false
		}
		v.Domain = d
	}
	return &v, true
}
func cookieStoragePath(u *url.URL, c *http.Cookie) string {
	if strings.HasPrefix(c.Path, "/") {
		return c.Path
	}
	p := u.Path
	if !strings.HasPrefix(p, "/") {
		return "/"
	}
	i := strings.LastIndex(p, "/")
	if i == 0 {
		return "/"
	}
	return p[:i]
}
func cookieStorageIdentity(u *url.URL, c *http.Cookie) (string, bool) {
	// Ask the SAME standard jar implementation that sends requests to validate
	// domain/scheme/name rules. A nonexpired probe also validates deletion updates.
	probe, _ := cookiejar.New(nil)
	copy := *c
	copy.MaxAge = 0
	copy.Expires = time.Time{}
	probe.SetCookies(u, []*http.Cookie{&copy})
	target := *u
	target.Scheme = "https"
	target.Path = cookieStoragePath(u, c)
	if len(probe.Cookies(&target)) == 0 {
		return "", false
	}
	domain := strings.TrimPrefix(strings.ToLower(c.Domain), ".")
	if domain == "" {
		domain = strings.ToLower(u.Hostname())
	}
	return domain + "\x00" + cookieStoragePath(u, c) + "\x00" + c.Name, true
}
func (j *inspectableCookieJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	u = sourceCookieURL(u)
	if u == nil {
		return
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	for _, raw := range cookies {
		c, ok := sourceTransportCookie(raw)
		if !ok {
			continue
		}
		key, ok := cookieStorageIdentity(u, c)
		if !ok {
			continue
		}
		j.jar.SetCookies(u, []*http.Cookie{c})
		expired := c.MaxAge < 0 || c.MaxAge == 0 && !c.Expires.IsZero() && !c.Expires.After(time.Now())
		if expired {
			continue
		}
		j.entries[key] = sourceCookieView(raw)
	}
}
func (j *inspectableCookieJar) Cookies(u *url.URL) []*http.Cookie {
	u = sourceCookieURL(u)
	if u == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.jar.Cookies(u)
}
func (j *inspectableCookieJar) snapshot() []CookieView {
	j.mu.Lock()
	defer j.mu.Unlock()
	keys := make([]string, 0, len(j.entries))
	for k := range j.entries {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	rows := make([]CookieView, 0, len(keys))
	for _, k := range keys {
		rows = append(rows, j.entries[k])
	}
	return rows
}
func (j *inspectableCookieJar) clear() {
	j.mu.Lock()
	defer j.mu.Unlock()
	j.jar, _ = cookiejar.New(nil)
	clear(j.entries)
}

// cookieJarLocked preserves source map-only eviction: a cached client still
// holds its jar even if idle. Listing does not itself prune client pools.
func (e *Executor) cookieJarLocked(scope string, now time.Time, touch bool) (cachedJar, error) {
	held := map[string]bool{}
	for _, cache := range []map[string]cachedHTTP{e.clients, e.settingsClients} {
		for _, v := range cache {
			held[v.scope] = true
		}
	}
	for key, v := range e.jars {
		if now.Sub(v.used) >= 12*time.Hour && v.active == 0 && !held[key] {
			delete(e.jars, key)
		}
	}
	v, ok := e.jars[scope]
	if !ok {
		j, err := newInspectableCookieJar()
		if err != nil {
			return cachedJar{}, err
		}
		v = cachedJar{jar: j, used: now}
	}
	if touch {
		v.used = now
	}
	e.jars[scope] = v
	return v, nil
}
func (e *Executor) ListCookies(parent context.Context, wid, user string) ([]CookieView, error) {
	ctx, finish, err := e.operation(parent)
	if err != nil {
		return nil, err
	}
	defer finish()
	if err = ctx.Err(); err != nil {
		return nil, err
	}
	e.mu.Lock()
	jar, err := e.cookieJarLocked(wid+"\x1f"+user, time.Now(), true)
	e.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return jar.jar.snapshot(), nil
}
func (e *Executor) ClearCookies(parent context.Context, wid, user string) error {
	ctx, finish, err := e.operation(parent)
	if err != nil {
		return err
	}
	defer finish()
	if err = ctx.Err(); err != nil {
		return err
	}
	e.mu.Lock()
	jar, err := e.cookieJarLocked(wid+"\x1f"+user, time.Now(), true)
	e.mu.Unlock()
	if err != nil {
		return err
	}
	jar.jar.clear()
	return nil
}

// net/http unquotes cookie values and represents both absent Path and Path= as
// an empty Path. The source cookie parser retains the raw quoted value and the
// distinction between None and Some(""). Read only list metadata from Raw;
// standard jar validation, effective path matching and Quoted wire handling
// continue to use the parsed cookie used by the actual transport.
func sourceCookieView(raw *http.Cookie) CookieView {
	path := raw.Path
	if path == "" {
		path = "/"
	}
	value := raw.Value
	if raw.Quoted {
		value = "\"" + value + "\""
	}
	if raw.Raw != "" {
		fields := strings.Split(raw.Raw, ";")
		if _, v, ok := strings.Cut(fields[0], "="); ok {
			value = strings.TrimSpace(v)
		}
		for _, field := range fields[1:] {
			key, v, ok := strings.Cut(field, "=")
			if ok && strings.EqualFold(strings.TrimSpace(key), "path") {
				path = strings.TrimSpace(v)
			}
		}
	}
	return CookieView{Domain: strings.TrimPrefix(raw.Domain, "."), Name: raw.Name, Path: path, Value: value}
}
