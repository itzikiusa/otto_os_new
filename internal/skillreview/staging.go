package skillreview

import (
	"io"
	"os"
	"otto/internal/contextengine"
	"otto/internal/core"
	"otto/internal/skills"
	"otto/internal/transcript"
	"strings"
)

func isIgnored(name string) bool {
	switch name {
	case ".git", ".DS_Store", ".mcp.json", ".env", "node_modules", "__pycache__":
		return true
	}
	return strings.HasPrefix(name, ".env.")
}
func copySkillTree(from, to string) error {
	if e := os.MkdirAll(to, 0777); e != nil {
		return e
	}
	entries, e := os.ReadDir(from)
	if e != nil {
		return e
	}
	for _, entry := range entries {
		if isIgnored(entry.Name()) {
			continue
		}
		src, dst := transcript.JoinPath(from, entry.Name()), transcript.JoinPath(to, entry.Name())
		info, e := entry.Info()
		if e != nil {
			return e
		}
		if info.IsDir() {
			if e = copySkillTree(src, dst); e != nil {
				return e
			}
		} else if info.Mode().IsRegular() {
			in, e := os.Open(src)
			if e != nil {
				return e
			}
			out, e := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, info.Mode().Perm())
			if e != nil {
				in.Close()
				return e
			}
			_, e = io.Copy(out, in)
			ce := out.Close()
			in.Close()
			if e != nil {
				return e
			}
			if ce != nil {
				return ce
			}
		}
	}
	return nil
}
func pruneIgnored(dir string) {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return
	}
	for _, entry := range entries {
		p := transcript.JoinPath(dir, entry.Name())
		if isIgnored(entry.Name()) {
			if entry.IsDir() {
				_ = os.RemoveAll(p)
			} else {
				_ = os.Remove(p)
			}
		} else if entry.IsDir() {
			pruneIgnored(p)
		}
	}
}

// PackageRoots captures provider-global directories and the same actual library;
// it never discovers or opens the caller's live profile implicitly.
type PackageRoots struct {
	Library                  *contextengine.Library
	Home, CodexHome, TempDir string
}
type Staged struct {
	Path string
	root string
}

func (s *Staged) Close() error {
	if s == nil {
		return nil
	}
	return os.RemoveAll(s.root)
}
func safeComponent(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00")
}
func providerSkillName(s string) bool {
	if !safeComponent(s) {
		return false
	}
	for _, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}
func (p PackageRoots) EditableDir(name, source string) (string, error) {
	if !safeComponent(name) {
		return "", core.Error{Kind: core.Invalid, Detail: "unsafe skill name"}
	}
	if source == "bundled" {
		return "", core.Error{Kind: core.Invalid, Detail: "bundled skills are read-only — install the skill to the library first"}
	}
	var dir string
	var ok bool
	switch source {
	case "claude", "codex", "agy":
		if !providerSkillName(name) || p.Home == "" {
			return "", core.Error{Kind: core.Invalid, Detail: "unsafe skill name"}
		}
		root, exists := contextengine.ProviderSkillRoot(p.Home, p.CodexHome, source)
		if !exists {
			return "", core.Error{Kind: core.Invalid, Detail: "unsafe skill name"}
		}
		dir = transcript.JoinPath(root, name)
	default:
		if p.Library != nil {
			dir, ok = p.Library.SkillDir(name)
		}
		if !ok {
			return "", core.Error{Kind: core.Invalid, Detail: "unsafe skill name"}
		}
	}
	if _, e := os.Stat(transcript.JoinPath(dir, "SKILL.md")); e != nil {
		return "", core.Error{Kind: core.NotFound, Detail: "skill '" + source + "/" + name + "'"}
	}
	return dir, nil
}
func (p PackageRoots) Stage(name, source string) (*Staged, error) {
	if !safeComponent(name) {
		return nil, core.Error{Kind: core.Invalid, Detail: "unsafe skill name"}
	}
	root, e := os.MkdirTemp(p.TempDir, "otto-skillreview-")
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "stage skill: " + e.Error()}
	}
	s := &Staged{Path: transcript.JoinPath(root, name), root: root}
	fail := func(e error) (*Staged, error) { _ = s.Close(); return nil, e }
	if source == "bundled" {
		s.Path = transcript.JoinPath(transcript.JoinPath(root, "skills"), name)
		ok, e := skills.CopyBundledInto(name, s.Path)
		if e != nil {
			return fail(core.Error{Kind: core.Internal, Detail: "stage bundled skill: " + e.Error()})
		}
		if !ok {
			return fail(core.Error{Kind: core.NotFound, Detail: "bundled skill '" + name + "'"})
		}
		pruneIgnored(s.Path)
	} else {
		src, e := p.EditableDir(name, source)
		if e != nil {
			return fail(e)
		}
		if e = copySkillTree(src, s.Path); e != nil {
			return fail(core.Error{Kind: core.Internal, Detail: "stage skill copy: " + e.Error()})
		}
	}
	return s, nil
}
