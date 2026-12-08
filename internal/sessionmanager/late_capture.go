package sessionmanager

import (
	"context"
	"path/filepath"
	"time"

	"otto/internal/sessionmodel"
)

// The caller holds this session's lifecycle lock. Claims serialize with both
// spawn capture and other late reopens; a claimed-ID lookup failure must not
// turn another session's provider conversation into an available candidate.
func (m *Manager) lateCaptureProviderID(ctx context.Context, row sessionmodel.Session) string {
	if ctx.Err() != nil {
		return ""
	}
	cwd, err := filepath.EvalSymlinks(row.CWD)
	if err != nil {
		cwd = row.CWD
	}
	created := time.Unix(row.CreatedAt.Unix(), int64(row.CreatedAt.Nanosecond()))
	floor := created.Add(-2 * time.Second)
	var probe *string
	m.mu.Lock()
	if state := m.sessions[row.ID]; state != nil && state.capture != nil {
		value := normalizeCaptureInput(state.capture.raw)
		probe = &value
	}
	m.mu.Unlock()
	var candidates []captureCandidate
	switch row.Provider {
	case "codex":
		roots := m.TranscriptRootsFor(row).CodexDirs()
		if len(roots) > 0 {
			candidates = collectCaptureRolloutsContext(ctx, roots[0], cwd, floor)
		}
	case "agy":
		if sid := pickAgyCaptureContext(ctx, filepath.Join(m.options.Home, ".gemini", "antigravity-cli"), cwd, floor, nil); sid != "" {
			candidates = []captureCandidate{{sid: sid}}
		}
	}
	// Filesystem work above does not block another generation's claim. The
	// lifecycle lock still owns this row; durable claims and selection below
	// serialize with both late reopens and background capture persistence.
	m.captureMu.Lock()
	defer m.captureMu.Unlock()
	if ctx.Err() != nil {
		return ""
	}
	claimed, err := m.claimedCaptureCandidates(ctx, candidates)
	if err != nil {
		return ""
	}
	sid, path := selectCaptureCandidate(candidates, claimed, probe)
	if sid == "" || ctx.Err() != nil {
		return ""
	}
	if err := m.repo.SetProviderSession(ctx, row.ID, sid); err != nil {
		return ""
	}
	if path != "" {
		_ = m.repo.SetTranscriptPath(ctx, row.ID, path)
	}
	m.cancelProviderCapture(row.ID)
	return sid
}
