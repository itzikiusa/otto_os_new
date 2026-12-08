//go:build darwin && cgo

package ownedcommand

import "otto/internal/processidentity"

// NewChildExitNotification belongs to an original, unreaped child lease. It
// observes exit only: it never signals, reaps or reconstructs a process owner.
func NewChildExitNotification(pid processidentity.PID) *ExitNotification {
	return NewExitNotification(func() error { return processidentity.WaitChildExitUnreaped(pid) })
}
