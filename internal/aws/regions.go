package aws

import (
	"context"
	"encoding/json"
	"errors"
	"otto/internal/core"
	"sort"
	"strings"
	"sync"
	"time"
)

const AllRegions = "all"
const FanOutConcurrency = 6
const AllRegionsTTL = 20 * time.Second
const RegionsTTL = time.Hour

type RegionError struct {
	Region  string `json:"region"`
	Message string `json:"message"`
}
type Regional[T any] struct {
	Region string
	Value  T
}

func IsAllRegions(region *string) bool {
	return region != nil && strings.TrimSpace(*region) == AllRegions
}
func ParseRegions(v any) []string {
	list := []string{}
	for _, r := range array(mapField(v, "Regions")) {
		if name, ok := text(r, "RegionName"); ok {
			list = append(list, name)
		}
	}
	sort.Strings(list)
	out := []string{}
	for _, v := range list {
		if len(out) == 0 || out[len(out)-1] != v {
			out = append(out, v)
		}
	}
	return out
}
func errorMessage(e error) string {
	var typed core.Error
	if errors.As(e, &typed) {
		switch typed.Kind {
		case core.Invalid, core.Forbidden, core.Upstream, core.Internal:
			return typed.Detail
		}
	}
	return e.Error()
}
func FanOut[T any](ctx context.Context, regions []string, call func(context.Context, string) (T, error)) ([]Regional[T], []RegionError, error) {
	type result struct {
		value T
		err   error
	}
	results := make([]result, len(regions))
	jobs := make(chan int)
	var wg sync.WaitGroup
	count := FanOutConcurrency
	if len(regions) < count {
		count = len(regions)
	}
	for range count {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range jobs {
				if ctx.Err() != nil {
					results[i].err = ctx.Err()
					continue
				}
				results[i].value, results[i].err = call(WithLane(ctx, Background), regions[i])
			}
		}()
	}
	canceled := false
	for i := range regions {
		if ctx.Err() != nil {
			canceled = true
			break
		}
		select {
		case jobs <- i:
		case <-ctx.Done():
			canceled = true
		}
		if canceled {
			break
		}
	}
	close(jobs)
	wg.Wait()
	if ctx.Err() != nil {
		return nil, nil, ctx.Err()
	}
	ok := []Regional[T]{}
	errs := []RegionError{}
	var login error
	for i, r := range results {
		if r.err == nil {
			ok = append(ok, Regional[T]{regions[i], r.value})
		} else {
			message := errorMessage(r.err)
			if login == nil && strings.HasPrefix(message, "login required") {
				login = r.err
			}
			errs = append(errs, RegionError{regions[i], message})
		}
	}
	if len(regions) > 0 && len(ok) == 0 && login != nil {
		return nil, nil, login
	}
	return ok, errs, nil
}

type regionEntry struct {
	at      time.Time
	regions []string
}
type allEntry struct {
	at  time.Time
	raw json.RawMessage
}
type RegionCache struct {
	mu      sync.Mutex
	enabled map[string]regionEntry
	all     map[string]allEntry
	flights map[string]*credentialFlight
}

func NewRegionCache() *RegionCache {
	return &RegionCache{enabled: map[string]regionEntry{}, all: map[string]allEntry{}, flights: map[string]*credentialFlight{}}
}
func AllRegionKey(account, service string, query any) string {
	b, _ := json.Marshal(query)
	return account + "|" + service + "|" + string(b)
}
func (c *RegionCache) Invalidate(account string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	prefix := account + "|"
	for key := range c.all {
		if strings.HasPrefix(key, prefix) {
			delete(c.all, key)
		}
	}
}
func (c *RegionCache) cached(key string) (any, bool) {
	c.mu.Lock()
	entry, ok := c.all[key]
	c.mu.Unlock()
	if !ok || time.Since(entry.at) >= AllRegionsTTL {
		return nil, false
	}
	v, e := ParseStdout(string(entry.raw))
	return v, e == nil
}
func (c *RegionCache) CachedAll(ctx context.Context, key string, compute func(context.Context) (any, error)) (any, error) {
	if v, ok := c.cached(key); ok {
		return v, nil
	}
	c.mu.Lock()
	f := c.flights[key]
	if f == nil {
		f = &credentialFlight{gate: make(chan struct{}, 1)}
		c.flights[key] = f
	}
	f.users++
	c.mu.Unlock()
	drop := func() {
		c.mu.Lock()
		f.users--
		if f.users == 0 {
			delete(c.flights, key)
		}
		c.mu.Unlock()
	}
	select {
	case f.gate <- struct{}{}:
		defer func() { <-f.gate; drop() }()
	case <-ctx.Done():
		drop()
		return nil, ctx.Err()
	}
	if v, ok := c.cached(key); ok {
		return v, nil
	}
	v, e := compute(ctx)
	if e != nil {
		return nil, e
	}
	b, e := json.Marshal(v)
	if e != nil {
		return nil, internal(e)
	}
	c.mu.Lock()
	for k, v := range c.all {
		if time.Since(v.at) >= AllRegionsTTL {
			delete(c.all, k)
		}
	}
	c.all[key] = allEntry{time.Now(), b}
	c.mu.Unlock()
	return ParseStdout(string(b))
}
func (s *Service) EnabledRegions(ctx context.Context, a AccountRow) ([]string, error) {
	c := s.regions
	c.mu.Lock()
	entry, ok := c.enabled[a.ID]
	c.mu.Unlock()
	if ok && time.Since(entry.at) < RegionsTTL {
		return append([]string{}, entry.regions...), nil
	}
	v, e := s.RunJSON(ctx, a, nil, []string{"ec2", "describe-regions"})
	list := []string{}
	if e == nil {
		list = ParseRegions(v)
	} else {
		var typed core.Error
		if errors.As(e, &typed) && typed.Kind == core.Invalid && strings.HasPrefix(typed.Detail, "login required") {
			return nil, e
		}
	}
	if len(list) == 0 {
		list = []string{a.Region}
	}
	c.mu.Lock()
	c.enabled[a.ID] = regionEntry{time.Now(), append([]string{}, list...)}
	c.mu.Unlock()
	return list, nil
}
