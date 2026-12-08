package aws

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"otto/internal/chronotime"
)

const RefreshSkew = 5 * time.Minute
const NoExpiryTTL = 15 * time.Minute
const FailureBackoff = 10 * time.Minute

type credentialEntry struct {
	profile string
	creds   StaticCreds
	expires *chronotime.Time
	fetched time.Time
}
type CredentialCache struct {
	mu     sync.Mutex
	ok     map[string]credentialEntry
	failed map[string]time.Time
	now    func() chronotime.Time
	clock  func() time.Time
}

func NewCredentialCache(now func() chronotime.Time, clock func() time.Time) *CredentialCache {
	if now == nil {
		now = chronotime.Now
	}
	if clock == nil {
		clock = time.Now
	}
	return &CredentialCache{ok: map[string]credentialEntry{}, failed: map[string]time.Time{}, now: now, clock: clock}
}

var defaultCredentials = NewCredentialCache(nil, nil)

func cloneCreds(c StaticCreds) StaticCreds {
	if c.SessionToken != nil {
		value := *c.SessionToken
		c.SessionToken = &value
	}
	return c
}
func (c *CredentialCache) Get(id, profile string) *StaticCreds {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.ok[id]
	if !ok || e.profile != profile {
		return nil
	}
	fresh := false
	if e.expires != nil {
		early, err := e.expires.CheckedAdd(chronotime.DeltaFromDuration(-RefreshSkew))
		fresh = err == nil && early.After(c.now())
	} else {
		fresh = c.clock().Sub(e.fetched) < NoExpiryTTL
	}
	if !fresh {
		return nil
	}
	v := cloneCreds(e.creds)
	return &v
}
func (c *CredentialCache) Put(id, profile string, creds StaticCreds, expires *chronotime.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.failed, id)
	if expires != nil {
		v := *expires
		expires = &v
	}
	c.ok[id] = credentialEntry{profile: profile, creds: cloneCreds(creds), expires: expires, fetched: c.clock()}
}
func (c *CredentialCache) Evict(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.ok, id)
	delete(c.failed, id)
}
func (c *CredentialCache) MarkFailed(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.failed[id] = c.clock()
}
func (c *CredentialCache) RecentlyFailed(id string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.failed[id]
	return ok && c.clock().Sub(v) < FailureBackoff
}
func (c *CredentialCache) ExpiresAt(id string) *chronotime.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	if e, ok := c.ok[id]; ok && e.expires != nil {
		v := *e.expires
		return &v
	}
	return nil
}
func ParseExported(v any) (*StaticCreds, *chronotime.Time) {
	access, ok := text(v, "AccessKeyId")
	if !ok || access == "" {
		return nil, nil
	}
	secret, ok := text(v, "SecretAccessKey")
	if !ok || secret == "" {
		return nil, nil
	}
	c := &StaticCreds{AccessKeyID: access, SecretAccessKey: secret}
	if token, ok := text(v, "SessionToken"); ok && token != "" {
		c.SessionToken = &token
	}
	var expiry *chronotime.Time
	if s, ok := text(v, "Expiration"); ok && s != "" {
		if t, e := chronotime.ParseRFC3339(s); e == nil {
			expiry = &t
		}
	}
	return c, expiry
}

type SSOToken struct {
	StartURL    string
	ExpiresAt   chronotime.Time
	Refreshable bool
}

func ParseSSOToken(v any) *SSOToken {
	start, ok := text(v, "startUrl")
	if !ok {
		return nil
	}
	if _, ok := text(v, "accessToken"); !ok {
		return nil
	}
	exp, ok := text(v, "expiresAt")
	if !ok {
		return nil
	}
	at, e := chronotime.ParseRFC3339(exp)
	if e != nil {
		return nil
	}
	refresh, _ := text(v, "refreshToken")
	return &SSOToken{StartURL: start, ExpiresAt: at, Refreshable: refresh != ""}
}
func ReadSSOTokens(dir string) map[string]SSOToken {
	out := map[string]SSOToken{}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return out
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		raw := readUTF8(filepath.Join(dir, entry.Name()))
		if raw == nil {
			continue
		}
		v, e := ParseStdout(*raw)
		if e != nil {
			continue
		}
		token := ParseSSOToken(v)
		if token == nil {
			continue
		}
		key := strings.TrimRight(token.StartURL, "/")
		current, ok := out[key]
		if !ok || token.ExpiresAt.After(current.ExpiresAt) {
			out[key] = *token
		}
	}
	return out
}
func CombineSession(sso *SSOToken, creds *chronotime.Time) *SessionInfo {
	if sso != nil {
		if !sso.Refreshable {
			return &SessionInfo{ExpiresAt: sso.ExpiresAt, Source: "sso", Refreshable: false}
		}
		if creds != nil {
			return &SessionInfo{ExpiresAt: *creds, Source: "credentials", Refreshable: true}
		}
		return &SessionInfo{ExpiresAt: sso.ExpiresAt, Source: "sso", Refreshable: true}
	}
	if creds != nil {
		return &SessionInfo{ExpiresAt: *creds, Source: "credentials", Refreshable: true}
	}
	return nil
}

type SSOIndex struct {
	startURLs map[string]string
	tokens    map[string]SSOToken
}

func LoadSSOIndex(config, credentials, cacheDir string) *SSOIndex {
	index := &SSOIndex{startURLs: map[string]string{}, tokens: ReadSSOTokens(cacheDir)}
	for _, p := range DiscoverFiles(config, credentials) {
		if p.SSOStartURL != nil {
			index.startURLs[p.Name] = *p.SSOStartURL
		}
	}
	return index
}
func (i *SSOIndex) SessionInfo(cache *CredentialCache, id string, profile *string) *SessionInfo {
	var token *SSOToken
	if profile != nil {
		if start, ok := i.startURLs[*profile]; ok {
			if found, ok := i.tokens[strings.TrimRight(start, "/")]; ok {
				token = &found
			}
		}
	}
	return CombineSession(token, cache.ExpiresAt(id))
}

// A persisted permissions snapshot without the later RDS field defaults only
// that field. Missing original service fields still reject the cached snapshot.
func DecodePermissions(raw json.RawMessage) *Permissions {
	p, e := decodeCachedPermissions(raw)
	if e != nil {
		return nil
	}
	return p
}
