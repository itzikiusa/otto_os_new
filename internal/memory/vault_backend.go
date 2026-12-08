package memory

import (
	"fmt"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func vaultIO(e error) error {
	if e == nil {
		return nil
	}
	return core.Error{Kind: core.Internal, Detail: "vault io: " + e.Error()}
}
func vaultSlug(s string) string {
	var b strings.Builder
	n := 0
	dash := false
	for _, c := range s {
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c >= 'a' && c <= 'z' || c >= '0' && c <= '9' {
			b.WriteRune(c)
			n++
			dash = false
		} else if !dash {
			b.WriteByte('-')
			dash = true
		}
		if n >= 40 {
			break
		}
	}
	return strings.Trim(b.String(), "-")
}
func ToMarkdown(m *Memory, links []string) string {
	var b strings.Builder
	b.WriteString("---\n")
	fmt.Fprintf(&b, "id: %s\nkind: %s\ncollection: %s\nscope: %s\nsource_kind: %s\n", m.ID, m.Kind, m.Collection, m.Scope, m.SourceKind)
	if m.SourceRef != nil {
		fmt.Fprintf(&b, "source_ref: %s\n", *m.SourceRef)
	}
	fmt.Fprintf(&b, "visibility: %s\ntags: [%s]\ntitle: %s\n---\n\n", m.Visibility, strings.Join(m.Tags, ", "), m.Title)
	if len(links) > 0 {
		for i, l := range links {
			if i > 0 {
				b.WriteByte(' ')
			}
			fmt.Fprintf(&b, "[[%s]]", l)
		}
		b.WriteString("\n\n")
	}
	b.WriteString(m.Body)
	b.WriteByte('\n')
	return b.String()
}
func ParseToNew(content string) *NewMemory {
	if !strings.HasPrefix(content, "---") {
		return nil
	}
	rest := content[3:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return nil
	}
	n := DefaultNewMemory()
	n.Kind = "fact"
	n.Scope = Workspace
	n.SourceKind = "manual"
	n.Title = "note"
	for _, line := range strings.Split(rest[:end], "\n") {
		key, value, ok := strings.Cut(strings.TrimSpace(line), ":")
		if !ok {
			continue
		}
		value = strings.TrimSpace(value)
		switch strings.TrimSpace(key) {
		case "kind":
			n.Kind = value
		case "collection":
			n.Collection = value
		case "scope":
			switch Scope(value) {
			case Story, Entity:
				n.Scope = Scope(value)
			default:
				n.Scope = Workspace
			}
		case "source_kind":
			n.SourceKind = value
		case "source_ref":
			if value != "" {
				v := value
				n.SourceRef = &v
			}
		case "visibility":
			n.Visibility = value
		case "title":
			n.Title = value
		case "tags":
			n.Tags = []string{}
			inner := strings.TrimRight(strings.TrimLeft(value, "["), "]")
			for _, tag := range strings.Split(inner, ",") {
				if tag = strings.TrimSpace(tag); tag != "" {
					n.Tags = append(n.Tags, tag)
				}
			}
		}
	}
	lines := strings.Split(strings.ReplaceAll(rest[end+4:], "\r\n", "\n"), "\n")
	i := 0
	for i < len(lines) && strings.TrimSpace(lines[i]) == "" {
		i++
	}
	for i < len(lines) {
		s := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(s, "[[") || !strings.HasSuffix(s, "]]") {
			break
		}
		i++
	}
	n.Body = strings.TrimSpace(strings.Join(lines[i:], "\n"))
	if n.Body == "" {
		return nil
	}
	return &n
}

type VaultWriter struct{ root string }

func NewVaultWriter(root string) *VaultWriter        { return &VaultWriter{root: root} }
func (v *VaultWriter) WorkspaceDir(ws string) string { return filepath.Join(v.root, ws) }
func (v *VaultWriter) NotePath(ws string, m *Memory) string {
	id := m.ID
	if len(id) > 8 {
		id = id[len(id)-8:]
	}
	return filepath.Join(v.WorkspaceDir(ws), vaultSlug(m.Title)+"-"+id+".md")
}
func (v *VaultWriter) Write(ws string, m *Memory, links []string) (string, error) {
	return v.writeAtomic(ws, m, links, false)
}
func (v *VaultWriter) WriteMissing(ws string, m *Memory, links []string) (string, error) {
	return v.writeAtomic(ws, m, links, true)
}
func existingVaultExport(path string) (bool, error) {
	info, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	if info.Mode().IsRegular() {
		return true, nil
	}
	return false, fmt.Errorf("vault export destination is not a regular file")
}
func (v *VaultWriter) writeAtomic(ws string, m *Memory, links []string, missing bool) (string, error) {
	dir := v.WorkspaceDir(ws)
	if e := os.MkdirAll(dir, 0777); e != nil {
		return "", vaultIO(e)
	}
	path := v.NotePath(ws, m)
	if missing {
		exists, e := existingVaultExport(path)
		if e != nil {
			return "", vaultIO(e)
		}
		if exists {
			return path, nil
		}
	}
	temp := filepath.Join(dir, ".otto-export-"+core.NewID())
	f, e := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return "", vaultIO(e)
	}
	defer os.Remove(temp)
	_, e = f.WriteString(ToMarkdown(m, links))
	if e == nil {
		e = f.Sync()
	}
	closeErr := f.Close()
	if e == nil {
		e = closeErr
	}
	if e != nil {
		return "", vaultIO(e)
	}
	if missing {
		e = os.Link(temp, path)
		if os.IsExist(e) {
			var exists bool
			exists, e = existingVaultExport(path)
			if e == nil && !exists {
				e = os.ErrExist
			}
		}
	} else {
		e = os.Rename(temp, path)
	}
	if e != nil {
		return "", vaultIO(e)
	}
	d, e := os.Open(dir)
	if e != nil {
		return "", vaultIO(e)
	}
	e = d.Sync()
	ce := d.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return "", vaultIO(e)
	}
	return path, nil
}
func ReadDirNotes(dir string) ([]NewMemory, error) {
	d, e := os.Open(dir)
	if e != nil {
		return nil, vaultIO(e)
	}
	defer d.Close()
	entries, e := d.ReadDir(-1)
	if e != nil {
		return nil, vaultIO(e)
	}
	out := []NewMemory{}
	for _, entry := range entries {
		if entry.Name() == ".md" || filepath.Ext(entry.Name()) != ".md" {
			continue
		}
		b, e := os.ReadFile(filepath.Join(dir, entry.Name()))
		if e != nil {
			return nil, vaultIO(e)
		}
		if !utf8.Valid(b) {
			return nil, vaultIO(fmt.Errorf("stream did not contain valid UTF-8"))
		}
		if n := ParseToNew(string(b)); n != nil {
			out = append(out, *n)
		}
	}
	return out, nil
}
