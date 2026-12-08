package agentrun

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode"
)

func newestArtifact(dir *string, extension string) *time.Time {
	if dir == nil {
		return nil
	}
	f, e := os.Open(*dir)
	if e != nil {
		return nil
	}
	defer f.Close()
	entries, e := f.ReadDir(-1)
	if e != nil {
		return nil
	}
	var newest *time.Time
	for _, entry := range entries {
		if !strings.HasSuffix(entry.Name(), extension) {
			continue
		}
		if info, e := entry.Info(); e == nil {
			t := info.ModTime()
			if newest == nil || t.After(*newest) {
				newest = &t
			}
		}
	}
	return newest
}

// ProgressStamp inspects caller-owned paths only; no transcript contents or
// child stop_reason fields establish completion here.
func ProgressStamp(main string, subagentDir, tasksDir *string) *time.Time {
	var newest *time.Time
	if info, e := os.Stat(main); e == nil {
		t := info.ModTime()
		newest = &t
	}
	for _, stamp := range []*time.Time{newestArtifact(subagentDir, ".jsonl"), newestArtifact(tasksDir, ".output")} {
		if stamp != nil && (newest == nil || stamp.After(*newest)) {
			newest = stamp
		}
	}
	return newest
}
func claudeTasksDir(cwd, psid string) *string {
	enc := strings.Map(func(c rune) rune {
		if c <= unicode.MaxASCII && (c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9') {
			return c
		}
		return '-'
	}, cwd)
	roots := []string{os.TempDir()}
	if strings.TrimRight(roots[0], "/") != "/tmp" {
		roots = append(roots, "/tmp")
	}
	for _, root := range roots {
		f, e := os.Open(root)
		if e != nil {
			continue
		}
		entries, _ := f.ReadDir(-1)
		f.Close()
		for _, entry := range entries {
			if !strings.HasPrefix(entry.Name(), "claude-") {
				continue
			}
			path := filepath.Join(root, entry.Name(), enc, psid, "tasks")
			if info, e := os.Stat(path); e == nil && info.IsDir() {
				return &path
			}
		}
	}
	return nil
}
