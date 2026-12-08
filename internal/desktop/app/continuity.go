package app

import (
	"otto/internal/desktop/nativebridge"
	"otto/internal/desktop/profilestore"
)

// ContinuityBoot is set only by the Go selected-generation composition root.
// A non-nil Profile transfers at the outermost public entry, before validation.
// The caller must not close/reuse it. Nested shell boundaries borrow the SAME
// lease; only the outer owner releases after all daemon/peer/native joins. Nil means Go explicitly chose
// ordinary no-import startup; selected-but-invalid values never become nil.
type ContinuityBoot struct {
	Coordinator *nativebridge.ContinuityCoordinator
	Profile     *profilestore.Profile
	// One original transferred owner, reused by nested entry boundaries.
	profileLease *continuityProfileLease
}
