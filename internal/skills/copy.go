package skills

import (
	"fmt"
	"io/fs"
	"os"
	"otto/internal/transcript"
	"path"
)

// CopyBundledInto copies the complete source compiled package, including support
// files. It never replaces a destination or resolves outside the embedded tree;
// callers own prior staging cleanup. This is source copy_bundled_into, separate
// from body lookup (which also has an earlier product-only lookup tier).
func CopyBundledInto(name, dest string) (bool, error) {
	if name == "" || name == "." || name == ".." {
		return false, nil
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false, nil
		}
	}
	categories, e := fs.ReadDir(bundled, "_assets/skills")
	if e != nil {
		return false, e
	}
	source := ""
	for _, category := range categories {
		if !category.IsDir() {
			continue
		}
		candidate := "_assets/skills/" + category.Name() + "/" + name
		if info, e := fs.Stat(bundled, candidate); e == nil && info.IsDir() {
			source = candidate
			break
		}
	}
	if source == "" {
		return false, nil
	}
	if info, e := os.Lstat(dest); e == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			return false, fmt.Errorf("skill destination is a symlink: %s: %w", dest, os.ErrInvalid)
		}
		return false, fmt.Errorf("skill destination already exists: %s: %w", dest, os.ErrExist)
	} else if !os.IsNotExist(e) {
		return false, e
	}
	return true, copyEmbeddedSkill(source, dest)
}
func copyEmbeddedSkill(source, dest string) error {
	if e := os.MkdirAll(dest, 0777); e != nil {
		return e
	}
	entries, e := fs.ReadDir(bundled, source)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		b, e := fs.ReadFile(bundled, source+"/"+entry.Name())
		if e != nil {
			return e
		}
		out := transcript.JoinPath(dest, entry.Name())
		if e = os.WriteFile(out, b, 0666); e != nil {
			return e
		}
		if path.Ext(entry.Name()) == ".sh" {
			if e = os.Chmod(out, 0755); e != nil {
				return e
			}
		}
	}
	for _, entry := range entries {
		if entry.IsDir() {
			if e = copyEmbeddedSkill(source+"/"+entry.Name(), transcript.JoinPath(dest, entry.Name())); e != nil {
				return e
			}
		}
	}
	return nil
}
