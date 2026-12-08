//go:build !darwin || !cgo

package ownedcommand

import "otto/internal/processidentity"

// Other platforms retain their existing non-reaping observation protocol.
func NewChildExitNotification(processidentity.PID) *ExitNotification { return nil }
