//go:build !darwin && !linux

package daemon

import (
	"context"
	"errors"

	"otto/internal/spa"
)

func newPackageSavedThreadProvider(context.Context, *spa.FirstPartyPluginUI, SavedThreadPackageOptions) (SavedThreadProvider, error) {
	return nil, errors.New("installed Threads structured transport is unavailable on this platform")
}

func newFreshSavedThreadPackage(context.Context, *spa.FirstPartyPluginUI, SavedThreadFreshCodexOptions) (SavedThreadProvider, SavedThreadStarter, error) {
	return nil, nil, errors.New("installed Threads structured transport is unavailable on this platform")
}
