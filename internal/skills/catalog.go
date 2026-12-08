package skills

import (
	"io/fs"
	"os"
	"otto/internal/transcript"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

// BundledSkill is metadata from the existing compiled asset tree, not a second
// catalog or filesystem store.
type BundledSkill struct {
	Name, Category string
	Version        uint32
	Description    string
}

func skillLines(s string) []string {
	if s == "" {
		return nil
	}
	a := strings.Split(s, "\n")
	if a[len(a)-1] == "" {
		a = a[:len(a)-1]
	}
	for i := range a {
		if i < len(a)-1 || strings.HasSuffix(s, "\n") {
			a[i] = strings.TrimSuffix(a[i], "\r")
		}
	}
	return a
}
func frontmatterValue(body, key string) *string {
	lines := skillLines(body)
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return nil
	}
	for _, line := range lines[1:] {
		t := strings.TrimSpace(line)
		if t == "---" {
			return nil
		}
		if rest, ok := strings.CutPrefix(t, key+":"); ok {
			v := strings.Trim(strings.TrimSpace(rest), "\"'")
			return &v
		}
	}
	return nil
}
func frontmatterVersion(body string) *uint32 {
	v := frontmatterValue(body, "version")
	if v == nil {
		return nil
	}
	major := strings.SplitN(*v, ".", 2)[0]
	major = strings.TrimPrefix(major, "+")
	n, e := strconv.ParseUint(major, 10, 32)
	if e != nil {
		return nil
	}
	out := uint32(n)
	return &out
}
func bundledDir(name string) (string, string, bool) {
	cats, e := fs.ReadDir(bundled, "_assets/skills")
	if e != nil {
		return "", "", false
	}
	for _, cat := range cats {
		if !cat.IsDir() {
			continue
		}
		p := "_assets/skills/" + cat.Name()
		entries, e := fs.ReadDir(bundled, p)
		if e != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() && entry.Name() == name {
				return p + "/" + name, cat.Name(), true
			}
		}
	}
	return "", "", false
}
func bundledMeta(dir, category, name string) *BundledSkill {
	raw, e := bundled.ReadFile(dir + "/SKILL.md")
	if e != nil {
		return nil
	}
	body := ""
	if utf8.Valid(raw) {
		body = string(raw)
	}
	meta := &BundledSkill{Name: name, Category: category, Version: 1}
	if v := frontmatterValue(body, "category"); v != nil {
		meta.Category = *v
	}
	if v := frontmatterValue(body, "description"); v != nil {
		meta.Description = *v
	}
	if v := frontmatterVersion(body); v != nil {
		meta.Version = *v
	}
	return meta
}
func ListBundled() []BundledSkill {
	out := []BundledSkill{}
	cats, e := fs.ReadDir(bundled, "_assets/skills")
	if e != nil {
		return out
	}
	for _, cat := range cats {
		if !cat.IsDir() {
			continue
		}
		p := "_assets/skills/" + cat.Name()
		entries, e := fs.ReadDir(bundled, p)
		if e != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				if m := bundledMeta(p+"/"+entry.Name(), cat.Name(), entry.Name()); m != nil {
					out = append(out, *m)
				}
			}
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Category != out[j].Category {
			return out[i].Category < out[j].Category
		}
		return out[i].Name < out[j].Name
	})
	return out
}
func BundledVersion(name string) *uint32 {
	dir, cat, ok := bundledDir(name)
	if !ok {
		return nil
	}
	m := bundledMeta(dir, cat, name)
	if m == nil {
		return nil
	}
	return &m.Version
}

// InstalledVersion is source read-only drift observation. Missing/invalid UTF-8
// files are absent; an installed file without a parseable version defaults to1.
func InstalledVersion(libraryRoot, name string) *uint32 {
	if name == "" || name == "." || name == ".." || strings.ContainsAny(name, "/\\\x00") {
		return nil
	}
	raw, e := os.ReadFile(transcript.JoinPath(libraryRoot, "skills", name, "SKILL.md"))
	if e != nil || !utf8.Valid(raw) {
		return nil
	}
	if v := frontmatterVersion(string(raw)); v != nil {
		return v
	}
	one := uint32(1)
	return &one
}

// BundledTree exposes a read-only view of the already compiled FS. It permits
// the installer to retain binary bytes and files-first traversal semantics.
func BundledTree(name string) (fs.FS, bool) {
	p, _, ok := bundledDir(name)
	if !ok {
		return nil, false
	}
	sub, e := fs.Sub(bundled, p)
	return sub, e == nil
}
func BundledFiles(name string) []string {
	out := []string{}
	tree, ok := BundledTree(name)
	if !ok {
		return out
	}
	_ = fs.WalkDir(tree, ".", func(p string, d fs.DirEntry, e error) error {
		if e == nil && !d.IsDir() {
			out = append(out, p)
		}
		return nil
	})
	sort.Strings(out)
	return out
}
