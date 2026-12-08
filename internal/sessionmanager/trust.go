package sessionmanager

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// TrustStore updates native CLI files under an explicit home. The manager
// supplies its captured environment home; tests supply private homes.
// Unknown providers are intentionally unchanged. Ensure's errors are exposed
// for diagnostics; launch treats them as source best-effort warnings.
type TrustStore struct {
	home string
	memo map[trustKey]fileFingerprint
}
type trustKey struct{ path, key string }
type fileFingerprint struct {
	exists   bool
	size     int64
	modified time.Time
}

var trustConfigLock sync.Mutex
var trustTempSequence atomic.Uint64

func NewTrustStore(home string) *TrustStore {
	return &TrustStore{home: home, memo: make(map[trustKey]fileFingerprint)}
}
func fingerprint(path string) fileFingerprint {
	info, e := os.Stat(path)
	if e != nil {
		return fileFingerprint{}
	}
	return fileFingerprint{true, info.Size(), info.ModTime()}
}
func pathVariants(cwd string) []string {
	out := []string{cwd}
	add := func(s string) {
		if s == "" {
			return
		}
		for _, v := range out {
			if v == s {
				return
			}
		}
		out = append(out, s)
	}
	if real, e := filepath.EvalSymlinks(cwd); e == nil {
		if abs, e := filepath.Abs(real); e == nil {
			add(abs)
		}
	}
	if strings.HasPrefix(cwd, "/var/") || strings.HasPrefix(cwd, "/tmp/") {
		add("/private" + cwd)
	}
	return out
}
func (t *TrustStore) Ensure(provider, cwd string) error {
	var path string
	var merge func(string) (string, bool, error)
	variants := pathVariants(cwd)
	switch provider {
	case "claude":
		path = filepath.Join(t.home, ".claude.json")
		merge = func(current string) (string, bool, error) { return claudeWithTrust(current, variants) }
	case "codex":
		path = filepath.Join(t.home, ".codex", "config.toml")
		merge = func(current string) (string, bool, error) { return codexWithTrust(current, variants), true, nil }
	case "grok":
		path = filepath.Join(t.home, ".grok", "trusted_folders.toml")
		merge = func(current string) (string, bool, error) {
			return grokWithTrust(current, variants, t.home, time.Now().Unix()), true, nil
		}
	default:
		return nil
	}
	if t.home == "" {
		return fmt.Errorf("HOME not set")
	}
	trustConfigLock.Lock()
	defer trustConfigLock.Unlock()
	key := trustKey{path, cwd}
	fp := fingerprint(path)
	if old, ok := t.memo[key]; ok && fp.exists && old == fp {
		return nil
	}
	for range 3 {
		readFP := fingerprint(path)
		raw, e := os.ReadFile(path)
		if e != nil && !os.IsNotExist(e) {
			return fmt.Errorf("read %s: %w", path, e)
		}
		next, changed, e := merge(string(raw))
		if e != nil {
			return fmt.Errorf("%s: %w", path, e)
		}
		if !changed || next == string(raw) {
			if readFP.exists {
				if len(t.memo) >= 512 {
					clear(t.memo)
				}
				t.memo[key] = readFP
			}
			return nil
		}
		if e = os.MkdirAll(filepath.Dir(path), 0755); e != nil {
			return fmt.Errorf("create %s: %w", filepath.Dir(path), e)
		}
		tmp := filepath.Join(filepath.Dir(path), fmt.Sprintf(".%s.otto-tmp.%d.%d", filepath.Base(path), os.Getpid(), trustTempSequence.Add(1)))
		if e = os.WriteFile(tmp, []byte(next), 0666); e != nil {
			return fmt.Errorf("write %s: %w", tmp, e)
		}
		if info, e := os.Stat(path); e == nil {
			_ = os.Chmod(tmp, info.Mode())
		}
		if fingerprint(path) != readFP {
			_ = os.Remove(tmp)
			continue
		}
		if e = os.Rename(tmp, path); e != nil {
			_ = os.Remove(tmp)
			return fmt.Errorf("rename onto %s: %w", path, e)
		}
		return nil
	}
	return fmt.Errorf("%s kept changing while Otto tried to update it; left alone (the next spawn retries)", path)
}
func claudeWithTrust(current string, variants []string) (string, bool, error) {
	var root map[string]any
	if strings.TrimSpace(current) == "" {
		root = make(map[string]any)
	} else {
		decoder := json.NewDecoder(bytes.NewBufferString(current))
		decoder.UseNumber()
		var value any
		if e := decoder.Decode(&value); e != nil {
			return "", false, fmt.Errorf("parse: %w", e)
		}
		var ok bool
		root, ok = value.(map[string]any)
		if !ok {
			return "", false, fmt.Errorf("not a JSON object")
		}
		if !json.Valid([]byte(current)) {
			return "", false, fmt.Errorf("parse: invalid JSON")
		}
	}
	projects, exists := root["projects"]
	if !exists {
		projects = make(map[string]any)
		root["projects"] = projects
	}
	p, ok := projects.(map[string]any)
	if !ok {
		return "", false, fmt.Errorf("projects key is not an object")
	}
	changed := false
	for _, variant := range variants {
		entry, exists := p[variant]
		if !exists {
			entry = make(map[string]any)
			p[variant] = entry
		}
		obj, ok := entry.(map[string]any)
		if !ok {
			return "", false, fmt.Errorf("project entry is not an object")
		}
		if obj["hasTrustDialogAccepted"] != true {
			obj["hasTrustDialogAccepted"] = true
			obj["hasCompletedProjectOnboarding"] = true
			changed = true
		}
	}
	if !changed {
		return current, false, nil
	}
	raw, e := json.Marshal(root)
	return string(raw), true, e
}
func codexWithTrust(current string, variants []string) string {
	next := current
	for _, variant := range variants {
		header := "[projects.\"" + variant + "\"]"
		if strings.Contains(next, header) {
			continue
		}
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
		next += "\n" + header + "\ntrust_level = \"trusted\"\n"
	}
	return next
}
func grokWithTrust(current string, variants []string, home string, now int64) string {
	next := current
	if strings.Contains(current, "decided_at = \"") {
		lines := strings.Split(strings.TrimSuffix(current, "\n"), "\n")
		for i, line := range lines {
			trim := strings.TrimSpace(line)
			if rest, ok := strings.CutPrefix(trim, "decided_at = \""); ok && strings.HasSuffix(rest, "\"") {
				value := strings.TrimSuffix(rest, "\"")
				ts := now
				if parsed, e := time.Parse(time.RFC3339Nano, value); e == nil {
					ts = parsed.Unix()
				}
				lines[i] = "decided_at = " + strconv.FormatInt(ts, 10)
			} else {
				lines[i] = strings.TrimSuffix(line, "\r")
			}
		}
		next = strings.Join(lines, "\n")
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
	}
	for _, variant := range variants {
		if variant == "" || variant == "/" || variant == home {
			continue
		}
		header := "[folders.\"" + variant + "\"]"
		if strings.Contains(next, header) {
			continue
		}
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
		next += "\n" + header + "\ntrusted = true\ndecided_at = " + strconv.FormatInt(now, 10) + "\n"
	}
	return next
}
func ScratchTrustTarget(provider, root, cwd string) string {
	if provider == "claude" && root != "" && pathWithin(cwd, root) {
		return root
	}
	return cwd
}
