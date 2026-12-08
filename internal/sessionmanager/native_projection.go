package sessionmanager

import (
	"context"
	"otto/internal/core"
	"otto/internal/transcript"
)

// NativeTranscript is the existing normalized transcript domain. An authorized
// outer service must apply its normal session/workspace read gate before use.
func (m *Manager) NativeTranscript(ctx context.Context, id string) (transcript.Transcript, error) {
	row, e := m.repo.Get(ctx, id)
	if e != nil {
		return transcript.Transcript{}, e
	}
	if !isNativeSession(row) {
		return transcript.Transcript{}, failure(core.Conflict, "session transcript uses the existing PTY/disk path")
	}
	return m.repo.NativeTranscript(ctx, id)
}
