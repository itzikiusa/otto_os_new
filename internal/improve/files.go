package improve

import (
	"fmt"
	"io"
	"os"
	"otto/internal/core"
	"otto/internal/rustutf8"
	"otto/internal/transcript"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type namedText struct{ Name, Content string }

func capBytes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
func capChars(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}
func prefixFile(path string, n int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("not a regular file")
	}
	b, err := io.ReadAll(io.LimitReader(f, n))
	return rustutf8.Lossy(b), err
}
func readSkill(root, library, name string, cap int64) (string, bool) {
	p, err := resolveTarget(root, Skill, name, library, "")
	if err != nil {
		return "", false
	}
	allowed := transcript.JoinPath(root, ".claude", "skills")
	if within(p, transcript.JoinPath(library, "skills")) {
		allowed = transcript.JoinPath(library, "skills")
	}
	p, err = canonicalizeWithin(p, allowed)
	if err != nil {
		return "", false
	}
	s, err := prefixFile(p, cap)
	return s, err == nil
}

// ReadDir on the open directory retains native iteration order, including before
// the source's first-500 discovery bound (os.ReadDir would sort first).
func directoryEntries(path string, n int) []os.DirEntry {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	entries, _ := f.ReadDir(n)
	return entries
}
func skillCatalog(root, library string) []namedText {
	names := map[string]bool{}
	for _, base := range []string{transcript.JoinPath(library, "skills"), transcript.JoinPath(root, ".claude", "skills")} {
		for _, entry := range directoryEntries(base, 500) {
			if utf8.ValidString(entry.Name()) {
				names[entry.Name()] = true
			}
		}
	}
	ordered := make([]string, 0, len(names))
	for name := range names {
		ordered = append(ordered, name)
	}
	sort.Strings(ordered)
	var out []namedText
	for _, name := range ordered {
		content, ok := readSkill(root, library, name, 4096)
		if !ok {
			continue
		}
		description := ""
		for _, line := range strings.Split(content, "\n") {
			if strings.HasPrefix(line, "description:") {
				description = capChars(strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "description:")), "\"'"), 160)
				break
			}
		}
		out = append(out, namedText{name, description})
		if len(out) >= 100 {
			break
		}
	}
	return out
}
func readCandidateSkills(root, library string, used []string) []namedText {
	var out []namedText
	seen := map[string]bool{}
	for _, name := range used {
		if len(out) >= 16 {
			break
		}
		if seen[name] {
			continue
		}
		if content, ok := readSkill(root, library, name, 8000); ok {
			out = append(out, namedText{name, content})
			seen[name] = true
		}
	}
	return out
}
func readMemory(root, home string) []namedText {
	dir := transcript.JoinPath(projectDir(root, home), "memory")
	f, err := os.Open(dir)
	if err != nil {
		return nil
	}
	defer f.Close()
	var out []namedText
	for {
		entries, readErr := f.ReadDir(1)
		for _, entry := range entries {
			name := entry.Name()
			path := transcript.JoinPath(dir, name)
			if filepath.Ext(name) == ".md" && utf8.ValidString(name) {
				if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
					if s, err := prefixFile(path, 8000); err == nil {
						out = append(out, namedText{name, capBytes(s, 8000)})
					}
				}
			}
			if len(out) >= 20 {
				return out
			}
		}
		if readErr != nil {
			return out
		}
	}
}

func internalError(detail string) error { return core.Error{Kind: core.Internal, Detail: detail} }
func readEditTarget(path string) (*string, error) {
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, internalError(fmt.Sprintf("read %s: %v", path, err))
	}
	if !utf8.Valid(b) {
		return nil, internalError(fmt.Sprintf("read %s: stream did not contain valid UTF-8", path))
	}
	s := string(b)
	return &s, nil
}
func equalSnapshot(a, b *string) bool {
	return a == nil && b == nil || a != nil && b != nil && *a == *b
}
func safeAutoApply(path string, edit ProposedEdit, expected *string) (bool, error) {
	target, err := canonicalizeWithin(path, allowedRootFor(path))
	if err != nil {
		return false, err
	}
	current, err := readEditTarget(target)
	if err != nil {
		return false, err
	}
	if !equalSnapshot(current, expected) {
		return false, nil
	}
	if edit.Kind == Remove {
		if current != nil {
			if err = writeBackup(target, *current); err != nil {
				return false, err
			}
		}
		if err = os.Remove(target); err != nil && !os.IsNotExist(err) {
			return false, internalError(fmt.Sprintf("remove %s: %v", target, err))
		}
		return true, nil
	}
	err = backupAndReplace(target, current, edit.Patch.After)
	return err == nil, err
}
func writeBackup(target, prev string) error {
	parent := transcript.ParentPath(target)
	if parent == nil {
		return internalError(fmt.Sprintf("no parent dir for %s", target))
	}
	backup := transcript.JoinPath(*parent, "."+filepath.Base(target)+".bak-"+time.Now().UTC().Format("20060102T150405.000000"))
	if err := os.WriteFile(backup, []byte(prev), 0666); err != nil {
		return internalError(fmt.Sprintf("write backup %s: %v", backup, err))
	}
	return nil
}
func backupAndReplace(target string, prev *string, content string) error {
	if p, err := filepath.EvalSymlinks(target); err == nil {
		target = p
	}
	if prev != nil {
		if err := writeBackup(target, *prev); err != nil {
			return err
		}
	}
	parent := transcript.ParentPath(target)
	if parent == nil {
		return internalError(fmt.Sprintf("no parent dir for %s", target))
	}
	tmp := transcript.JoinPath(*parent, fmt.Sprintf(".%s.otto-tmp-%d", filepath.Base(target), time.Now().UnixNano()))
	if err := os.WriteFile(tmp, []byte(content), 0666); err != nil {
		return internalError(fmt.Sprintf("write temp %s: %v", tmp, err))
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return internalError(fmt.Sprintf("rename into %s: %v", target, err))
	}
	return nil
}
