package libraryhttp

import (
	"os"
	"path/filepath"
	"regexp"
	"testing"

	"otto/internal/contextengine"
)

func TestOrdinaryLibrarySkillDeleteBacksUpBeforeRemoving(t *testing.T) {
	const route = "/api/v1/library/skills/method"
	const body = "---\nversion: 1\n---\nLibrary fixture\n"
	const support = "# Support\nKeep the spaces.  \n"

	t.Run("whole tree stays recoverable and repeat does not back up twice", func(t *testing.T) {
		f := setup(t)
		if err := f.lib.PutSkill("method", body); err != nil {
			t.Fatal(err)
		}
		file := filepath.Join(f.lib.Root, "skills", "method", "notes", "proof.md")
		writeFixture(t, file, support)
		if err := os.Chmod(file, 0600); err != nil {
			t.Fatal(err)
		}
		backup := filepath.Join(f.lib.Root, "skills-backup")
		for _, name := range []string{"method-1", "method-2", "method-3", "method-4", "method-5-1-01234567890123456789012345"} {
			writeFixture(t, filepath.Join(backup, name, "SKILL.md"), "retained fixture")
		}
		f.as("admin")
		mustCode(t, call(f, "DELETE", route, "", ""), 403)
		f.as("root")
		mustCode(t, call(f, "GET", route, "", ""), 200)
		mustCode(t, call(f, "DELETE", route, "", ""), 204)
		mustCode(t, call(f, "GET", route, "", ""), 404)
		entries, err := os.ReadDir(backup)
		if err != nil {
			t.Fatal(err)
		}
		fresh := regexp.MustCompile(`^method-[0-9]+-[0-9A-Za-z]{26}$`)
		var saved string
		for _, entry := range entries {
			if fresh.MatchString(entry.Name()) {
				saved = filepath.Join(backup, entry.Name())
			}
		}
		if saved == "" || len(entries) != 4 {
			t.Fatalf("expected one new backup, two newest legacy backups, and the neighbor: %v", entries)
		}
		for _, kept := range []string{"method-3", "method-4", "method-5-1-01234567890123456789012345"} {
			if _, err := os.Stat(filepath.Join(backup, kept, "SKILL.md")); err != nil {
				t.Fatal(err)
			}
		}
		for name, expected := range map[string]string{"SKILL.md": body, "notes/proof.md": support} {
			got, err := os.ReadFile(filepath.Join(saved, name))
			if err != nil || string(got) != expected {
				t.Fatalf("backup of %s = %q (%v)", name, got, err)
			}
		}
		info, err := os.Stat(filepath.Join(saved, "notes", "proof.md"))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("backup lost original file mode: %v (%v)", info, err)
		}
		mustCode(t, call(f, "DELETE", route, "", ""), 204)
		if repeated, err := os.ReadDir(backup); err != nil || len(repeated) != len(entries) {
			t.Fatalf("absent delete changed backups: %v (%v)", repeated, err)
		}
	})

	t.Run("backup failure preserves library and provider", func(t *testing.T) {
		f := setup(t)
		if err := f.lib.PutSkill("method", body); err != nil {
			t.Fatal(err)
		}
		owner := filepath.Join(f.env["HOME"], ".claude", "skills")
		provider := filepath.Join(owner, "method", "SKILL.md")
		writeFixture(t, provider, support)
		if err := contextengine.WriteManifest(owner, []string{"method"}); err != nil {
			t.Fatal(err)
		}
		sentinel := filepath.Join(f.lib.Root, "skills-backup")
		writeFixture(t, sentinel, "backup is blocked")
		mustCode(t, call(f, "DELETE", route, "", ""), 400)
		mustCode(t, call(f, "GET", route, "", ""), 200)
		for path, expected := range map[string]string{
			filepath.Join(f.lib.Root, "skills", "method", "SKILL.md"): body,
			provider: support,
			sentinel: "backup is blocked",
		} {
			got, err := os.ReadFile(path)
			if err != nil || string(got) != expected {
				t.Fatalf("failed delete altered %s: %q (%v)", path, got, err)
			}
		}
		if names, err := contextengine.ReadManifestChecked(owner); err != nil || len(names) != 1 || names[0] != "method" {
			t.Fatal(names, err)
		}
	})
}
