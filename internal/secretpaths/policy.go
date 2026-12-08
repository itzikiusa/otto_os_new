// Package secretpaths implements the shared source credential and Otto-state
// path policy. Candidates are only statted for identity, never opened or read.
package secretpaths

import (
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const VaultHome = ".otto/vault"

type Env struct {
	Home    string
	DataDir string
	LogDir  string
}

func EnvFromProcess() Env {
	return Env{os.Getenv("HOME"), os.Getenv("OTTO_DATA_DIR"), os.Getenv("OTTO_LOG_DIR")}
}

type kind uint8

const (
	otto kind = iota
	credential
)

type entry struct {
	path      string
	kind      kind
	id        *FileID
	ancestors []FileID
}
type ProtectedSet struct {
	entries []entry
	home    *string
	homeID  *FileID
}

func fileID(path string) *FileID {
	info, e := os.Stat(path)
	if e != nil {
		return nil
	}
	return MetadataID(info)
}
func equalID(a, b *FileID) bool { return a != nil && b != nil && *a == *b }
func homeDir(env Env) *string {
	if env.Home == "" {
		return nil
	}
	s := canonOrLexical(env.Home)
	return &s
}
func OttoDataDirs(env Env) []string {
	out := []string{}
	if env.DataDir != "" {
		out = append(out, canonOrLexical(env.DataDir))
	}
	if env.Home != "" {
		out = append(out, canonOrLexical(appendPath(env.Home, "Library/Application Support/Otto")))
	}
	return out
}
func ottoLogDirs(env Env) []string {
	out := []string{}
	if env.LogDir != "" {
		out = append(out, canonOrLexical(env.LogDir))
	}
	if env.Home != "" {
		out = append(out, canonOrLexical(appendPath(env.Home, "Library/Logs/Otto")))
	}
	return out
}
func lessPath(a, b string) bool {
	p, q := components(a), components(b)
	for i := 0; i < len(p) && i < len(q); i++ {
		if p[i] != q[i] {
			return p[i] < q[i]
		}
	}
	return len(p) < len(q)
}
func NewProtectedSet(env Env, extra ...string) *ProtectedSet {
	s := &ProtectedSet{home: homeDir(env)}
	add := func(path string, k kind) { s.entries = append(s.entries, entry{path: path, kind: k}) }
	for _, p := range OttoDataDirs(env) {
		add(p, otto)
	}
	for _, p := range ottoLogDirs(env) {
		add(p, otto)
	}
	if s.home != nil {
		s.homeID = fileID(*s.home)
		for _, rel := range homeDenyDirs {
			add(canonOrLexical(appendPath(*s.home, rel)), credential)
		}
	}
	for _, p := range absoluteDenyPrefixes {
		add(p, credential)
		add(canonOrLexical(p), credential)
	}
	for _, p := range extra {
		add(canonOrLexical(p), otto)
	}
	sort.Slice(s.entries, func(i, j int) bool {
		a, b := s.entries[i], s.entries[j]
		if pathEqual(a.path, b.path) {
			return a.kind < b.kind
		}
		return lessPath(a.path, b.path)
	})
	dedup := s.entries[:0]
	for _, e := range s.entries {
		if len(dedup) > 0 && pathEqual(e.path, dedup[len(dedup)-1].path) && e.kind == dedup[len(dedup)-1].kind {
			continue
		}
		e.id = fileID(e.path)
		for _, a := range ancestors(e.path) {
			if id := fileID(a); id != nil {
				e.ancestors = append(e.ancestors, *id)
			}
		}
		dedup = append(dedup, e)
	}
	s.entries = dedup
	return s
}
func (s *ProtectedSet) inside(path string, k *kind) bool {
	folded := StripFirmlink(path)
	for _, e := range s.entries {
		if (k == nil || e.kind == *k) && hasPrefix(folded, e.path) {
			return true
		}
	}
	for _, a := range ancestors(path) {
		id := fileID(a)
		for _, e := range s.entries {
			if (k == nil || e.kind == *k) && equalID(id, e.id) {
				return true
			}
		}
	}
	return false
}
func (s *ProtectedSet) InProtectedDir(path string) bool { return s.inside(path, nil) }
func (s *ProtectedSet) IsDeniedDir(path string) bool    { k := credential; return s.inside(path, &k) }
func (s *ProtectedSet) IsProtectedDir(path string, id *FileID) bool {
	folded := StripFirmlink(path)
	for _, e := range s.entries {
		if pathEqual(e.path, folded) || equalID(id, e.id) {
			return true
		}
	}
	return false
}
func (s *ProtectedSet) ContainedIn(path string) *string {
	folded := StripFirmlink(path)
	for _, e := range s.entries {
		if hasPrefix(e.path, folded) {
			p := e.path
			return &p
		}
	}
	if id := fileID(path); id != nil {
		for _, e := range s.entries {
			for _, a := range e.ancestors {
				if a == *id {
					p := e.path
					return &p
				}
			}
		}
	}
	return nil
}
func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}
func (s *ProtectedSet) IsDeniedFile(path string) bool {
	if s.home != nil {
		folded := StripFirmlink(path)
		for _, rel := range homeDenyFiles {
			if pathEqual(folded, appendPath(*s.home, rel)) {
				return true
			}
		}
	}
	name := filename(path)
	if name == nil || !utf8.ValidString(*name) {
		return false
	}
	lower := asciiLower(*name)
	for _, denied := range denyFileNames {
		if lower == asciiLower(denied) {
			return true
		}
	}
	for _, suffix := range denyFileSuffixes {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}
func (s *ProtectedSet) SubtreeRootDenial(path string) *string {
	deny := func(msg string) *string { return &msg }
	folded := StripFirmlink(path)
	if _, ok := parent(folded); !ok {
		return deny("the filesystem root cannot be a shared root")
	}
	if s.home != nil && (pathEqual(folded, *s.home) || equalID(fileID(path), s.homeID)) {
		return deny("the home directory cannot be a shared root")
	}
	managed := false
	if s.home != nil {
		vh := appendPath(*s.home, VaultHome)
		managed = !pathEqual(folded, vh) && hasPrefix(folded, vh)
	}
	if s.InProtectedDir(path) && !managed {
		return deny(fmt.Sprintf("%s holds credentials or Otto's own state", path))
	}
	if p := s.ContainedIn(path); p != nil {
		return deny(fmt.Sprintf("%s contains %s, which holds credentials or Otto's own state", path, *p))
	}
	if s.home != nil && hasPrefix(folded, *s.home) && !managed {
		p, q := components(folded), components(*s.home)
		for _, c := range p[len(q):] {
			if strings.HasPrefix(c, ".") {
				return deny(fmt.Sprintf("%s is inside a hidden directory of the home folder (tool and agent homes hold tokens)", path))
			}
		}
	}
	return nil
}

var cached struct {
	sync.Mutex
	env Env
	at  time.Time
	set *ProtectedSet
}

// Current snapshots process policy and refreshes new directory identities after
// five seconds, matching the source cache lifetime.
func Current() *ProtectedSet {
	env := EnvFromProcess()
	cached.Lock()
	defer cached.Unlock()
	if cached.set == nil || cached.env != env || time.Since(cached.at) >= 5*time.Second {
		cached.env = env
		cached.at = time.Now()
		cached.set = NewProtectedSet(env)
	}
	return cached.set
}
func IsDeniedDir(path string) bool             { return Current().IsDeniedDir(path) }
func IsDeniedFile(path string) bool            { return Current().IsDeniedFile(path) }
func InProtectedDir(path string) bool          { return Current().InProtectedDir(path) }
func ContainsProtectedDir(path string) *string { return Current().ContainedIn(path) }
func SubtreeRootDenial(path string) *string    { return Current().SubtreeRootDenial(path) }

// HomeDir is the firmlink-folded canonical process HOME when available.
func HomeDir() *string { return homeDir(EnvFromProcess()) }
