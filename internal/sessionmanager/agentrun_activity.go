package sessionmanager

import (
	"context"
	"os"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"time"
)

// SkipPermissions reads the same live provider policy used for actual launches.
func (m *Manager) SkipPermissions() bool { return m.providers.SkipPermissions() }

// ActivityArtifact is a best-effort progress input, never a completion signal.
// A missing artifact remains unknown; callers may retry after provider ID capture.
func (m *Manager) ActivityArtifact(ctx context.Context, id string) *string {
	row, e := m.Get(ctx, id)
	if e != nil || ctx.Err() != nil {
		return nil
	}
	roots := m.TranscriptRootsFor(row)
	if ctx.Err() != nil {
		return nil
	}
	home := m.options.Home
	return locateActivityArtifactWithCodexRoot(row, roots, home, func() string {
		return m.transcriptEnvironment().DefaultCodexRoot(home)
	})
}
func locateActivityArtifact(row sessionmodel.Session, roots transcript.TranscriptRoots, home string) *string {
	return locateActivityArtifactWithCodexRoot(row, roots, home, func() string {
		return transcript.RootsEnvFromProcess().DefaultCodexRoot(home)
	})
}
func locateActivityArtifactWithCodexRoot(row sessionmodel.Session, roots transcript.TranscriptRoots, home string, codexRoot func() string) *string {
	if row.ProviderSessionID == nil {
		return nil
	}
	id := *row.ProviderSessionID
	if id == "" || strings.ContainsAny(id, "/\\\x00") || strings.Contains(id, "..") {
		return nil
	}
	var path *string
	switch row.Provider {
	case "claude":
		cwd := row.CWD
		if canon, e := filepath.EvalSymlinks(cwd); e == nil {
			if abs, e := filepath.Abs(canon); e == nil {
				cwd = abs
			}
		}
		path = roots.ClaudeSessionFile(cwd, id)
	case "codex":
		dirs := roots.CodexDirs()
		root := ""
		if len(dirs) > 0 {
			root = dirs[0]
		} else {
			root = codexRoot()
		}
		floor := time.Unix(row.CreatedAt.Unix(), int64(row.CreatedAt.Nanosecond())).Add(-2 * time.Second)
		suffix := "-" + id + ".jsonl"
		for _, candidate := range recentAgentRollouts(root, floor) {
			if strings.HasSuffix(filepath.Base(candidate), suffix) {
				path = &candidate
				break
			}
		}
	case "agy":
		dir := filepath.Join(home, ".gemini", "antigravity-cli", "conversations")
		var newest time.Time
		for _, ext := range []string{"db", "pb"} {
			candidate := filepath.Join(dir, id+"."+ext)
			if info, e := os.Stat(candidate); e == nil && (path == nil || !info.ModTime().Before(newest)) {
				path = &candidate
				newest = info.ModTime()
			}
		}
	default:
		return nil
	}
	if path == nil {
		return nil
	}
	if _, e := os.Stat(*path); e != nil {
		return nil
	}
	return path
}

// Keep filesystem iteration order and source depth/floor semantics. This is
// intentionally distinct from history's newest-first unbounded-ID lookup.
func recentAgentRollouts(root string, cutoff time.Time) []string {
	out := []string{}
	var walk func(string, int)
	walk = func(dir string, depth int) {
		if depth > 5 {
			return
		}
		for _, entry := range transcriptDirectoryEntries(dir) {
			path := joinTranscriptPath(dir, entry.Name())
			if entry.IsDir() {
				walk(path, depth+1)
			} else if filepath.Ext(path) == ".jsonl" {
				if info, e := entry.Info(); e == nil && !info.ModTime().Before(cutoff) {
					out = append(out, path)
				}
			}
		}
	}
	walk(root, 0)
	return out
}
