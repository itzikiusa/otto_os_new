// Package assistantdocs implements the fixed, versioned documents shared by
// Assistant and Personal Agents. Callers own their request/worker lifetimes;
// these filesystem operations are synchronous and never detach work.
package assistantdocs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"golang.org/x/sys/unix"
	"io"
	"os"
	"otto/internal/core"
	"otto/internal/transcript"
	"strings"
	"sync"
	"unicode/utf8"
)

const MaxDocumentBytes = 1024 * 1024
const MaxProfileBytes = 256 * 1024

type AgentDocument struct {
	Content string  `json:"content"`
	Version string  `json:"version"`
	Exists  bool    `json:"exists"`
	Path    *string `json:"path"`
}
type ProfileDoc struct {
	Content string `json:"content"`
	Version string `json:"version"`
	Exists  bool   `json:"exists"`
}

var memorySaveLock, profileSaveLock sync.Mutex

func fail(k core.Kind, s string) error { return core.Error{Kind: k, Detail: s} }
func ioError(profile bool, e error) error {
	prefix := "agent memory: "
	if profile {
		prefix = "profile: "
	}
	return fail(core.Internal, prefix+e.Error())
}
func isLink(e error) bool {
	return errors.Is(e, unix.ELOOP) || strings.Contains(e.Error(), "hard link")
}

// AssistantDir follows the source safe_component rule, which permits names
// other than ULIDs but forbids separators, NUL and the two traversal names.
func AssistantDir(dataDir, userID string) string {
	if userID == "" || userID == "." || userID == ".." || strings.ContainsAny(userID, "/\\\x00") {
		userID = "invalid"
	}
	return transcript.JoinPath(dataDir, "personal", "assistant", userID)
}
func fixedPath(root string, profile bool) (string, error) {
	if profile {
		p := transcript.JoinPath(root, "profile.md")
		st, e := os.Lstat(p)
		if e == nil {
			if st.Mode()&os.ModeSymlink != 0 {
				return "", fail(core.Forbidden, "profile.md cannot be a symlink")
			}
			if links(st) > 1 {
				return "", fail(core.Forbidden, "profile.md cannot be a hard link")
			}
			if !st.Mode().IsRegular() {
				return "", fail(core.Invalid, "profile.md must be a file")
			}
		}
		return p, nil
	}
	p := transcript.JoinPath(root, "memory", "notes.md")
	for _, path := range []string{transcript.JoinPath(root, "memory"), p} {
		st, e := os.Lstat(path)
		if errors.Is(e, os.ErrNotExist) {
			continue
		}
		if e != nil {
			return "", ioError(false, e)
		}
		if st.Mode()&os.ModeSymlink != 0 {
			return "", fail(core.Forbidden, "agent memory cannot follow a symlink")
		}
		if path == p {
			if links(st) > 1 {
				return "", fail(core.Forbidden, "agent memory cannot be a hard link")
			}
			if !st.Mode().IsRegular() {
				return "", fail(core.Invalid, "agent memory must be a regular file")
			}
		}
	}
	return p, nil
}
func links(st os.FileInfo) uint64 {
	if s, ok := st.Sys().(*unix.Stat_t); ok {
		return uint64(s.Nlink)
	}
	return platformLinks(st)
}
func openRegular(path string) (*os.File, error) {
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), path)
	var st unix.Stat_t
	if e = unix.Fstat(fd, &st); e != nil {
		f.Close()
		return nil, e
	}
	if st.Mode&unix.S_IFMT != unix.S_IFREG {
		f.Close()
		return nil, errors.New("not a regular file")
	}
	if st.Nlink > 1 {
		f.Close()
		return nil, errors.New("hard link")
	}
	return f, nil
}
func version(path string, b []byte, exists, profile bool) string {
	h := sha256.New()
	if !profile {
		h.Write([]byte(path))
		h.Write([]byte{0})
	}
	flag := byte(0)
	if exists {
		flag = 1
	}
	h.Write([]byte{flag})
	if exists {
		h.Write(b)
	}
	return hex.EncodeToString(h.Sum(nil))
}
func read(root string, profile bool) (AgentDocument, error) {
	p, e := fixedPath(root, profile)
	if e != nil {
		return AgentDocument{}, e
	}
	f, e := openRegular(p)
	if errors.Is(e, os.ErrNotExist) {
		return AgentDocument{Version: version(p, nil, false, profile), Path: &p}, nil
	}
	if e != nil {
		if !profile && isLink(e) {
			return AgentDocument{}, fail(core.Forbidden, "agent memory cannot follow a link")
		}
		return AgentDocument{}, ioError(profile, e)
	}
	defer f.Close()
	limit := MaxDocumentBytes
	if profile {
		limit = MaxProfileBytes
	}
	b, e := io.ReadAll(io.LimitReader(f, int64(limit+1)))
	if e != nil {
		return AgentDocument{}, ioError(profile, e)
	}
	if len(b) > limit {
		if profile {
			return AgentDocument{}, fail(core.Invalid, "profile.md exceeds 256 KiB")
		}
		return AgentDocument{}, fail(core.Invalid, "agent memory exceeds 1 MiB")
	}
	if !utf8.Valid(b) {
		if profile {
			return AgentDocument{}, fail(core.Invalid, "profile.md must be UTF-8")
		}
		return AgentDocument{}, fail(core.Invalid, "agent memory must be UTF-8 text")
	}
	return AgentDocument{Content: string(b), Version: version(p, b, true, profile), Exists: true, Path: &p}, nil
}
func ReadMemory(root string) (AgentDocument, error) { return read(root, false) }
func ReadProfile(root string) (ProfileDoc, error) {
	d, e := read(root, true)
	return ProfileDoc{Content: d.Content, Version: d.Version, Exists: d.Exists}, e
}

// persistNoFollow renames into the captured nofollow directory descriptor.
// It preserves source raw path spelling, including symlink/.. resolution.
func persistNoFollow(staged, dest string) error {
	parent := transcript.ParentPath(dest)
	if parent == nil {
		return errors.New("no parent")
	}
	st, e := os.Lstat(*parent)
	if e != nil {
		return e
	}
	if !st.IsDir() {
		return errors.New("parent is not a directory")
	}
	fd, e := unix.Open(*parent, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	sp := transcript.ParentPath(staged)
	if sp == nil {
		return errors.New("staged parent")
	}
	sf, e := unix.Open(*sp, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if e != nil {
		return e
	}
	defer unix.Close(sf)
	base := func(p string) string { i := strings.LastIndex(p, "/"); return p[i+1:] }
	return unix.Renameat(sf, base(staged), fd, base(dest))
}
func save(root, v, content string, profile bool) (AgentDocument, error) {
	limit := MaxDocumentBytes
	if profile {
		limit = MaxProfileBytes
	}
	if len(content) > limit {
		if profile {
			return AgentDocument{}, fail(core.Invalid, "profile.md exceeds 256 KiB")
		}
		return AgentDocument{}, fail(core.Invalid, "agent memory exceeds 1 MiB")
	}
	lock := &memorySaveLock
	if profile {
		lock = &profileSaveLock
	}
	lock.Lock()
	defer lock.Unlock()
	cur, e := read(root, profile)
	if e != nil {
		return AgentDocument{}, e
	}
	if cur.Version != v {
		if profile {
			return AgentDocument{}, fail(core.Conflict, "Your profile changed since you opened it. Reload and reconcile your edits.")
		}
		return AgentDocument{}, fail(core.Conflict, "Memory changed since you opened it. Reload and reconcile your edits.")
	}
	p, e := fixedPath(root, profile)
	if e != nil {
		return AgentDocument{}, e
	}
	parent := transcript.ParentPath(p)
	if parent == nil {
		return AgentDocument{}, ioError(profile, errors.New("no parent"))
	}
	if e = os.MkdirAll(*parent, 0777); e != nil {
		return AgentDocument{}, ioError(profile, e)
	}
	if _, e = fixedPath(root, profile); e != nil {
		return AgentDocument{}, e
	}
	f, e := os.CreateTemp(*parent, ".tmp")
	if e != nil {
		return AgentDocument{}, ioError(profile, e)
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, e = io.WriteString(f, content); e != nil {
		return AgentDocument{}, ioError(profile, e)
	}
	if !profile {
		if e = f.Sync(); e != nil {
			return AgentDocument{}, ioError(false, e)
		}
		check, e := read(root, false)
		if e != nil {
			return AgentDocument{}, e
		}
		if check.Version != v {
			return AgentDocument{}, fail(core.Conflict, "Memory changed while saving. Reload and reconcile your edits.")
		}
	}
	if e = persistNoFollow(f.Name(), p); e != nil {
		if !profile && isLink(e) {
			return AgentDocument{}, fail(core.Forbidden, "agent memory cannot follow a symlink")
		}
		return AgentDocument{}, ioError(profile, e)
	}
	return read(root, profile)
}
func SaveMemory(root, v, content string) (AgentDocument, error) { return save(root, v, content, false) }
func SaveProfile(root, v, content string) (ProfileDoc, error) {
	d, e := save(root, v, content, true)
	return ProfileDoc{Content: d.Content, Version: d.Version, Exists: d.Exists}, e
}
func SeedMemory(root, seed string) error {
	p, e := fixedPath(root, false)
	if e != nil {
		return e
	}
	parent := transcript.ParentPath(p)
	if parent == nil {
		return ioError(false, errors.New("no parent"))
	}
	if e = os.MkdirAll(*parent, 0777); e != nil {
		return ioError(false, e)
	}
	if _, e = fixedPath(root, false); e != nil {
		return e
	}
	f, e := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0666)
	if errors.Is(e, os.ErrExist) {
		return nil
	}
	if e != nil {
		return ioError(false, e)
	}
	defer f.Close()
	_, e = io.WriteString(f, seed)
	if e != nil {
		return ioError(false, e)
	}
	return nil
}
