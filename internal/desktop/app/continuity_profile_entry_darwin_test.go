//go:build darwin && cgo

package app

import (
	"context"
	"net/http"
	"otto/internal/desktop/nativebridge"
	"testing"
)

func TestContinuityProfileTransferDirectNativeEarlyFailuresReleaseRealLock(t *testing.T) {
	for _, kind := range []string{"canceled", "missing-assets", "missing-origin", "missing-coordinator", "invalid-profile-record"} {
		t.Run(kind, func(t *testing.T) {
			selected, root := continuityTransferredProfile(t)
			ctx := context.Background()
			b := Boot{Continuity: selected, AssetHandler: http.NotFoundHandler(), APIOrigin: "http://127.0.0.1:43001"}
			restore := func() {}
			switch kind {
			case "canceled":
				c, cancel := context.WithCancel(ctx)
				cancel()
				ctx = c
			case "missing-assets":
				b.AssetHandler = nil
			case "missing-origin":
				b.APIOrigin = ""
			case "invalid-profile-record":
				selected.Coordinator = nativebridge.NewNoContinuityCoordinator()
				restore = continuityInvalidatePrivateRecord(t, root)
			}
			// Nil coordinator cases reject before Wails/AppKit. The corrupt-profile
			// case supplies a real inert coordinator so actual Profile.Validate is reached.
			err := (&nativeShell{}).Run(ctx, b)
			restore()
			if err == nil {
				t.Fatal("invalid direct native entry accepted")
			}
			continuityRequireTransferredProfileReleased(t, selected, root)
		})
	}
}
