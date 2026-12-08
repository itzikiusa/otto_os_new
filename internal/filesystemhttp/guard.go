package filesystemhttp

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

func fold(path string) string {
	const prefix = "/System/Volumes/Data"
	if path == prefix {
		return "/"
	}
	if strings.HasPrefix(path, prefix+"/") {
		return strings.TrimPrefix(path, prefix)
	}
	return path
}
func canonOrLexical(path string) string {
	p, e := canonical(path)
	if e != nil {
		p = path
	}
	return fold(p)
}
func within(path, dir string) bool {
	return path == dir || strings.HasPrefix(path, strings.TrimRight(dir, "/")+"/")
}
func (h *handler) deny(path string) error {
	home, homeOK := h.o.Home()
	if homeOK {
		home = canonOrLexical(home)
	}
	dirs := []string{}
	for _, v := range []string{h.o.DataDir, h.o.LogDir} {
		if v != "" {
			dirs = append(dirs, canonOrLexical(v))
		}
	}
	if homeOK {
		dirs = append(dirs, canonOrLexical(filepath.Join(home, "Library/Application Support/Otto")), canonOrLexical(filepath.Join(home, "Library/Logs/Otto")))
		for _, rel := range homeDenyDirs {
			dirs = append(dirs, canonOrLexical(filepath.Join(home, rel)))
		}
	}
	for _, dir := range absoluteDenyPrefixes {
		dirs = append(dirs, dir, canonOrLexical(dir))
	}
	folded := fold(path)
	denied := false
	identities := []os.FileInfo{}
	for _, dir := range dirs {
		if within(folded, dir) {
			denied = true
			break
		}
		if m, e := os.Stat(dir); e == nil {
			identities = append(identities, m)
		}
	}
	// Existing aliases/case variants/firmlinks are compared by device+inode via
	// os.SameFile against every ancestor, just like source ProtectedSet::inside.
	for p := path; !denied; {
		if m, e := os.Stat(p); e == nil {
			for _, id := range identities {
				if os.SameFile(m, id) {
					denied = true
					break
				}
			}
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	if !denied && homeOK {
		for _, rel := range homeDenyFiles {
			if folded == filepath.Join(home, rel) {
				denied = true
				break
			}
		}
	}
	name := filepath.Base(path)
	if utf8.ValidString(name) {
		name = asciiLower(name)
		for _, v := range denyFileNames {
			if name == v {
				denied = true
			}
		}
		for _, suffix := range denyFileSuffixes {
			if strings.HasSuffix(name, suffix) {
				denied = true
			}
		}
	}
	if denied {
		return forbidden(path + " holds credentials or Otto's own state; only the root user can open it")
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
