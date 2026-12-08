package sessionmanager

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"otto/internal/serdejson"
	"otto/internal/sessionmodel"
	"otto/internal/transcript"
)

// Native transcript paths retain unresolved parent components, as Rust
// PathBuf::join does: cleaning link/../file changes filesystem resolution.
func joinTranscriptPath(base, part string) string {
	if filepath.IsAbs(part) {
		return part
	}
	if base == "" || strings.HasSuffix(base, "/") {
		return base + part
	}
	return base + "/" + part
}
func transcriptDirectoryEntries(path string) []os.DirEntry {
	f, e := os.Open(path)
	if e != nil {
		return nil
	}
	defer f.Close()
	// Source Claude fallback uses filesystem iteration order, not name sorting.
	entries, _ := f.ReadDir(-1)
	return entries
}
func transcriptUnavailable(reason transcript.UnavailableReason) (string, *transcript.UnavailableReason) {
	return "", &reason
}

// TranscriptPathIn is the shared blocking source locator. It reads only the
// supplied provider roots and returns the source wire reason on absence.
func TranscriptPathIn(roots transcript.TranscriptRoots, provider, cwd string, psid *string) (string, *transcript.UnavailableReason) {
	var dirs []string
	switch provider {
	case "claude":
		dirs = roots.ClaudeDirs()
	case "codex":
		dirs = roots.CodexDirs()
	default:
		return transcriptUnavailable(transcript.ProviderUnsupported)
	}
	last := transcript.TranscriptMissing
	for _, dir := range dirs {
		path, why := TranscriptPathInRoots(dir, dir, provider, cwd, psid)
		if why == nil {
			return path, nil
		}
		if *why == transcript.NoProviderSessionID {
			return "", why
		}
		last = *why
	}
	return transcriptUnavailable(last)
}
func TranscriptPathInRoots(claudeRoot, codexRoot, provider, cwd string, psid *string) (string, *transcript.UnavailableReason) {
	if provider != "claude" && provider != "codex" {
		return transcriptUnavailable(transcript.ProviderUnsupported)
	}
	if psid == nil || *psid == "" {
		return transcriptUnavailable(transcript.NoProviderSessionID)
	}
	if provider == "codex" {
		if path := CodexRolloutPathUnder(codexRoot, *psid); path != nil {
			return *path, nil
		}
		return transcriptUnavailable(transcript.CodexRolloutUnresolved)
	}
	target := *psid + ".jsonl"
	exact := joinTranscriptPath(joinTranscriptPath(claudeRoot, transcript.EncodeCWD(cwd)), target)
	isFile := func(path string) bool { info, e := os.Stat(path); return e == nil && info.Mode().IsRegular() }
	if isFile(exact) {
		return exact, nil
	}
	for _, entry := range transcriptDirectoryEntries(claudeRoot) {
		candidate := joinTranscriptPath(joinTranscriptPath(claudeRoot, entry.Name()), target)
		if isFile(candidate) {
			return candidate, nil
		}
	}
	return transcriptUnavailable(transcript.TranscriptMissing)
}

func CodexRolloutPathUnder(root, psid string) *string {
	if psid == "" {
		return nil
	}
	suffix := "-" + psid + ".jsonl"
	var walk func(string, int) *string
	walk = func(dir string, depth int) *string {
		if depth > 5 {
			return nil
		}
		entries := transcriptDirectoryEntries(dir)
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() > entries[j].Name() })
		for _, entry := range entries {
			path := joinTranscriptPath(dir, entry.Name())
			if entry.IsDir() {
				if found := walk(path, depth+1); found != nil {
					return found
				}
			} else if name := entry.Name(); utf8.ValidString(name) && strings.HasPrefix(name, "rollout-") && strings.HasSuffix(name, suffix) {
				return &path
			}
		}
		return nil
	}
	return walk(root, 0)
}

func (m *Manager) TranscriptRootsFor(row sessionmodel.Session) transcript.TranscriptRoots {
	return m.TranscriptRootsIn(m.transcriptEnvironment(), row)
}
func (m *Manager) TranscriptRootsIn(env transcript.RootsEnv, row sessionmodel.Session) transcript.TranscriptRoots {
	var accountRoot, dataDir *string
	if m.options.ProviderAccounts != nil {
		value := m.options.ProviderAccountsRoot
		accountRoot = &value
	}
	if m.options.DataDir != "" {
		value := m.options.DataDir
		dataDir = &value
	}
	home := m.options.Home
	if home == "" {
		home = transcript.HomeDir()
	}
	var value any
	if raw, e := serdejson.ParseValue(row.Meta); e == nil {
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.UseNumber()
		_ = decoder.Decode(&value)
	}
	return env.ForSession(value, home, accountRoot, dataDir)
}
