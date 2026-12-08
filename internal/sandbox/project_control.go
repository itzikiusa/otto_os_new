package sandbox

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// IsProjectControlPath applies the shared sandbox project protections to a
// canonical local path, including Git metadata and newer IDE provider paths.
func IsProjectControlPath(path string) bool {
	parts := strings.FieldsFunc(strings.ToLower(filepath.ToSlash(path)), func(r rune) bool { return r == '/' })
	if len(parts) == 0 {
		return false
	}
	last := parts[len(parts)-1]
	if slices.Contains(parts, ".git") || last == ".gitattributes" || last == ".gitmodules" {
		return true
	}
	for _, literal := range projectDenyWriteLiteral {
		pattern := strings.Split(strings.ToLower(literal), "/")
		if len(parts) >= len(pattern) && slices.Equal(parts[len(parts)-len(pattern):], pattern) {
			return true
		}
	}
	if last == "opencode.json" || last == "opencode.jsonc" {
		return true
	}
	for _, subpath := range projectDenyWriteSubpath {
		pattern := strings.Split(strings.ToLower(subpath), "/")
		for i := 0; i+len(pattern) <= len(parts); i++ {
			if slices.Equal(parts[i:i+len(pattern)], pattern) {
				return true
			}
		}
	}
	for _, component := range []string{".agents", ".agent", ".grok", ".opencode", ".pi", ".muse"} {
		if slices.Contains(parts, component) {
			return true
		}
	}
	for i := 0; i+1 < len(parts); i++ {
		if parts[i] == ".claude" && parts[i+1] == "plugins" {
			return true
		}
	}
	for parent := filepath.Dir(path); parent != "."; parent = filepath.Dir(parent) {
		head, headErr := os.Stat(filepath.Join(parent, "HEAD"))
		objects, objectsErr := os.Stat(filepath.Join(parent, "objects"))
		refs, refsErr := os.Stat(filepath.Join(parent, "refs"))
		if headErr == nil && head.Mode().IsRegular() && objectsErr == nil && objects.IsDir() && refsErr == nil && refs.IsDir() {
			return true
		}
		if parent == filepath.Dir(parent) {
			break
		}
	}
	return false
}
