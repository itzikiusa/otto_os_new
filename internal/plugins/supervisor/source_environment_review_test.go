package supervisor

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

func TestPluginSourceExecutableCapturedPATHWithoutSpawn(t *testing.T) {
	root := t.TempDir()
	for _, d := range []string{"bad", "good", "real/deep", "real/bin", "directory/private-plugin"} {
		if e := os.MkdirAll(filepath.Join(root, d), 0700); e != nil {
			t.Fatal(e)
		}
	}
	for _, tc := range []struct {
		path string
		mode os.FileMode
	}{{"private-plugin", 0700}, {"bad/private-plugin", 0600}, {"good/private-plugin", 0700}, {"real/bin/private-plugin", 0700}} {
		if e := os.WriteFile(filepath.Join(root, tc.path), []byte("never executed"), tc.mode); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(filepath.Join(root, "real/deep"), filepath.Join(root, "alias")); e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name    string
		env     []string
		want    string
		failure error
	}{
		{"captured", []string{"PATH=" + root + "/good"}, root + "/good/private-plugin", nil},
		{"relative-and-denied", []string{"PATH=bad:good"}, root + "/good/private-plugin", nil},
		{"empty", []string{"PATH="}, root + "/./private-plugin", nil},
		{"empty-first", []string{"PATH=:good"}, root + "/./private-plugin", nil},
		{"duplicate-last", []string{"PATH=bad", "PATH=good"}, root + "/good/private-plugin", nil},
		{"symlink-parent", []string{"PATH=alias/../bin"}, root + "/alias/../bin/private-plugin", nil},
		{"nonexecutable", []string{"PATH=bad:missing"}, "", syscall.EACCES},
		{"directory", []string{"PATH=directory"}, "", syscall.EACCES},
		{"missing", []string{"PATH=missing"}, "", syscall.ENOENT},
		{"absent-path", []string{}, "", syscall.ENOENT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			argv := []string{"private-plugin", "--literal"}
			cmd, e := prepareCommand(Command{Argv: argv, Dir: root, Env: tc.env, Stdout: io.Discard, Stderr: io.Discard})
			if tc.failure != nil {
				if !errors.Is(e, tc.failure) {
					t.Fatalf("err%v want%v", e, tc.failure)
				}
				return
			}
			if e != nil {
				t.Fatal(e)
			}
			if cmd.Path != tc.want || cmd.Err != nil || !reflect.DeepEqual(cmd.Args, argv) || !reflect.DeepEqual(cmd.Env, tc.env) || cmd.Dir != root {
				t.Fatalf("command path%q args%q env%q err%v", cmd.Path, cmd.Args, cmd.Env, cmd.Err)
			}
		})
	}
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	relative, e := filepath.Rel(cwd, root)
	if e != nil {
		t.Fatal(e)
	}
	cmd, e := prepareCommand(Command{Argv: []string{"private-plugin"}, Dir: relative, Env: []string{"PATH=good"}})
	if e != nil {
		t.Fatal(e)
	}
	if cmd.Path != cwd+string(os.PathSeparator)+relative+"/good/private-plugin" {
		t.Fatalf("relative source command interpreted against child cwd twice: %q", cmd.Path)
	}
	for _, program := range []string{"literal/../absent", root + "/absent"} {
		cmd, e := prepareCommand(Command{Argv: []string{program, "arg"}, Dir: root, Env: []string{"PATH="}})
		if e != nil || cmd.Path != program || cmd.Args[0] != program {
			t.Fatalf("explicit source program changed: %q %#v %v", program, cmd, e)
		}
	}
}
