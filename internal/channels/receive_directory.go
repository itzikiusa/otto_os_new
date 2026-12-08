package channels

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const directoryTTL = 300 * time.Second
const directoryPages = 10

type DirUser struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Handle string `json:"handle"`
	IsBot  bool   `json:"is_bot"`
}
type DirChannel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	IsPrivate bool   `json:"is_private"`
}
type SlackDirectory struct {
	Users         []DirUser    `json:"users"`
	Channels      []DirChannel `json:"channels"`
	UsersError    *string      `json:"users_error,omitempty"`
	ChannelsError *string      `json:"channels_error,omitempty"`
	Truncated     bool         `json:"truncated"`
}

func (d SlackDirectory) clone() SlackDirectory {
	d.Users = append([]DirUser{}, d.Users...)
	d.Channels = append([]DirChannel{}, d.Channels...)
	if d.UsersError != nil {
		s := *d.UsersError
		d.UsersError = &s
	}
	if d.ChannelsError != nil {
		s := *d.ChannelsError
		d.ChannelsError = &s
	}
	return d
}

type directoryEntry struct {
	at        time.Time
	directory SlackDirectory
}
type directoryCache struct {
	mu      sync.Mutex
	entries map[string]directoryEntry
}

var sharedDirectoryCache = directoryCache{entries: make(map[string]directoryEntry)}

type SlackDirectoryOptions struct {
	Base string
	HTTP *http.Client
}
type SlackDirectoryClient struct {
	base  string
	http  *http.Client
	cache *directoryCache
}

// Default endpoint clients share the source process-wide token-keyed cache.
// A trusted fixture endpoint gets its own cache; it never pollutes production.
func NewSlackDirectoryClient(o SlackDirectoryOptions) *SlackDirectoryClient {
	cache := &sharedDirectoryCache
	if o.Base == "" {
		o.Base = "https://slack.com/api"
	} else {
		cache = &directoryCache{entries: make(map[string]directoryEntry)}
	}
	if o.HTTP == nil {
		o.HTTP, _ = sharedOutboundClients()
	} else {
		c := *o.HTTP
		c.Timeout = 30 * time.Second
		o.HTTP = &c
	}
	return &SlackDirectoryClient{strings.TrimRight(o.Base, "/"), o.HTTP, cache}
}
func (c *SlackDirectoryClient) Lookup(ctx context.Context, token string, refresh bool) SlackDirectory {
	if !refresh {
		c.cache.mu.Lock()
		hit, ok := c.cache.entries[token]
		c.cache.mu.Unlock()
		if ok && time.Since(hit.at) < directoryTTL {
			return hit.directory.clone()
		}
	}
	var d SlackDirectory
	d.Users = []DirUser{}
	d.Channels = []DirChannel{}
	var usersMore, channelsMore bool
	var usersError, channelsError error
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		var value []any
		value, usersMore, usersError = c.walk(ctx, token, "users.list", nil, func(v any) []any {
			u := parseDirectoryUsers(v)
			r := make([]any, len(u))
			for i := range u {
				r[i] = u[i]
			}
			return r
		})
		for _, v := range value {
			d.Users = append(d.Users, v.(DirUser))
		}
	}()
	go func() {
		defer wg.Done()
		params := url.Values{"types": {"public_channel,private_channel"}, "exclude_archived": {"true"}}
		var value []any
		parse := func(v any) []any {
			ch := parseDirectoryChannels(v)
			r := make([]any, len(ch))
			for i := range ch {
				r[i] = ch[i]
			}
			return r
		}
		value, channelsMore, channelsError = c.walk(ctx, token, "conversations.list", params, parse)
		if channelsError != nil && strings.Contains(channelsError.Error(), "missing_scope") {
			params.Set("types", "public_channel")
			value, channelsMore, channelsError = c.walk(ctx, token, "conversations.list", params, parse)
		}
		for _, v := range value {
			d.Channels = append(d.Channels, v.(DirChannel))
		}
	}()
	wg.Wait()
	d.Truncated = usersMore || channelsMore
	if usersError != nil {
		s := directoryExplain(usersError.Error(), "users:read")
		d.UsersError = &s
	}
	if channelsError != nil {
		s := directoryExplain(channelsError.Error(), "channels:read")
		d.ChannelsError = &s
	}
	if usersError == nil && channelsError == nil {
		c.cache.mu.Lock()
		now := time.Now()
		for k, v := range c.cache.entries {
			if now.Sub(v.at) >= directoryTTL {
				delete(c.cache.entries, k)
			}
		}
		c.cache.entries[token] = directoryEntry{now, d.clone()}
		c.cache.mu.Unlock()
	}
	return d
}
func (c *SlackDirectoryClient) walk(ctx context.Context, token, method string, params url.Values, parse func(any) []any) ([]any, bool, error) {
	out := []any{}
	cursor := ""
	for range directoryPages {
		target, e := url.Parse(c.base + "/" + method)
		if e != nil {
			return nil, false, e
		}
		q := target.Query()
		for k, vs := range params {
			q[k] = vs
		}
		q.Set("limit", "200")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		target.RawQuery = q.Encode()
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
		if e != nil {
			return nil, false, e
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, e := c.http.Do(req)
		if e != nil {
			return nil, false, e
		}
		v, e := slackAPI(resp, method)
		if e != nil {
			return nil, false, e
		}
		out = append(out, parse(v)...)
		cursor, _ = slackAtString(v, "response_metadata", "next_cursor")
		if cursor == "" {
			return out, false, nil
		}
	}
	return out, true, nil
}
func directoryExplain(msg, scope string) string {
	if strings.Contains(msg, "missing_scope") {
		return "The Slack app needs the `" + scope + "` scope to show names (OAuth & Permissions → Bot Token Scopes, then reinstall)."
	}
	return msg
}
func parseDirectoryUsers(v any) []DirUser {
	out := []DirUser{}
	items, _ := slackAtValue(v, "members").([]any)
	trim := func(v any, keys ...string) string {
		text, _ := slackAtString(v, keys...)
		return strings.TrimSpace(text)
	}
	for _, m := range items {
		if slackAtValue(m, "deleted") == true {
			continue
		}
		id := trim(m, "id")
		if id == "" || id == "USLACKBOT" {
			continue
		}
		handle := trim(m, "name")
		name := trim(m, "profile", "display_name")
		if name == "" {
			name = trim(m, "profile", "real_name")
		}
		if name == "" {
			name = trim(m, "real_name")
		}
		if name == "" {
			name = handle
		}
		out = append(out, DirUser{id, name, handle, slackAtValue(m, "is_bot") == true})
	}
	return out
}
func parseDirectoryChannels(v any) []DirChannel {
	out := []DirChannel{}
	items, _ := slackAtValue(v, "channels").([]any)
	for _, item := range items {
		id, ok := slackAtValue(item, "id").(string)
		if !ok {
			continue
		}
		name, _ := slackAtString(item, "name")
		out = append(out, DirChannel{id, name, slackAtValue(item, "is_private") == true})
	}
	return out
}
