//go:build !otto_owned_qualification || !darwin || !cgo

package app

import "otto/internal/processidentity"

func observeOwnedNativePeer(*installedPeerLifetime, processidentity.Basic) {}
