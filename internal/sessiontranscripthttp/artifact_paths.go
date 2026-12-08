package sessiontranscripthttp

import (
	"fmt"
	"io"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const ArtifactCap = 25 * 1024 * 1024

func canonicalPath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		cwd, e := os.Getwd()
		if e != nil {
			return "", e
		}
		path = cwd + string(filepath.Separator) + path
	}
	return filepath.EvalSymlinks(path)
}
func within(path, root string) bool {
	return path == root || strings.HasPrefix(path, strings.TrimRight(root, string(filepath.Separator))+string(filepath.Separator))
}
func foldFirmlink(path string) string {
	const prefix = "/System/Volumes/Data"
	if path == prefix {
		return "/"
	}
	if strings.HasPrefix(path, prefix+"/") {
		return strings.TrimPrefix(path, prefix)
	}
	return path
}
func canonicalOrLexical(path string) string {
	if c, e := canonicalPath(path); e == nil {
		return foldFirmlink(c)
	}
	return foldFirmlink(path)
}

// credentialDenied is the source credential-kind policy only. Otto runtime
// data/log locations are deliberately outside this source artifact check.
func credentialDenied(path, home string) bool {
	dirs := []string{}
	if home != "" {
		home = canonicalOrLexical(home)
		for _, rel := range credentialDirs {
			dirs = append(dirs, canonicalOrLexical(filepath.Join(home, rel)))
		}
	}
	for _, prefix := range credentialPrefixes {
		dirs = append(dirs, prefix, canonicalOrLexical(prefix))
	}
	folded := foldFirmlink(path)
	identities := []os.FileInfo{}
	for _, dir := range dirs {
		if within(folded, dir) {
			return true
		}
		if m, e := os.Stat(dir); e == nil {
			identities = append(identities, m)
		}
	}
	for p := path; ; {
		if m, e := os.Stat(p); e == nil {
			for _, id := range identities {
				if os.SameFile(m, id) {
					return true
				}
			}
		}
		parent := filepath.Dir(p)
		if parent == p {
			break
		}
		p = parent
	}
	if home != "" {
		for _, rel := range credentialFiles {
			if folded == filepath.Join(home, rel) {
				return true
			}
		}
	}
	name := filepath.Base(path)
	if !utf8.ValidString(name) {
		return false
	}
	name = strings.Map(func(c rune) rune {
		if c >= 'A' && c <= 'Z' {
			return c + 32
		}
		return c
	}, name)
	for _, denied := range credentialNames {
		if name == denied {
			return true
		}
	}
	for _, suffix := range credentialSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}
func confineArtifact(target, cwd, dataDir, tempDir, home string, owner bool) (string, error) {
	if !isFile(target) {
		return "", core.Error{Kind: core.NotFound, Detail: "artifact file is gone"}
	}
	canonical, e := canonicalPath(target)
	if e != nil {
		return "", core.Error{Kind: core.Invalid, Detail: "cannot resolve artifact: " + e.Error()}
	}
	if owner {
		return canonical, nil
	}
	allowed := false
	for _, root := range []string{cwd, dataDir, tempDir} {
		if c, e := canonicalPath(root); e == nil && within(canonical, c) {
			allowed = true
			break
		}
	}
	if !allowed || credentialDenied(canonical, home) {
		return "", core.Error{Kind: core.Forbidden, Detail: "artifact path is not permitted"}
	}
	return canonical, nil
}
func readArtifactCapped(canonical string, cap uint64) ([]byte, error) {
	f, e := openArtifact(canonical)
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "read artifact: " + e.Error()}
	}
	defer f.Close()
	m, e := f.Stat()
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "read artifact: " + e.Error()}
	}
	if !m.Mode().IsRegular() {
		return nil, core.Error{Kind: core.Internal, Detail: "read artifact: not a regular file"}
	}
	raw, e := io.ReadAll(io.LimitReader(f, int64(cap+1)))
	if e != nil {
		return nil, core.Error{Kind: core.Internal, Detail: "read artifact: " + e.Error()}
	}
	if uint64(len(raw)) > cap {
		return nil, core.Error{Kind: core.PayloadTooLarge, Detail: fmt.Sprintf("artifact is over the %d-byte cap", cap)}
	}
	return raw, nil
}
