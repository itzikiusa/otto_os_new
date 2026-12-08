package sessionmanager

import (
	"context"
	"io"
	"os"
	"strings"
	"time"

	"otto/internal/rustutf8"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
)

const restartTurnTailBytes = int64(256 * 1024)

// RestartWouldInterrupt is the source's deferral predicate. Unknown transcript
// state alone is not busy; a stale open turn cannot pin a session forever.
func RestartWouldInterrupt(status sessionmodel.Status, engineOpen bool, quietFor time.Duration, turnOpen *bool, artifactAge *time.Duration) bool {
	return status == sessionmodel.Working || engineOpen || quietFor < RestartQuiet || turnOpen != nil && *turnOpen && artifactAge != nil && *artifactAge < ReapUnresumableGrace
}
func readRestartTail(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	start := max(int64(0), info.Size()-restartTurnTailBytes)
	if start > 0 {
		if _, err = file.Seek(start, io.SeekStart); err != nil {
			return "", err
		}
	}
	raw, err := io.ReadAll(file)
	if err != nil {
		return "", err
	}
	text := rustutf8.Lossy(raw)
	if start > 0 {
		at := strings.IndexByte(text, '\n')
		if at < 0 {
			return "", nil
		}
		text = text[at+1:]
	}
	return text, nil
}
func restartArtifactTurnOpen(provider, path string) *bool {
	tail, err := readRestartTail(path)
	if err != nil {
		return nil
	}
	return transcript.TailOpen(provider, tail)
}

// BusyForRestart consults a live child, engine holds, the actual row and the
// shared provider transcript oracle. It performs no process/CPU heuristic and
// never imports the agent-run service back into its session-manager dependency.
func (m *Manager) BusyForRestart(ctx context.Context, id string) bool {
	handle := m.LiveHandle(id)
	if handle == nil {
		return false
	}
	quiet := time.Since(handle.LastOutputAt())
	return m.busyForRestartSnapshot(ctx, id, quiet)
}
func (m *Manager) busyForRestartSnapshot(ctx context.Context, id string, quiet time.Duration) bool {
	engineOpen := m.EngineTurnOpen(id)
	session, err := m.repo.Get(ctx, id)
	if err != nil {
		return true
	}
	if RestartWouldInterrupt(session.Status, engineOpen, quiet, nil, nil) {
		return true
	}
	var open *bool
	var age *time.Duration
	if path := m.ActivityArtifact(ctx, id); path != nil {
		if info, err := os.Stat(*path); err == nil {
			elapsed := time.Since(info.ModTime())
			if elapsed >= 0 {
				age = &elapsed
			}
		}
		open = restartArtifactTurnOpen(session.Provider, *path)
	}
	return RestartWouldInterrupt(session.Status, engineOpen, quiet, open, age)
}
