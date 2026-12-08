package sessionmanager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	"otto/internal/sessionmodel"
)

type rolloutWriteStamp struct {
	exists   bool
	size     int64
	modified time.Time
}

// Preserve source manager::rollout_actively_written: first matching JSONL
// filename containing the provider ID, depth <=5, compare size+mtime across the
// settle window. Disappearance also changes the snapshot and refuses a fork.
func (m *Manager) codexRolloutActivelyWritten(ctx context.Context, row sessionmodel.Session, settle time.Duration) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if row.ProviderSessionID == nil {
		return false, nil
	}
	roots := m.TranscriptRootsFor(row).CodexDirs()
	if len(roots) == 0 {
		return false, nil
	}
	var find func(string, int) string
	find = func(dir string, depth int) string {
		if depth > 5 || ctx.Err() != nil {
			return ""
		}
		for _, entry := range transcriptDirectoryEntries(dir) {
			if ctx.Err() != nil {
				return ""
			}
			path := filepath.Join(dir, entry.Name())
			if entry.IsDir() {
				if found := find(path, depth+1); found != "" {
					return found
				}
			} else if strings.Contains(entry.Name(), *row.ProviderSessionID) && strings.HasSuffix(entry.Name(), ".jsonl") {
				return path
			}
		}
		return ""
	}
	path := find(roots[0], 0)
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if path == "" {
		return false, nil
	}
	stat := func() rolloutWriteStamp {
		info, err := os.Stat(path)
		if err != nil {
			return rolloutWriteStamp{}
		}
		return rolloutWriteStamp{exists: true, size: info.Size(), modified: info.ModTime()}
	}
	before := stat()
	timer := time.NewTimer(settle)
	defer timer.Stop()
	select {
	case <-timer.C:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	after := stat()
	return before.exists != after.exists || before.size != after.size || !before.modified.Equal(after.modified), nil
}
