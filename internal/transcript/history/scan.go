package history

import (
	"context"
	"os"
	"otto/internal/chronotime"
	"otto/internal/events"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
	"time"
)

type Found struct {
	Path        string
	Provider    transcript.Provider
	Mtime, Size int64
}

func stat(path string, p transcript.Provider) *Found {
	m, e := os.Stat(path)
	if e != nil || !m.Mode().IsRegular() {
		return nil
	}
	at := m.ModTime().Unix()
	if at < 0 {
		at = 0
	}
	return &Found{path, p, at, m.Size()}
}
func listClaude(root string, out *[]Found, bad *bool) {
	slugs, e := os.ReadDir(root)
	if e != nil {
		if !os.IsNotExist(e) {
			*bad = true
		}
		return
	}
	for _, slug := range slugs {
		files, e := os.ReadDir(transcript.JoinPath(root, slug.Name()))
		if e != nil {
			*bad = true
			continue
		}
		for _, f := range files {
			p := transcript.JoinPath(root, slug.Name(), f.Name())
			if filepath.Ext(p) == ".jsonl" {
				if f := stat(p, transcript.ProviderClaude); f != nil {
					*out = append(*out, *f)
				}
			}
		}
	}
}
func walkCodex(root string, depth int, out *[]Found, bad *bool) {
	if depth > 5 {
		return
	}
	files, e := os.ReadDir(root)
	if e != nil {
		if !os.IsNotExist(e) {
			*bad = true
		}
		return
	}
	for _, f := range files {
		p := transcript.JoinPath(root, f.Name())
		m, e := os.Stat(p)
		if e == nil && m.IsDir() {
			walkCodex(p, depth+1, out, bad)
		} else if strings.HasPrefix(f.Name(), "rollout-") && strings.HasSuffix(f.Name(), ".jsonl") {
			if f := stat(p, transcript.ProviderCodex); f != nil {
				*out = append(*out, *f)
			}
		}
	}
}
func ListRoots(roots transcript.TranscriptRoots) ([]Found, bool) {
	out := []Found{}
	bad := false
	for _, r := range roots.Claude {
		listClaude(r.Dir, &out, &bad)
	}
	for _, r := range roots.Codex {
		walkCodex(r.Dir, 0, &out, &bad)
	}
	seen := map[string]bool{}
	unique := out[:0]
	for _, f := range out {
		if !seen[f.Path] {
			unique = append(unique, f)
			seen[f.Path] = true
		}
	}
	return unique, bad
}
func IndexFile(f Found) (IndexRow, error) {
	peek, e := transcript.PeekFile(f.Provider, f.Path)
	if e != nil {
		return IndexRow{}, e
	}
	started, active := peek.StartedAt, peek.LastActiveAt
	if at, e := chronotime.FromUnix(f.Mtime, 0); e == nil {
		fallback := at.RFC3339()
		if started == nil {
			started = &fallback
		}
		if active == nil {
			copy := fallback
			active = &copy
		}
	}
	var turns *int64
	if peek.Turns != nil {
		n := int64(*peek.Turns)
		turns = &n
	}
	return IndexRow{Path: f.Path, Provider: string(f.Provider), ProviderSessionID: peek.ProviderSessionID, CWD: peek.CWD, Title: peek.Title, FirstPrompt: peek.FirstPrompt, StartedAt: started, LastActiveAt: active, Mtime: f.Mtime, Size: f.Size, Turns: turns}, nil
}

type ScanStats struct{ Scanned, Refreshed uint64 }

// Scan preserves source best-effort peek/upsert behavior and never prunes from
// an empty or incomplete filesystem walk. Input roots must be explicit.
func Scan(ctx context.Context, repo *IndexRepo, bus *events.Bus, roots transcript.TranscriptRoots, workspace *string) (ScanStats, error) {
	files, bad := ListRoots(roots)
	stamps, e := repo.Stamps(ctx)
	if e != nil {
		return ScanStats{}, e
	}
	seen := map[string]bool{}
	var stats ScanStats
	progress := func(done bool) {
		if workspace != nil {
			_, _ = bus.Publish(events.HistoryIndexProgress{WorkspaceID: *workspace, Scanned: stats.Scanned, Total: uint64(len(files)), Done: done})
		}
	}
	for _, f := range files {
		if e := ctx.Err(); e != nil {
			return stats, e
		}
		stats.Scanned++
		seen[f.Path] = true
		if s, ok := stamps[f.Path]; !ok || s != (Stamp{f.Mtime, f.Size}) {
			if row, e := IndexFile(f); e == nil {
				if repo.Upsert(ctx, row) == nil {
					stats.Refreshed++
				}
			}
			timer := time.NewTimer(5 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return stats, ctx.Err()
			case <-timer.C:
			}
		}
		if stats.Scanned%25 == 0 {
			progress(false)
		}
	}
	if len(files) > 0 && !bad {
		_, _ = repo.Retain(ctx, seen)
	}
	progress(true)
	return stats, nil
}
