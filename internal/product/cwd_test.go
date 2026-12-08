package product

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSourceProductRootHomeAndMissingCWDsRejected(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	scratch := filepath.Join(base, "temp")
	if e := os.MkdirAll(home, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.MkdirAll(scratch, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := ValidateAgentCWD("/", nil, home, scratch); e == nil {
		t.Fatal("root")
	}
	if _, e := ValidateAgentCWD(home, &home, home, scratch); e == nil {
		t.Fatal("home")
	}
	if _, e := ValidateAgentCWD("~", nil, home, scratch); e == nil {
		t.Fatal("tilde")
	}
	if _, e := ValidateAgentCWD(filepath.Join(base, "missing"), nil, home, scratch); e == nil {
		t.Fatal("missing")
	}
}
func TestSourceProductWorkspaceTempAndGitCWDsAccepted(t *testing.T) {
	base := t.TempDir()
	home := filepath.Join(base, "home")
	ws := filepath.Join(home, "project")
	sub := filepath.Join(ws, "svc")
	scratch := filepath.Join(base, "temp")
	for _, p := range []string{sub, scratch} {
		if e := os.MkdirAll(p, 0700); e != nil {
			t.Fatal(e)
		}
	}
	if _, e := ValidateAgentCWD(sub, &ws, home, scratch); e != nil {
		t.Fatal(e)
	}
	if _, e := ValidateAgentCWD(scratch, nil, home, scratch); e != nil {
		t.Fatal(e)
	}
	file := filepath.Join(ws, "f.txt")
	if e := os.WriteFile(file, []byte("x"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := ValidateAgentCWD(file, &ws, home, scratch); e == nil {
		t.Fatal("file")
	}
	// Additional actual private-files controls: a .git FILE is source-valid, an
	// untrusted sibling is not; canonical target identity decides symlink scope.
	other := filepath.Join(base, "other")
	if e := os.Mkdir(other, 0700); e != nil {
		t.Fatal(e)
	}
	if _, e := ValidateAgentCWD(other, &ws, home, scratch); e == nil {
		t.Fatal("unscoped sibling")
	}
	if e := os.WriteFile(filepath.Join(other, ".git"), []byte("gitdir: private"), 0600); e != nil {
		t.Fatal(e)
	}
	if got, e := ValidateAgentCWD(other, nil, home, scratch); e != nil || got != other {
		t.Fatal(got, e)
	}
	link := filepath.Join(ws, "alias")
	if e := os.Symlink(other, link); e != nil {
		t.Fatal(e)
	}
	if got, e := ValidateAgentCWD(link, &ws, home, scratch); e != nil || got != other {
		t.Fatal(got, e)
	}
	if _, e := ValidateAgentCWD(base, &base, home, scratch); e == nil {
		t.Fatal("ancestor of captured HOME")
	}
	if got, e := ValidateAgentCWD(" ~/project/svc ", &ws, home, scratch); e != nil || got != sub {
		t.Fatal(got, e)
	}
}
