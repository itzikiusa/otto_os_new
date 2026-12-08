package gitservice

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMCPEvidenceCapturedPATHOverridesAmbientWithoutSpawn(t *testing.T) {
	dir := t.TempDir()
	binary := filepath.Join(dir, "git")
	if e := os.WriteFile(binary, []byte("private fake bytes, never executed"), 0700); e != nil {
		t.Fatal(e)
	}
	for _, selection := range []string{"", binary, "tools/../literal-git"} {
		g := New(t.TempDir(), Options{GitBinary: selection, Environment: []string{"PATH=" + dir, "HOME=/captured-home"}})
		cmd, e := g.mcpEvidenceCommand(context.Background(), []string{"status", "--porcelain"})
		g.Close()
		if e != nil {
			t.Fatal(e)
		}
		want := selection
		if want == "" {
			want = binary
		}
		if cmd.Err != nil || cmd.Path != want || cmd.Cancel != nil {
			t.Fatalf("captured executable selection: got path=%q err=%v want=%q", cmd.Path, cmd.Err, want)
		}
		for _, v := range []string{"PATH=" + dir, "HOME=/captured-home", "GIT_TERMINAL_PROMPT=0", "GIT_PAGER=cat", "GIT_CONFIG_PARAMETERS="} {
			if !strings.Contains(strings.Join(cmd.Env, "\n"), v) {
				t.Fatal(cmd.Env)
			}
		}
	}
}
func TestMCPEvidenceRelativeCapturedPATHDoesNotBecomeRepoCWD(t *testing.T) {
	dir := t.TempDir()
	if e := os.WriteFile(filepath.Join(dir, "git"), []byte("private fake bytes, never executed"), 0700); e != nil {
		t.Fatal(e)
	}
	cwd, e := os.Getwd()
	if e != nil {
		t.Fatal(e)
	}
	relative, e := filepath.Rel(cwd, dir)
	if e != nil {
		t.Fatal(e)
	}
	g := New(t.TempDir(), Options{Environment: []string{"PATH=" + relative}})
	defer g.Close()
	cmd, e := g.mcpEvidenceCommand(context.Background(), []string{"status", "--porcelain"})
	if e != nil || cmd.Path != relative+"/git" || cmd.Dir != "" {
		t.Fatalf("relative PATH must resolve in inherited daemon cwd before Git -C: cmd=%+v err=%v", cmd, e)
	}
}
func TestMCPEvidenceExplicitBinaryIgnoresAmbientLookup(t *testing.T) {
	binary := filepath.Join(t.TempDir(), "trusted-not-executed-git")
	g := New(t.TempDir(), Options{GitBinary: binary, Environment: []string{"PATH=", "HOME=/captured-home"}})
	defer g.Close()
	cmd, e := g.mcpEvidenceCommand(context.Background(), []string{"status", "--porcelain"})
	if e != nil || cmd.Err != nil || cmd.Path != binary || cmd.Args[0] != binary || cmd.Cancel != nil {
		t.Fatalf("literal executable: cmd=%+v err=%v", cmd, e)
	}
}
