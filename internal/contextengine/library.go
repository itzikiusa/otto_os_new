// Package contextengine ports the source file-backed context library and shared
// preview/provision plan. Runtime roots and environment are explicit inputs.
package contextengine

import (
	"archive/zip"
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"otto/internal/transcript"
	"otto/internal/workspacehttp"
)

const maxSkillFileBytes = 2 * 1024 * 1024
const maxSkillImportBytes = 16 * 1024 * 1024

type Skill struct {
	Name        string `json:"name"`
	Category    string `json:"category"`
	Version     uint32 `json:"version"`
	Description string `json:"description"`
	Body        string `json:"body"`
}
type Entry struct {
	Name string `json:"name"`
	Body string `json:"body"`
}
type SkillFile struct {
	Path   string `json:"path"`
	Size   uint64 `json:"size"`
	Binary bool   `json:"binary"`
}
type cachedSkill struct {
	stamp time.Time
	size  int64
	skill Skill
}
type Library struct {
	Root        string
	mu          sync.Mutex
	skillWrites sync.Mutex
	cache       map[string]cachedSkill
}

func NewLibrary(root string) *Library { return &Library{Root: root, cache: map[string]cachedSkill{}} }
func safeName(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	for _, r := range name {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_') {
			return false
		}
	}
	return true
}
func safeRel(rel string) bool {
	rel = strings.TrimSpace(rel)
	if rel == "" || strings.HasPrefix(rel, "/") {
		return false
	}
	for _, part := range strings.Split(rel, "/") {
		if part == "" || part == "." || part == ".." {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.') {
				return false
			}
		}
	}
	return true
}
func (l *Library) SkillDir(name string) (string, bool) {
	if !safeName(name) {
		return "", false
	}
	return transcript.JoinPath(l.Root, "skills", name), true
}
func (l *Library) SkillPath(name string) (string, bool) {
	dir, ok := l.SkillDir(name)
	return transcript.JoinPath(dir, "SKILL.md"), ok
}
func readText(path string) (string, bool) {
	raw, e := os.ReadFile(path)
	if e != nil || !utf8.Valid(raw) {
		return "", false
	}
	return string(raw), true
}
func (l *Library) evict(name string) { l.mu.Lock(); delete(l.cache, name); l.mu.Unlock() }
func (l *Library) GetSkill(name string) *Skill {
	path, ok := l.SkillPath(name)
	if !ok {
		return nil
	}
	info, e := os.Stat(path)
	if e != nil {
		l.evict(name)
		return nil
	}
	l.mu.Lock()
	cached, exists := l.cache[name]
	l.mu.Unlock()
	if exists && cached.stamp.Equal(info.ModTime()) && cached.size == info.Size() {
		s := cached.skill
		return &s
	}
	body, ok := readText(path)
	if !ok {
		return nil
	}
	version := uint64(1)
	if raw, ok := frontmatter(body, "version"); ok {
		if v, e := strconv.ParseUint(strings.TrimPrefix(raw, "+"), 10, 32); e == nil {
			version = v
		}
	}
	desc, _ := frontmatter(body, "description")
	category, _ := frontmatter(body, "category")
	s := Skill{Name: name, Category: category, Version: uint32(version), Description: desc, Body: body}
	l.mu.Lock()
	l.cache[name] = cachedSkill{info.ModTime(), info.Size(), s}
	l.mu.Unlock()
	return &s
}
func (l *Library) ListSkills() []Skill {
	out := []Skill{}
	entries, e := os.ReadDir(transcript.JoinPath(l.Root, "skills"))
	if e != nil {
		return out
	}
	for _, entry := range entries {
		if s := l.GetSkill(entry.Name()); s != nil {
			out = append(out, *s)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func frontmatter(body, key string) (string, bool) {
	lines := rustLines(body)
	if len(lines) == 0 || strings.TrimSpace(lines[0]) != "---" {
		return "", false
	}
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "---" {
			return "", false
		}
		if raw, ok := strings.CutPrefix(line, key+":"); ok {
			raw = strings.TrimSpace(raw)
			if len(raw) >= 2 && (raw[0] == '"' && raw[len(raw)-1] == '"' || raw[0] == '\'' && raw[len(raw)-1] == '\'') {
				raw = raw[1 : len(raw)-1]
			}
			return raw, true
		}
	}
	return "", false
}

// ErrInvalidData preserves source io::ErrorKind::InvalidData separately from
// InvalidInput: the library HTTP map_io taxonomy intentionally maps it to500.
var ErrInvalidData = errors.New("invalid data")

type libraryError struct {
	message string
	kind    error
}

func (e libraryError) Error() string { return e.message }
func (e libraryError) Unwrap() error { return e.kind }
func invalid(msg string) error       { return libraryError{msg, os.ErrInvalid} }
func invalidData(msg string) error   { return libraryError{msg, ErrInvalidData} }
func (l *Library) PutSkill(name, body string) error {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	return l.putSkill(name, body)
}

func (l *Library) putSkill(name, body string) error {
	path, ok := l.SkillPath(name)
	if !ok {
		return invalid("unsafe skill name")
	}
	if e := os.MkdirAll(filepath.Dir(path), 0777); e != nil {
		return e
	}
	if e := writeAtomic(path, []byte(body)); e != nil {
		return e
	}
	l.evict(name)
	return nil
}
func (l *Library) DeleteSkill(name string) error {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	if !safeName(name) {
		return invalid("unsafe skill name")
	}
	root, err := os.OpenRoot(l.Root)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer root.Close()
	dir := filepath.Join("skills", name)
	if _, err := root.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := moveSkillToBackup(root, name); err != nil {
		return err
	}
	l.evict(name)
	PruneSkillBackups(root, name, SkillBackupsKept)
	return nil
}
func (l *Library) CreateSkill(name, category, description string, body *string) error {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	dir, ok := l.SkillDir(name)
	if !ok {
		return invalid("unsafe skill name")
	}
	if _, e := os.Stat(transcript.JoinPath(dir, "SKILL.md")); e == nil {
		return &os.PathError{Op: "skill already exists", Path: dir, Err: os.ErrExist}
	}
	content := ""
	if body != nil && strings.TrimSpace(*body) != "" {
		content = *body
	} else {
		category = strings.TrimSpace(category)
		if category == "" {
			category = "development"
		}
		description = strings.TrimSpace(description)
		if description == "" {
			description = "What " + name + " does and when to use it."
		}
		content = fmt.Sprintf("---\ndescription: %s\ncategory: %s\nversion: 1\n---\n\n# %s\n\nDescribe the method here.\n", description, category, name)
	}
	return l.putSkill(name, content)
}
func (l *Library) filePath(name, rel string) (string, error) {
	root, ok := l.SkillDir(name)
	if !ok {
		return "", invalid("unsafe skill name")
	}
	if !safeRel(rel) {
		return "", invalid("unsafe path")
	}
	return transcript.JoinPath(root, rel), nil
}
func (l *Library) ReadSkillFile(name, rel string) (string, bool, bool) {
	path, e := l.filePath(name, rel)
	if e != nil {
		return "", false, false
	}
	raw, e := os.ReadFile(path)
	if e != nil {
		return "", false, false
	}
	content, binary := skillFilePreview(raw)
	return content, binary, true
}

// ReadSkillFileWithHash supplies the full-byte edit base and bounded preview.
func (l *Library) ReadSkillFileWithHash(name, rel string) (content string, binary bool, hash string, ok bool) {
	target, err := l.resolvedSkillFile(name, rel)
	if err != nil {
		return "", false, "", false
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		return "", false, "", false
	}
	hash = fmt.Sprintf("%x", sha256.Sum256(raw))
	content, binary = skillFilePreview(raw)
	return content, binary, hash, true
}

func skillFilePreview(raw []byte) (string, bool) {
	if len(raw) > maxSkillFileBytes {
		raw = raw[:maxSkillFileBytes]
	}
	return lossy(raw), isBinary(raw)
}

// SkillInventoryRoot returns a canonical skill directory. An installer
// may use a system alias for the Library root but a skill cannot be an alias.
func (l *Library) SkillInventoryRoot(name string) (string, bool) {
	if !safeName(name) {
		return "", false
	}
	base, err := filepath.EvalSymlinks(l.Root)
	if err != nil {
		return "", false
	}
	base, err = filepath.Abs(base)
	if err != nil {
		return "", false
	}
	root := filepath.Join(base, "skills", name)
	canonical, err := filepath.EvalSymlinks(root)
	return root, err == nil && canonical == root && utf8.ValidString(root)
}

func (l *Library) resolvedSkillFile(name, rel string) (string, error) {
	root, ok := l.SkillInventoryRoot(name)
	if !ok || !safeRel(rel) {
		return "", os.ErrNotExist
	}
	target, err := filepath.EvalSymlinks(filepath.Join(root, rel))
	if err != nil {
		return "", err
	}
	relative, err := filepath.Rel(root, target)
	if err != nil || !filepath.IsLocal(relative) || relative == "." {
		return "", os.ErrNotExist
	}
	info, err := os.Stat(target)
	if err != nil || !info.Mode().IsRegular() {
		return "", os.ErrNotExist
	}
	return target, nil
}
func isBinary(raw []byte) bool {
	if len(raw) > 8000 {
		raw = raw[:8000]
	}
	return bytes.IndexByte(raw, 0) >= 0
}
func (l *Library) ListSkillFiles(name string) []SkillFile {
	out := []SkillFile{}
	root, ok := l.SkillDir(name)
	if !ok {
		return out
	}
	var walk func(string)
	walk = func(dir string) {
		entries, e := os.ReadDir(dir)
		if e != nil {
			return
		}
		for _, entry := range entries {
			path := transcript.JoinPath(dir, entry.Name())
			if entry.IsDir() {
				walk(path)
			} else if entry.Type().IsRegular() {
				info, e := entry.Info()
				if e != nil {
					continue
				}
				f, e := os.Open(path)
				var head [512]byte
				n := 0
				if e == nil {
					n, _ = f.Read(head[:])
					f.Close()
				}
				rel, _ := filepath.Rel(root, path)
				out = append(out, SkillFile{filepath.ToSlash(rel), uint64(info.Size()), isBinary(head[:n])})
			}
		}
	}
	walk(root)
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}
func (l *Library) WriteSkillFile(name, rel, content string) error {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	path, err := l.filePath(name, rel)
	if err != nil {
		return err
	}
	return l.writeSkillFile(name, path, content)
}

// WriteSkillFileIf checks the base and publishes under the same lock as
// other skill mutations. A stale reply includes the current on-disk hash.
func (l *Library) WriteSkillFileIf(name, rel, content, base string) (bool, *string, error) {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	target, err := l.resolvedSkillFile(name, rel)
	if err != nil {
		return false, nil, nil
	}
	raw, err := os.ReadFile(target)
	if err != nil {
		return false, nil, nil
	}
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	if hash != base {
		return false, &hash, nil
	}
	err = l.writeSkillFile(name, target, content)
	return err == nil, nil, err
}

func (l *Library) writeSkillFile(name, path, content string) error {
	if len(content) > maxSkillFileBytes {
		return invalid("file too large")
	}
	if e := os.MkdirAll(filepath.Dir(path), 0777); e != nil {
		return e
	}
	if e := writeAtomic(path, []byte(content)); e != nil {
		return e
	}
	l.evict(name)
	return nil
}
func (l *Library) CreateSkillFile(name, rel, content string) error {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	path, e := l.filePath(name, rel)
	if e != nil {
		return e
	}
	if len(content) > maxSkillFileBytes {
		return invalid("file too large")
	}
	if e = os.MkdirAll(filepath.Dir(path), 0777); e != nil {
		return e
	}
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if e != nil {
		return e
	}
	_, e = f.WriteString(content)
	closeErr := f.Close()
	if e != nil {
		return e
	}
	if closeErr != nil {
		return closeErr
	}
	l.evict(name)
	return nil
}
func (l *Library) DeleteSkillFile(name, rel string) error {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	path, e := l.filePath(name, rel)
	if e != nil {
		return e
	}
	if filepath.Clean(strings.TrimSpace(rel)) == "SKILL.md" {
		return invalid("SKILL.md cannot be deleted")
	}
	if e = os.Remove(path); e != nil && !os.IsNotExist(e) {
		return e
	}
	l.evict(name)
	return nil
}

func (l *Library) listEntries(kind string) []Entry {
	out := []Entry{}
	entries, e := os.ReadDir(transcript.JoinPath(l.Root, kind))
	if e != nil {
		return out
	}
	for _, entry := range entries {
		name, ok := strings.CutSuffix(entry.Name(), ".md")
		if !ok || !safeName(name) {
			continue
		}
		if body, ok := readText(transcript.JoinPath(l.Root, kind, entry.Name())); ok {
			out = append(out, Entry{name, body})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
func (l *Library) getEntry(kind, name string) *Entry {
	if !safeName(name) {
		return nil
	}
	body, ok := readText(transcript.JoinPath(l.Root, kind, name+".md"))
	if !ok {
		return nil
	}
	return &Entry{name, body}
}
func (l *Library) putEntry(kind, name, body string) error {
	if !safeName(name) {
		return invalid("unsafe entry name")
	}
	dir := transcript.JoinPath(l.Root, kind)
	if e := os.MkdirAll(dir, 0777); e != nil {
		return e
	}
	return writeAtomic(transcript.JoinPath(dir, name+".md"), []byte(body))
}
func (l *Library) deleteEntry(kind, name string) error {
	if !safeName(name) {
		return invalid("unsafe entry name")
	}
	e := os.Remove(transcript.JoinPath(l.Root, kind, name+".md"))
	if os.IsNotExist(e) {
		return nil
	}
	return e
}
func (l *Library) ListSouls() []Entry                 { return l.listEntries("souls") }
func (l *Library) GetSoul(name string) *Entry         { return l.getEntry("souls", name) }
func (l *Library) PutSoul(name, body string) error    { return l.putEntry("souls", name, body) }
func (l *Library) DeleteSoul(name string) error       { return l.deleteEntry("souls", name) }
func (l *Library) ListContext() []Entry               { return l.listEntries("context") }
func (l *Library) GetContext(name string) *Entry      { return l.getEntry("context", name) }
func (l *Library) PutContext(name, body string) error { return l.putEntry("context", name, body) }
func (l *Library) DeleteContext(name string) error    { return l.deleteEntry("context", name) }
func (l *Library) DefaultSoul() *string               { return workspacehttp.NewSoulStore(l.Root).DefaultSoul() }
func (l *Library) SetDefaultSoul(name string) error {
	return workspacehttp.NewSoulStore(l.Root).SetDefaultSoul(name)
}

var fileSeq atomic.Uint64

func writeAtomic(path string, raw []byte) error {
	if info, e := os.Lstat(path); e == nil && info.Mode()&os.ModeSymlink != 0 {
		var err error
		path, err = filepath.EvalSymlinks(path)
		if err != nil {
			return err
		}
	}
	dir := ""
	if parent := transcript.ParentPath(path); parent != nil {
		dir = *parent
	}
	tmp := transcript.JoinPath(dir, fmt.Sprintf(".%s.otto-tmp-%d-%d", filepath.Base(path), os.Getpid(), fileSeq.Add(1)-1))
	f, e := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0666)
	if e != nil {
		return e
	}
	defer os.Remove(tmp)
	if _, e = f.Write(raw); e != nil {
		f.Close()
		return e
	}
	if info, e := os.Stat(path); e == nil {
		_ = f.Chmod(info.Mode())
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(tmp, path); e != nil {
		return e
	}
	if d, e := os.Open(dir); e == nil {
		_ = d.Sync()
		_ = d.Close()
	}
	return nil
}

// zip9.0.4 uses typed_path::Utf8WindowsPath on every host, normalizes
// enclosed parents and drops a leading Windows prefix/root. In verbatim
// paths only backslash separates components; a slash inside one is refused.
func enclosedZIP(name string) (string, bool) {
	if strings.ContainsRune(name, 0) {
		return "", false
	}
	verbatim := strings.HasPrefix(name, `\\?\`)
	separator := func(b byte) bool { return b == '\\' || (!verbatim && b == '/') }
	anySep := func(b byte) bool { return b == '\\' || b == '/' }
	normalLen := func(s string, sep func(byte) bool) int {
		for i := 0; i < len(s); i++ {
			if sep(s[i]) {
				return i
			}
		}
		return len(s)
	}
	disk := func(s string) bool {
		return len(s) >= 2 && s[1] == ':' && (s[0] >= 'a' && s[0] <= 'z' || s[0] >= 'A' && s[0] <= 'Z')
	}
	// Prefix recognition follows typed-path0.12.3 parser order: verbatim UNC,
	// verbatim disk/general, device namespace, UNC, disk.
	rest := name
	prefixFound := false
	if len(name) >= 4 && anySep(name[0]) && anySep(name[1]) && name[2] == '?' && anySep(name[3]) {
		tail := name[4:]
		if len(tail) >= 4 && strings.HasPrefix(tail, "UNC") && separator(tail[3]) {
			remaining := tail[4:]
			n := normalLen(remaining, separator)
			if n > 0 {
				remaining = remaining[n:]
				if len(remaining) > 0 && separator(remaining[0]) {
					remaining = remaining[1:]
				}
				remaining = remaining[normalLen(remaining, separator):]
				rest = remaining
				prefixFound = true
			}
		}
		if !prefixFound && disk(tail) {
			rest = tail[2:]
			prefixFound = true
		}
		if !prefixFound {
			n := normalLen(tail, separator)
			if n > 0 || len(tail) > 0 && separator(tail[0]) {
				rest = tail[n:]
				prefixFound = true
			}
		}
	}
	if !prefixFound && len(name) >= 4 && anySep(name[0]) && anySep(name[1]) && name[2] == '.' && anySep(name[3]) {
		tail := name[4:]
		if n := normalLen(tail, anySep); n > 0 {
			rest = tail[n:]
			prefixFound = true
		}
	}
	if !prefixFound && len(name) >= 2 && anySep(name[0]) && anySep(name[1]) {
		tail := name[2:]
		n := normalLen(tail, anySep)
		if n > 0 {
			tail = tail[n:]
			if len(tail) > 0 && anySep(tail[0]) {
				tail = tail[1:]
			}
			tail = tail[normalLen(tail, anySep):]
			rest = tail
			prefixFound = true
		}
	}
	if !prefixFound && disk(name) {
		rest = name[2:]
	}
	parts := strings.FieldsFunc(rest, func(r rune) bool { return r == '\\' || (!verbatim && r == '/') })
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		switch part {
		case ".":
			continue
		case "..":
			if len(out) == 0 {
				return "", false
			}
			out = out[:len(out)-1]
		default:
			if strings.ContainsAny(part, "/\\") {
				return "", false
			}
			out = append(out, part)
		}
	}
	return strings.Join(out, "/"), true
}

func (l *Library) ImportZIP(raw []byte, override *string) (string, error) {
	l.skillWrites.Lock()
	defer l.skillWrites.Unlock()
	z, e := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if e != nil {
		return "", invalidData("bad zip: " + e.Error())
	}
	prefix := ""
	best := int(^uint(0) >> 1)
	found := false
	for _, file := range z.File {
		name, ok := enclosedZIP(file.Name)
		if !ok {
			continue
		}
		if filepath.Base(name) == "SKILL.md" {
			depth := len(strings.Split(name, "/"))
			if depth < best {
				prefix = filepath.ToSlash(filepath.Dir(name))
				if prefix == "." {
					prefix = ""
				}
				best = depth
				found = true
			}
		}
	}
	if !found {
		return "", invalidData("no SKILL.md in zip")
	}
	name := ""
	if override != nil && *override != "" {
		name = *override
	} else if prefix != "" {
		name = prefix[strings.LastIndex(prefix, "/")+1:]
	}
	if name == "" {
		return "", invalid("cannot derive skill name")
	}
	dest, ok := l.SkillDir(name)
	if !ok {
		return "", invalid("unsafe skill name")
	}
	strip := prefix
	if strip != "" {
		strip += "/"
	}
	var total uint64
	for _, file := range z.File {
		if strings.HasSuffix(file.Name, "/") || strings.HasSuffix(file.Name, `\`) {
			continue
		}
		entry, ok := enclosedZIP(file.Name)
		if !ok {
			return "", invalidData("unsafe zip entry")
		}
		entry = strings.ReplaceAll(entry, `\`, "/")
		rel, ok := strings.CutPrefix(entry, strip)
		if !ok {
			continue
		}
		if !safeRel(rel) {
			return "", invalidData("unsafe zip entry")
		}
		total += file.UncompressedSize64
		if total > maxSkillImportBytes {
			return "", invalidData("zip too large")
		}
		out := transcript.JoinPath(dest, rel)
		if e = os.MkdirAll(filepath.Dir(out), 0777); e != nil {
			return "", e
		}
		f, e := file.Open()
		if e != nil {
			return "", e
		}
		data, e := io.ReadAll(f)
		closeErr := f.Close()
		if e != nil {
			return "", e
		}
		if closeErr != nil {
			return "", closeErr
		}
		if e = os.WriteFile(out, data, 0666); e != nil {
			return "", e
		}
		if filepath.Ext(out) == ".sh" {
			_ = os.Chmod(out, 0755)
		}
	}
	l.evict(name)
	return name, nil
}
