package channels

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func sourceAttachmentPolicy(cwd string) *AttachmentPolicy {
	home := "/nonexistent-home/u"
	data := home + "/Library/Application Support/Otto"
	return BuildAttachmentPolicy(cwd, &home, &data, []string{"/nonexistent-tmp"})
}
func TestSourceAttachmentsAllowCWDTempArtifacts(t *testing.T) {
	p := sourceAttachmentPolicy("/nonexistent-home/u/code/repo")
	for _, path := range []string{"/nonexistent-home/u/code/repo/report.md", "/nonexistent-tmp/investigation.md", "/nonexistent-home/u/Library/Application Support/Otto/insights/r.html"} {
		if e := p.CheckCanonical(path); e != nil {
			t.Errorf("%s: %v", path, e)
		}
	}
}
func TestSourceAttachmentsRefuseSecretsOutsideRoots(t *testing.T) {
	p := sourceAttachmentPolicy("/nonexistent-home/u/code/repo")
	for _, path := range []string{"/nonexistent-home/u/Library/Application Support/Otto/secrets.json", "/nonexistent-home/u/Library/Application Support/Otto/otto.db", "/nonexistent-home/u/.ssh/id_ed25519", "/nonexistent-home/u/.aws/credentials", "/nonexistent-home/u/notes.txt", "/etc/passwd", "/nonexistent-home/u/code/repo/.env", "/nonexistent-home/u/code/repo/deploy.pem", "/nonexistent-home/u/code/repo/.git/config"} {
		if p.CheckCanonical(path) == nil {
			t.Errorf("accepted %s", path)
		}
	}
}
func TestSourceAttachmentsHomeRootCWDNotRoot(t *testing.T) {
	for _, cwd := range []string{"/nonexistent-home/u", "/nonexistent-home", "/"} {
		if sourceAttachmentPolicy(cwd).CheckCanonical("/nonexistent-home/u/notes.txt") == nil {
			t.Fatal(cwd)
		}
	}
	if sourceAttachmentPolicy("/nonexistent-home/u/Library/Application Support").CheckCanonical("/nonexistent-home/u/Library/Application Support/Otto/personal/x.md") == nil {
		t.Fatal("ancestor data opened")
	}
}
func TestSourceAttachmentsProtectedDirsWin(t *testing.T) {
	p := sourceAttachmentPolicy("/nonexistent-home/u/Library/Application Support/Otto/personal/a1")
	if e := p.CheckCanonical("/nonexistent-home/u/Library/Application Support/Otto/personal/a1/out.md"); e != nil {
		t.Fatal(e)
	}
	p = sourceAttachmentPolicy("/nonexistent-home/u/Library/Application Support/Otto")
	if p.CheckCanonical("/nonexistent-home/u/Library/Application Support/Otto/bin/aws") == nil {
		t.Fatal("protected binary")
	}
}
func TestSourceAttachmentsSensitiveNames(t *testing.T) {
	for _, n := range []string{"id_rsa", ".env", ".env.local", "a.PEM", "x.p12", "secrets.json", "otto.db-wal"} {
		if !SensitiveAttachmentName(n) {
			t.Error(n)
		}
	}
	for _, n := range []string{"report.md", "id_rsa.pub", "environment.md", "keys.txt"} {
		if SensitiveAttachmentName(n) {
			t.Error(n)
		}
	}
}
func TestSourceAttachmentsVetFollowsSymlinksChecksLinks(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	for _, p := range []string{cwd, outside} {
		if e := os.Mkdir(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	secret := filepath.Join(outside, "token.txt")
	report := filepath.Join(cwd, "report.md")
	if e := os.WriteFile(secret, []byte("s3cret"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(report, []byte("# report"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.Symlink(secret, filepath.Join(cwd, "innocent.md")); e != nil {
		t.Fatal(e)
	}
	if e := os.Link(secret, filepath.Join(cwd, "hard.md")); e != nil {
		t.Fatal(e)
	}
	p := BuildAttachmentPolicy(cwd, nil, nil, []string{})
	for _, path := range []string{report, "report.md"} {
		if _, n, e := p.Vet(path, cwd); e != nil || n != 8 {
			t.Fatal(path, n, e)
		}
	}
	for _, path := range []string{filepath.Join(cwd, "innocent.md"), filepath.Join(cwd, "hard.md"), secret, filepath.Join(cwd, "missing.md"), "../outside/token.txt"} {
		if _, _, e := p.Vet(path, cwd); e == nil {
			t.Error(path)
		}
	}
	large := filepath.Join(cwd, "large.bin")
	f, e := os.Create(large)
	if e != nil {
		t.Fatal(e)
	}
	if e = f.Truncate(MaxAttachmentBytes + 1); e != nil {
		t.Fatal(e)
	}
	f.Close()
	if _, _, e = p.Vet(large, cwd); e == nil || !strings.Contains(e.Error(), "limit 20971520") {
		t.Fatal(e)
	}
}

// Rust Path::starts_with compares components without resolving a nonexistent
// '..' root. A failed canonicalization must not silently widen that root.
func TestAttachmentRawNonexistentParentComponentsRemainLiteral(t *testing.T) {
	p := BuildAttachmentPolicy("/nonexistent-otto-path/a/../b", nil, nil, []string{})
	if p.CheckCanonical("/nonexistent-otto-path/b/report.md") == nil {
		t.Fatal("cleaning raw nonexistent root widened authority")
	}
}

func TestAttachmentRelativeJoinPreservesSymlinkParentResolution(t *testing.T) {
	base := t.TempDir()
	cwd := filepath.Join(base, "repo")
	outside := filepath.Join(base, "outside")
	for _, p := range []string{cwd, filepath.Join(outside, "sub")} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, p := range []string{filepath.Join(cwd, "report.md"), filepath.Join(outside, "report.md")} {
		if e := os.WriteFile(p, []byte("report"), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(filepath.Join(outside, "sub"), filepath.Join(cwd, "link")); e != nil {
		t.Fatal(e)
	}
	p := BuildAttachmentPolicy(cwd, nil, nil, []string{})
	if canon, _, e := p.Vet("link/../report.md", cwd); e == nil {
		t.Fatalf("source follows link then parent outside cwd, accepted %s", canon)
	}
}
