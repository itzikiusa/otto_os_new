package adoption

import (
	"context"

	"otto/internal/desktop/profilestore"
)

// verifyInitialTargetSnapshot preserves the complete copied-payload comparison.
// The host may have created its own stable WebKit metadata after Prepare sealed
// InitialProfile but before any UI writer or DataReady. Only the format-checked
// private record/lock pair may be additional; it never grants import/startup.
// Source/capture verification continues using the strict generic snapshot path.
func verifyInitialTargetSnapshot(ctx context.Context, directory string, expected map[string]string, uid uint32) error {
	allowed, err := profilestore.ReadOnlyMetadataFiles(directory)
	if err != nil {
		return err
	}
	actual, err := snapshot(ctx, directory, uid)
	if err != nil {
		return err
	}
	for _, name := range allowed {
		// An originally copied artifact is STILL required byte-for-byte and with
		// its original mode; only newly created host-owned entries are additional.
		if _, copied := expected[name]; !copied {
			delete(actual, name)
			delete(actual, "\x00mode:"+name)
		}
	}
	if len(actual) != len(expected) {
		return errRecovery
	}
	for name, hash := range expected {
		if actual[name] != hash {
			return errRecovery
		}
	}
	// Retain the read-only metadata decoder's generation/path checks after the
	// payload walk too. No write, cleanup, recreation or authority is inferred.
	_, err = profilestore.ReadOnlyMetadataFiles(directory)
	return err
}
