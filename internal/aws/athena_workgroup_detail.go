package aws

import (
	"context"
	"time"
)

const (
	athenaWorkgroupCacheTTL = 5 * time.Minute
	athenaWorkgroupCacheMax = 128
)

type athenaWorkgroupCacheKey struct {
	account, region, workgroup, accountRevision string
}

type athenaWorkgroupCacheEntry struct {
	at    time.Time
	value AthenaWorkgroup
}

func (s *Service) AthenaWorkgroupDetail(ctx context.Context, account AccountRow, name string, region *string) (AthenaWorkgroup, error) {
	if err := validateAthenaIdent("workgroup", name); err != nil {
		return AthenaWorkgroup{}, err
	}
	resolvedRegion, err := ResolveRegion(account, region)
	if err != nil {
		return AthenaWorkgroup{}, err
	}
	key := athenaWorkgroupCacheKey{account.ID, resolvedRegion, name, account.UpdatedAt.RFC3339()}
	if previous, ok := s.cachedAthenaWorkgroup(key); ok {
		return previous, nil
	}
	target, err := s.NativeTarget(ctx, account, region)
	if err != nil {
		return AthenaWorkgroup{}, err
	}
	var result any
	nativeOK := false
	if target != nil {
		result, err = s.native.JSONCall(ctx, *target, "athena", "AmazonAthena", "GetWorkGroup", map[string]any{"WorkGroup": name})
		if err != nil && !NativeFallback(err) {
			return AthenaWorkgroup{}, err
		}
		nativeOK = err == nil
	}
	if !nativeOK {
		result, err = s.RunJSON(ctx, account, region, []string{"athena", "get-work-group", "--work-group", name})
		if err != nil {
			return AthenaWorkgroup{}, err
		}
	}
	value := AthenaWorkgroup{
		Name: name, State: strDefault(mapField(result, "WorkGroup"), "State", "ENABLED"),
		OutputLocation: WorkgroupOutputLocation(result), DetailsLoaded: true,
	}
	if value.OutputLocation != nil {
		s.rememberAthenaWorkgroup(key, value)
	}
	return value, nil
}

func (s *Service) cachedAthenaWorkgroup(key athenaWorkgroupCacheKey) (AthenaWorkgroup, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	previous, ok := s.athenaWorkgroups[key]
	if !ok {
		return AthenaWorkgroup{}, false
	}
	if time.Since(previous.at) >= athenaWorkgroupCacheTTL {
		delete(s.athenaWorkgroups, key)
		return AthenaWorkgroup{}, false
	}
	return previous.value, true
}

func (s *Service) rememberAthenaWorkgroup(key athenaWorkgroupCacheKey, value AthenaWorkgroup) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.athenaWorkgroups) >= athenaWorkgroupCacheMax {
		if _, existing := s.athenaWorkgroups[key]; !existing {
			for candidate, entry := range s.athenaWorkgroups {
				if time.Since(entry.at) >= athenaWorkgroupCacheTTL {
					delete(s.athenaWorkgroups, candidate)
				}
			}
			if len(s.athenaWorkgroups) >= athenaWorkgroupCacheMax {
				clear(s.athenaWorkgroups)
			}
		}
	}
	if s.athenaWorkgroups == nil {
		s.athenaWorkgroups = make(map[athenaWorkgroupCacheKey]athenaWorkgroupCacheEntry)
	}
	s.athenaWorkgroups[key] = athenaWorkgroupCacheEntry{time.Now(), value}
}
