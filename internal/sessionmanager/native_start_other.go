//go:build !darwin && !linux

package sessionmanager

import (
	"context"
	"otto/internal/core"
	"otto/internal/pty"
	"otto/internal/sessionmodel"
	"otto/internal/sessionnetwork"
)

func (m *Manager) nativeProviderCommand(string) (pty.CommandSpec, error) {
	return pty.CommandSpec{}, failure(core.Invalid, "native Codex stdio requires macOS or Linux")
}
func (m *Manager) startNative(context.Context, sessionmodel.Session, *sessionState, pty.CommandSpec, *sessionnetwork.Prepared, ...*nativeExperimentalProfile) error {
	return failure(core.Invalid, "native Codex stdio requires macOS or Linux")
}

func (m *Manager) resumeNativeLocked(context.Context, sessionmodel.Session, *sessionState) error {
	return failure(core.Invalid, "native Codex stdio requires macOS or Linux")
}
