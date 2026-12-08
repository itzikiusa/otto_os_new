package slashcommands

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSourceListBuiltinsProjectAndUser(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "home")
	cwd := filepath.Join(root, "project")
	codex := filepath.Join(root, "codex")
	write := func(p, s string) {
		t.Helper()
		os.MkdirAll(filepath.Dir(p), 0700)
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(filepath.Join(home, ".claude/commands/commit.md"), "---\ndescription: user\n---\n")
	write(filepath.Join(cwd, ".claude/commands/commit.md"), "---\ndescription: Project commit\n---\n")
	write(filepath.Join(home, ".claude/commands/frontend/component.md"), "# Make a Svelte component\n\nsteps")
	write(filepath.Join(home, ".claude/skills/pr/SKILL.md"), "---\nname: pr\ndescription: Open a PR\n---\n")
	out := List("claude", cwd, home, codex)
	by := map[string]Command{}
	for _, c := range out {
		by[c.Name] = c
	}
	if by["compact"].Source != "builtin" || by["commit"].Description != "Project commit" || by["commit"].Source != "project" || by["frontend:component"].Description != "Make a Svelte component" || by["pr"].Description != "Open a PR" {
		t.Fatal(out)
	}
	write(filepath.Join(codex, "skills/x/SKILL.md"), strings.Repeat("é", 161))
	co := List("codex", cwd, home, codex)
	found := false
	for _, c := range co {
		if c.Name == "x" {
			found = true
			if len([]rune(c.Description)) != 160 || !strings.HasSuffix(c.Description, "…") {
				t.Fatal(c)
			}
		}
	}
	if !found || len(List("unknown", cwd, home, codex)) != 0 {
		t.Fatal(co)
	}
}
