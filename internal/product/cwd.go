package product

import (
	"os"
	"otto/internal/rustdebug"
	"otto/internal/rustutf8"
	"path/filepath"
	"strings"
)

// ValidateAgentCWD ports source service.rs validate_agent_cwd. Home and tempDir
// are captured trusted host facts, never request fields or process-env writes.
// Workspace membership is a separate HTTP gate. A real .git marker is sufficient
// in source even outside the workspace; this does not add stronger confinement.
func ValidateAgentCWD(cwd string, workspaceRoot *string, home, tempDir string) (string, error) {
	bad := func(why string) (string, error) { return "", invalid("cwd " + rustdebug.Quote(cwd) + ": " + why) }
	expanded := expandAgentTilde(strings.TrimSpace(cwd), home)
	canon, e := canonicalAgentPath(expanded)
	if e != nil {
		return bad("not an existing folder")
	}
	info, e := os.Stat(canon)
	if e != nil || !info.IsDir() {
		return bad("not a folder")
	}
	if filepath.Dir(canon) == canon {
		return bad("the filesystem root is not allowed")
	}
	canonOf := func(p string) string {
		if c, e := canonicalAgentPath(p); e == nil {
			return c
		}
		return p
	}
	if home != "" && agentPathWithin(canonOf(home), canon) {
		return bad("your home folder (or above it) is not allowed — pick a project folder")
	}
	under := func(root string) bool { r := canonOf(root); return filepath.Dir(r) != r && agentPathWithin(canon, r) }
	if workspaceRoot != nil {
		root := strings.TrimSpace(*workspaceRoot)
		if root != "" && under(expandAgentTilde(root, home)) {
			return rustutf8.Lossy([]byte(canon)), nil
		}
	}
	if under(tempDir) {
		return rustutf8.Lossy([]byte(canon)), nil
	}
	if _, e := os.Stat(filepath.Join(canon, ".git")); e == nil {
		return rustutf8.Lossy([]byte(canon)), nil
	}
	return bad("must be inside the workspace folder or a git checkout")
}
func canonicalAgentPath(p string) (string, error) {
	v, e := filepath.EvalSymlinks(p)
	if e != nil {
		return "", e
	}
	return filepath.Abs(v)
}
func expandAgentTilde(p, home string) string {
	if home == "" {
		return p
	}
	if p == "~" {
		return home
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		return strings.TrimRight(home, "/") + "/" + rest
	}
	return p
}
func agentPathWithin(path, root string) bool {
	rel, e := filepath.Rel(root, path)
	return e == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}
