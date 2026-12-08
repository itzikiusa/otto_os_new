//go:build darwin || linux

package desktopipc

import "otto/internal/processidentity"

func copyExpectedPeer(expected *processidentity.Basic) *processidentity.Basic {
	if expected == nil {
		return nil
	}
	copy := cloneIdentity(*expected)
	return &copy
}
