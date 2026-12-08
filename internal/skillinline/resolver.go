// Package skillinline resolves the actual source prompt-time skill text.
// This is independent of process-time context provision and never installs skills.
package skillinline

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"otto/internal/contextengine"
	"otto/internal/skills"
)

type Resolver struct {
	library *contextengine.Library
	home    string
}

func New(library *contextengine.Library, home string) (*Resolver, error) {
	if library == nil {
		return nil, errors.New("skill-inline resolution requires context library")
	}
	return &Resolver{library: library, home: home}, nil
}

func safeComponent(name string) bool {
	return name != "" && name != "." && name != ".." && !strings.ContainsAny(name, "/\\\x00")
}
func text(path string) (string, bool) {
	raw, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(raw) {
		return "", false
	}
	return string(raw), true
}

func (r *Resolver) Resolve(name string) string {
	if !safeComponent(name) {
		return ""
	}
	if skill := r.library.GetSkill(name); skill != nil {
		out := skill.Body
		if md, ok := r.library.SkillPath(name); ok {
			entries, _ := os.ReadDir(filepath.Join(filepath.Dir(md), "references"))
			for _, entry := range entries {
				if filepath.Ext(entry.Name()) != ".md" {
					continue
				}
				if content, ok := text(filepath.Join(filepath.Dir(md), "references", entry.Name())); ok {
					out += "\n\n---\n\n# Reference: " + entry.Name() + "\n\n" + content
				}
			}
		}
		return out
	}
	if body, ok := skills.ProductBody(name); ok {
		return body
	}
	if body, ok := skills.BundledBody(name); ok {
		return body
	}
	if !strings.Contains(name, "..") && r.home != "" {
		if body, ok := text(filepath.Join(r.home, ".claude", "skills", name, "SKILL.md")); ok {
			return body
		}
	}
	return ""
}

func Compose(skill, base string) string {
	if skill == "" {
		return base
	}
	return skill + "\n\n---\n\n" + base
}
