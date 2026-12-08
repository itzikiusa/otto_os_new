package gitservice

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefMergedMemoUsesRefStateAndDoesNotCacheFailure(t *testing.T) {
	_, root := fixture(t)
	writeFixture(t, root, "a", "one\n")
	fixtureGit(t, root, "add", "a")
	fixtureGit(t, root, "commit", "-m", "one")
	fixtureGit(t, root, "branch", "develop")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	counter := filepath.Join(t.TempDir(), "calls")
	fail := filepath.Join(t.TempDir(), "fail")
	shim := filepath.Join(t.TempDir(), "git-shim")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$*\" >> %q\ncase \"$*\" in *--merged=*) if [ -f %q ]; then exit 1; fi;; esac\nexec %q \"$@\"\n", counter, fail, real)
	if err := os.WriteFile(shim, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	git := New(root, Options{GitBinary: shim, Environment: []string{"GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}})
	defer git.Close()
	take := func() string { b, _ := os.ReadFile(counter); os.WriteFile(counter, nil, 0600); return string(b) }
	if _, err := git.Refs(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	cold := take()
	if !strings.Contains(cold, "--merged=") {
		t.Fatal("no containment probe")
	}
	if _, err := git.Refs(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	warm := take()
	if strings.Contains(warm, "--merged=") || len(strings.FieldsFunc(warm, func(r rune) bool { return r == '\n' })) > 6 {
		t.Fatalf("warm refs spawned redundant walk: %s", warm)
	}
	writeFixture(t, root, "a", "two\n")
	fixtureGit(t, root, "commit", "-am", "two")
	os.WriteFile(fail, []byte("1"), 0600)
	if _, err := git.Refs(context.Background(), nil); err != nil {
		t.Fatalf("hint failure broke refs: %v", err)
	}
	take()
	os.Remove(fail)
	if _, err := git.Refs(context.Background(), nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(take(), "--merged=") {
		t.Fatal("failed containment memoized")
	}
}
