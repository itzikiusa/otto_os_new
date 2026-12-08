//go:build darwin || linux

package sourceexec

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func TestCapturedProgramSourcePATHSemanticsWithoutSpawn(t *testing.T) {
	root := t.TempDir()
	for _, dir := range []string{"bad", "good", "real/deep", "real/bin", "directory/git"} {
		if e := os.MkdirAll(filepath.Join(root, dir), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, tc := range []struct {
		path string
		mode os.FileMode
	}{{"git", 0700}, {"bad/git", 0600}, {"good/git", 0700}, {"real/bin/git", 0700}, {"otto-private-path-only", 0700}} {
		if e := os.WriteFile(filepath.Join(root, tc.path), []byte("private fake bytes, never executed"), tc.mode); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(filepath.Join(root, "real/deep"), filepath.Join(root, "alias")); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name, program string
		env           []string
		want          string
		err           error
	}{
		{"captured-order", "git", []string{"PATH=bad:good"}, root + "/good/git", nil},
		{"empty", "git", []string{"PATH="}, root + "/./git", nil},
		{"empty-first", "git", []string{"PATH=:good"}, root + "/./git", nil},
		{"empty-last", "git", []string{"PATH=bad:"}, root + "/./git", nil},
		{"denied", "git", []string{"PATH=bad:missing"}, "", syscall.EACCES},
		{"directory-denied", "git", []string{"PATH=directory"}, "", syscall.EACCES},
		{"missing", "git", []string{"PATH=missing"}, "", syscall.ENOENT},
		{"duplicate-last", "git", []string{"PATH=bad", "PATH=good"}, root + "/good/git", nil},
		{"symlink-parent", "git", []string{"PATH=alias/../bin"}, root + "/alias/../bin/git", nil},
		{"absolute-literal", root + "/absent", []string{"PATH="}, root + "/absent", nil},
		{"relative-literal", "tools/../git", []string{"PATH="}, "tools/../git", nil},
		{"absent-default-no-cwd", "otto-private-path-only", []string{}, "", syscall.ENOENT},
		{"empty-keeps-cwd", "otto-private-path-only", []string{"PATH="}, root + "/./otto-private-path-only", nil},
		{"empty-program", "", []string{"PATH=good"}, "", syscall.ENOENT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, e := ResolveProgram(tc.program, root, tc.env)
			if got != tc.want || !errors.Is(e, tc.err) {
				t.Fatalf("got%q err%v want%q err%v", got, e, tc.want, tc.err)
			}
		})
	}
	wantDefault := "/usr/bin:/bin"
	if runtime.GOOS == "linux" {
		wantDefault = "/bin:/usr/bin"
	}
	if got := capturedSearchPath([]string{"HOME=private"}); got != wantDefault {
		t.Fatal(got, wantDefault)
	}
	if got := capturedSearchPath([]string{"PATH="}); got != "" {
		t.Fatal("empty PATH changed", got)
	}
}
