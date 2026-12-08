package improve

import (
	"fmt"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"strings"
)

func safeSegment(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func projectDir(root, home string) string {
	return transcript.JoinPath(transcript.DefaultClaudeRoot(home), transcript.EncodeCWD(root))
}
func resolveTarget(root string, target Target, ref, library, home string) (string, error) {
	switch target {
	case Skill:
		if !safeSegment(ref) {
			return "", invalid(fmt.Sprintf("unsafe skill ref '%s'", ref))
		}
		p := transcript.JoinPath(library, "skills", ref, "SKILL.md")
		if library != "" {
			if _, err := os.Stat(p); err == nil {
				return p, nil
			}
		}
		return transcript.JoinPath(root, ".claude", "skills", ref, "SKILL.md"), nil
	case Memory:
		base := ref
		for strings.HasSuffix(base, ".md") {
			base = strings.TrimSuffix(base, ".md")
		}
		if !strings.HasSuffix(ref, ".md") || !safeSegment(base) {
			return "", invalid(fmt.Sprintf("unsafe memory ref '%s'", ref))
		}
		return transcript.JoinPath(projectDir(root, home), "memory", ref), nil
	}
	return "", invalid("unknown improvement target")
}
func within(path, root string) bool { return transcript.PathStartsWith(path, root) }
func allowedRootFor(path string) string {
	if parent := transcript.ParentPath(path); parent != nil {
		return *parent
	}
	return path
}
func canonicalizeWithin(path, root string) (string, error) {
	if p, err := filepath.EvalSymlinks(root); err == nil {
		root = p
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil {
		parentPath := transcript.ParentPath(path)
		if parentPath == nil {
			return "", internalError(fmt.Sprintf("no parent for %s", path))
		}
		parent := *parentPath
		if p, err := filepath.EvalSymlinks(parent); err == nil {
			parent = p
		}
		resolved = transcript.JoinPath(parent, filepath.Base(path))
	}
	if !within(resolved, root) {
		return "", invalid(fmt.Sprintf("resolved path %s escapes allowed root %s", resolved, root))
	}
	return resolved, nil
}
