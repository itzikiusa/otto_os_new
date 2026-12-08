package review

import (
	"io"
	"os"
	"otto/internal/skills"
	"otto/internal/transcript"
)

// Source shared review bundle is refreshed from whole packages. Ordinary
// source symlink traversal stays unchanged; destination cleanup uses Lstat.
func (r *Runtime) stageSkills() *string {
	base := transcript.JoinPath(r.o.Home, ".otto", "context")
	if r.o.Home == "" {
		base = transcript.JoinPath(r.o.TempDir, "otto", "context")
	}
	bundle := transcript.JoinPath(base, "review-skills")
	staged := false
	seen := map[string]bool{}
	for _, skill := range r.o.Library.ListSkills() {
		name := skill.Name
		if !safePackageName(name) || seen[name] {
			continue
		}
		seen[name] = true
		source := ""
		if md, ok := r.o.Library.SkillPath(name); ok {
			if parent := transcript.ParentPath(md); parent != nil {
				if info, e := os.Stat(*parent); e == nil && info.IsDir() {
					source = *parent
				}
			}
		}
		if source == "" && r.o.Home != "" {
			candidate := transcript.JoinPath(r.o.Home, ".claude", "skills", name)
			if info, e := os.Stat(candidate); e == nil && info.IsDir() {
				source = candidate
			}
		}
		neutral := transcript.JoinPath(bundle, "skills", name)
		claude := transcript.JoinPath(bundle, ".claude", "skills", name)
		if removeStagedPackage(neutral) != nil {
			continue
		}
		var copied bool
		var e error
		if source != "" {
			e = copySkillPackage(source, neutral)
			copied = e == nil
		} else {
			copied, e = skills.CopyBundledInto(name, neutral)
		}
		if e != nil || !copied {
			_ = removeStagedPackage(neutral)
			continue
		}
		if removeStagedPackage(claude) != nil {
			_ = removeStagedPackage(neutral)
			continue
		}
		if e = copySkillPackage(neutral, claude); e != nil {
			_ = removeStagedPackage(neutral)
			_ = removeStagedPackage(claude)
			continue
		}
		staged = true
	}
	if staged {
		return &bundle
	}
	return nil
}
func safePackageName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, c := range name {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func removeStagedPackage(path string) error {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return nil
	}
	if e != nil {
		return e
	}
	if info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
		return os.RemoveAll(path)
	}
	return os.Remove(path)
}
func copySkillPackage(source, dest string) error {
	if e := os.MkdirAll(dest, 0777); e != nil {
		return e
	}
	entries, e := os.ReadDir(source)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if entry.Name() == ".git" || entry.Name() == "node_modules" || entry.Name() == "target" {
			continue
		}
		from, to := transcript.JoinPath(source, entry.Name()), transcript.JoinPath(dest, entry.Name())
		info, e := os.Stat(from)
		if e != nil {
			return e
		}
		if info.IsDir() {
			if e = copySkillPackage(from, to); e != nil {
				return e
			}
		} else {
			in, e := os.Open(from)
			if e != nil {
				return e
			}
			out, e := os.OpenFile(to, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode().Perm())
			if e != nil {
				in.Close()
				return e
			}
			_, copyErr := io.Copy(out, in)
			inErr := in.Close()
			outErr := out.Close()
			if copyErr != nil {
				return copyErr
			}
			if inErr != nil {
				return inErr
			}
			if outErr != nil {
				return outErr
			}
			if e = os.Chmod(to, info.Mode().Perm()); e != nil {
				return e
			}
		}
	}
	return nil
}
