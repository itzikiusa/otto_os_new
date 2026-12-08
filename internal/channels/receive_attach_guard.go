package channels

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

const MaxAttachmentBytes int64 = 20 * 1024 * 1024

var attachmentArtifacts = []string{"insights", "snips", "workflow-runs", "otto-runs", "canvas"}
var attachmentDataProtected = []string{"secrets.json", "otto.db", "otto.db-wal", "otto.db-shm", "bin", "provider-accounts", "kube", "tls", "server", "clickhouse"}
var attachmentHomeProtected = []string{".ssh", ".aws", ".gnupg", ".kube", ".docker", ".netrc", ".pgpass", ".npmrc", ".pypirc", ".git-credentials", ".config/gh", ".config/gcloud", ".azure", ".claude", ".codex", "Library/Keychains", "Library/Cookies"}

// AttachmentPolicy confines daemon egress to the captured session/artifact
// roots. Build never discovers the host's HOME or reads secret contents.
type AttachmentPolicy struct{ roots, denied []string }

func attachmentCanonOrRaw(p string) string {
	if c, e := filepath.EvalSymlinks(p); e == nil {
		if a, e := filepath.Abs(c); e == nil {
			return a
		}
	}
	return p
}
func attachmentParts(path string) []string {
	out := []string{}
	for _, part := range strings.Split(filepath.ToSlash(path), "/") {
		if part != "" && part != "." {
			out = append(out, part)
		}
	}
	return out
}
func attachmentUnder(p, root string) bool {
	if filepath.IsAbs(p) != filepath.IsAbs(root) {
		return false
	}
	parts, base := attachmentParts(p), attachmentParts(root)
	if len(parts) < len(base) {
		return false
	}
	for i := range base {
		if parts[i] != base[i] {
			return false
		}
	}
	return true
}
func attachmentJoin(base, child string) string {
	if filepath.IsAbs(child) || base == "" {
		return child
	}
	return strings.TrimRight(base, "/") + "/" + child
}

func BuildAttachmentPolicy(cwd string, home, data *string, tmp []string) *AttachmentPolicy {
	p := &AttachmentPolicy{}
	var h, d *string
	if home != nil {
		v := attachmentCanonOrRaw(*home)
		h = &v
	}
	if data != nil {
		v := attachmentCanonOrRaw(*data)
		d = &v
	}
	if c := strings.TrimSpace(cwd); c != "" {
		c = attachmentCanonOrRaw(c)
		broad := filepath.Dir(c) == c || (h != nil && attachmentUnder(*h, c)) || (d != nil && attachmentUnder(*d, c))
		if filepath.IsAbs(c) && !broad {
			p.roots = append(p.roots, c)
		}
	}
	for _, t := range tmp {
		t = attachmentCanonOrRaw(t)
		if filepath.IsAbs(t) && filepath.Dir(t) != t {
			p.roots = append(p.roots, t)
		}
	}
	if d != nil {
		for _, s := range attachmentArtifacts {
			p.roots = append(p.roots, attachmentJoin(*d, s))
		}
		for _, s := range attachmentDataProtected {
			p.denied = append(p.denied, attachmentJoin(*d, s))
		}
	}
	if h != nil {
		for _, s := range attachmentHomeProtected {
			p.denied = append(p.denied, attachmentJoin(*h, s))
		}
		for _, s := range attachmentDataProtected {
			p.denied = append(p.denied, attachmentJoin(attachmentJoin(*h, "Library/Application Support/Otto"), s))
		}
	}
	return p
}
func SensitiveAttachmentName(path string) bool {
	name := filepath.Base(path)
	if !utf8.ValidString(name) {
		return false
	}
	lower := strings.Map(func(r rune) rune {
		if r >= 'A' && r <= 'Z' {
			return r + 32
		}
		return r
	}, name)
	for _, n := range []string{"secrets.json", "credentials", "credentials.json", ".netrc", ".pgpass", ".npmrc", ".pypirc", ".git-credentials", "otto.db", "id_rsa", "id_dsa", "id_ecdsa", "id_ed25519"} {
		if lower == n {
			return true
		}
	}
	if lower == ".env" || strings.HasPrefix(lower, ".env.") || strings.HasPrefix(lower, "otto.db-") {
		return true
	}
	for _, s := range []string{".pem", ".key", ".p12", ".pfx", ".keystore", ".jks"} {
		if strings.HasSuffix(lower, s) {
			return true
		}
	}
	return false
}
func (p *AttachmentPolicy) CheckCanonical(canon string) error {
	if SensitiveAttachmentName(canon) {
		return errors.New("the file name looks like a credential")
	}
	for _, d := range p.denied {
		if attachmentUnder(canon, d) {
			return errors.New("the path is a protected location")
		}
	}
	for _, c := range strings.Split(filepath.ToSlash(canon), "/") {
		if c == ".git" {
			return errors.New("the path is inside a .git directory")
		}
	}
	for _, r := range p.roots {
		if attachmentUnder(canon, r) {
			return nil
		}
	}
	return errors.New("the path is outside the session's working directory and /tmp")
}
func (p *AttachmentPolicy) Vet(raw, cwd string) (string, int64, error) {
	joined := raw
	if !filepath.IsAbs(raw) {
		joined = attachmentJoin(cwd, raw)
	}
	canon, e := filepath.EvalSymlinks(joined)
	if e != nil {
		return "", 0, fmt.Errorf("cannot resolve path: %s", attachmentSourceIOError(e))
	}
	canon, e = filepath.Abs(canon)
	if e != nil {
		return "", 0, fmt.Errorf("cannot resolve path: %s", attachmentSourceIOError(e))
	}
	if SensitiveAttachmentName(joined) {
		return "", 0, errors.New("the file name looks like a credential")
	}
	if e = p.CheckCanonical(canon); e != nil {
		return "", 0, e
	}
	meta, e := os.Stat(canon)
	if e != nil {
		return "", 0, fmt.Errorf("cannot stat: %s", attachmentSourceIOError(e))
	}
	if !meta.Mode().IsRegular() {
		return "", 0, errors.New("not a regular file")
	}
	if st, ok := meta.Sys().(*syscall.Stat_t); ok && st.Nlink > 1 {
		return "", 0, errors.New("the file has multiple hard links")
	}
	if meta.Size() > MaxAttachmentBytes {
		return "", 0, fmt.Errorf("the file is %d bytes (limit %d)", meta.Size(), MaxAttachmentBytes)
	}
	return canon, meta.Size(), nil
}

// Rust io::Error Display has errno text but no Go syscall/path wrapper. This
// reason goes to a shared chat, so a captured private path belongs only in the
// daemon's warning fields, never in this outward error string.
func attachmentSourceIOError(err error) string {
	var number syscall.Errno
	if errors.As(err, &number) {
		text := number.Error()
		if len(text) > 0 && text[0] >= 'a' && text[0] <= 'z' {
			text = string(text[0]-32) + text[1:]
		}
		return fmt.Sprintf("%s (os error %d)", text, number)
	}
	var path *os.PathError
	if errors.As(err, &path) {
		return path.Err.Error()
	}
	return err.Error()
}
