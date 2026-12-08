package secretpaths

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(t *testing.T) (*ProtectedSet, string, string) {
	t.Helper()
	base := t.TempDir()
	home := filepath.Join(base, "home")
	data := filepath.Join(base, "state")
	for _, p := range []string{home, data, filepath.Join(home, ".ssh"), filepath.Join(home, "Library/Keychains")} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	return NewProtectedSet(Env{Home: home, DataDir: data}), home, data
}
func TestSourceSubtreeRootAndManagedVaultException(t *testing.T) {
	set, home, data := fixture(t)
	for _, p := range []string{"/", home, filepath.Join(home, ".ssh"), filepath.Join(home, "Library"), filepath.Join(home, "Library/Application Support/Otto/backups"), "/private", data, filepath.Dir(data), filepath.Join(home, VaultHome), filepath.Join(home, ".otto/context"), filepath.Join(home, "Documents/.hidden/notes")} {
		if set.SubtreeRootDenial(p) == nil {
			t.Fatal("admitted", p)
		}
	}
	for _, p := range []string{filepath.Join(home, "Documents/notes"), filepath.Join(home, VaultHome, "notes"), filepath.Join(home, "Library/Mobile Documents/notes")} {
		if why := set.SubtreeRootDenial(p); why != nil {
			t.Fatal(p, *why)
		}
	}
}
func TestSourceFirmlinkAndCredentialPolicy(t *testing.T) {
	set, home, _ := fixture(t)
	for _, p := range []string{"/System/Volumes/Data", "/System/Volumes/Data/private/etc", "/private/etc", "/private/var/root", "/System/Volumes/Data" + home} {
		if set.SubtreeRootDenial(p) == nil {
			t.Fatal("admitted", p)
		}
	}
	for _, p := range []string{home + "/.codex/auth.json", home + "/.gemini/oauth_creds.json", home + "/.claude/settings.json", home + "/.cursor/mcp.json", home + "/.config/anything/token", home + "/Library/Logs/Otto/ottod.log", "/System/Volumes/Data" + home + "/.ssh/config", "/System/Volumes/Data/private/etc/hosts"} {
		if !set.InProtectedDir(p) {
			t.Fatal(p)
		}
	}
	if set.ContainedIn("/System/Volumes/Data"+home+"/Library") == nil {
		t.Fatal("firmlink containment")
	}
	for _, p := range []string{"/x/id_rsa", "/x/server.PEM", "/x/.zsh_history", "/System/Volumes/Data" + home + "/.claude.json"} {
		if !set.IsDeniedFile(p) {
			t.Fatal(p)
		}
	}
	if set.IsDeniedFile("/x/notes.md") {
		t.Fatal("ordinary note")
	}
}
func TestProtectedIdentityAndExistingSymlinkAliases(t *testing.T) {
	set, home, data := fixture(t)
	alias := filepath.Join(home, "alias")
	if e := os.Symlink(data, alias); e != nil {
		t.Fatal(e)
	}
	if !set.InProtectedDir(alias + "/otto.db") {
		t.Fatal("ancestor identity")
	}
	info, e := os.Stat(data)
	if e != nil {
		t.Fatal(e)
	}
	if !set.IsProtectedDir("/elsewhere/alias", MetadataID(info)) {
		t.Fatal("directory identity")
	}
	if set.ContainedIn(alias) == nil {
		t.Fatal("contained identity")
	}
	if set.IsDeniedDir(data) {
		t.Fatal("Otto state not credential kind")
	}
	if !set.IsDeniedDir(home + "/.ssh") {
		t.Fatal("credential classification")
	}
}
func TestSourceProspectiveCanonicalization(t *testing.T) {
	base := t.TempDir()
	physical := filepath.Join(base, "real", "deep")
	if e := os.MkdirAll(physical, 0700); e != nil {
		t.Fatal(e)
	}
	link := filepath.Join(base, "link")
	if e := os.Symlink(physical, link); e != nil {
		t.Fatal(e)
	}
	for _, p := range []string{"relative/dir", base + "/missing/../../etc", base + "/missing/../tail"} {
		if got := CanonicalizeProspective(p); got != nil {
			t.Fatal("admitted", p, *got)
		}
	}
	got := CanonicalizeProspective(base + "/new/a")
	canon, e := filepath.EvalSymlinks(base)
	if e != nil || got == nil || *got != canon+"/new/a" {
		t.Fatal(got, e)
	}
	got = CanonicalizeProspective(link + "/../new/a")
	real, e := filepath.EvalSymlinks(physical + "/..")
	if e != nil || got == nil || *got != real+"/new/a" {
		t.Fatal("physical ancestor", got, real, e)
	}
}
func TestSourceLiteralFilenameAndComponentRules(t *testing.T) {
	set, _, _ := fixture(t)
	for _, p := range []string{"/x/server.PEM/", "/x/server.PEM/.", "/x/a/../id_rsa"} {
		if !set.IsDeniedFile(p) {
			t.Fatal("sourcefilename", p)
		}
	}
	if set.IsDeniedFile("/x/id_rsa/..") {
		t.Fatal("parent component has no filename")
	}
	if !set.InProtectedDir("/etc//./hosts") {
		t.Fatal("Rust components remove slash anddot")
	}
	if set.InProtectedDir("/etcetera/file") {
		t.Fatal("component prefix")
	}
	if got := StripFirmlink("/System/Volumes/Database/etc"); strings.HasPrefix(got, "/etc") {
		t.Fatal(got)
	}
}

func TestSourceRelativeExistingHomeCanonicalizesToAbsolute(t *testing.T) {
	_, home, _ := fixture(t)
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	relative, e := filepath.Rel(cwd, home)
	if e != nil {
		t.Fatal(e)
	}
	set := NewProtectedSet(Env{Home: relative})
	if !set.IsDeniedFile(home + "/.claude.json") {
		t.Fatal("canonical HOME must be absolute for source exact home-file policy")
	}
	if set.SubtreeRootDenial(home+"/Documents/.hidden/notes") == nil {
		t.Fatal("hidden HOME subtree missed")
	}
}
