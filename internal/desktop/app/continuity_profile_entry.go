package app

import (
	"context"
	"errors"
	"sync"

	"otto/internal/desktop/profilestore"
)

type continuityProfileContextKey struct{}

var continuityProfileEntries = struct {
	sync.Mutex
	active map[*profilestore.Profile]*continuityProfileLease
}{active: make(map[*profilestore.Profile]*continuityProfileLease)}

// enterContinuityProfile transfers the original profile at the outermost public
// entry, before any fallible validation. Derived contexts carry this exact lease
// to nested shell/peer/native boundaries; a second unrelated entry cannot close
// a profile another owner is still using or retaining after unproved cleanup.
func enterContinuityProfile(ctx context.Context, selected *ContinuityBoot) (context.Context, *continuityProfileLease, bool, error) {
	if selected == nil {
		return ctx, nil, false, nil
	}
	if selected.Profile == nil {
		return ctx, nil, false, errors.New("selected profile owner is missing")
	}
	profile := selected.Profile
	continuityProfileEntries.Lock()
	defer continuityProfileEntries.Unlock()
	if active := continuityProfileEntries.active[profile]; active != nil {
		if ctx != nil && ctx.Value(continuityProfileContextKey{}) == active {
			selected.profileLease = active
			return ctx, active, false, nil
		}
		return ctx, nil, false, errors.New("selected profile ownership was already transferred")
	}
	if selected.profileLease != nil {
		return ctx, nil, false, errors.New("selected profile ownership was already consumed")
	}
	lease := &continuityProfileLease{closeProfile: profile.Close}
	lease.onClosed = func() {
		continuityProfileEntries.Lock()
		if continuityProfileEntries.active[profile] == lease {
			delete(continuityProfileEntries.active, profile)
		}
		continuityProfileEntries.Unlock()
	}
	selected.profileLease = lease
	continuityProfileEntries.active[profile] = lease
	if ctx != nil {
		ctx = context.WithValue(ctx, continuityProfileContextKey{}, lease)
	}
	return ctx, lease, true, nil
}
func finishContinuityProfile(lease *continuityProfileLease, owner bool, result error) error {
	if !owner || lease == nil {
		return result
	}
	return errors.Join(result, lease.release())
}
func retainContinuityProfile(lease *continuityProfileLease, cleanup error) {
	if lease != nil && cleanup != nil {
		lease.unproved.Store(true)
	}
}
