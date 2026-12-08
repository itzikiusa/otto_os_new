//go:build (!darwin && !linux) || (darwin && !cgo)

package processidentity

import "errors"

func nativeOwnedGroupSnapshot(PID) ([]ownedGroupMember, error) {
	return nil, errors.New("native owned-group quiescence unavailable on this platform/build")
}
