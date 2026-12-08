package skills

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestCopyBundledCompletePackageAndSourceDestinationGuards(t *testing.T) {
	parent := t.TempDir()
	dest := filepath.Join(parent, "skill")
	ok, e := CopyBundledInto("correctness-review", dest)
	if e != nil || !ok {
		t.Fatal(ok, e)
	}
	for _, p := range []string{"SKILL.md", "references/correctness-hunt-list.md", "references/severity-and-finding.md", "assets/correctness-report.md", "scripts/seed-suspects.sh"} {
		b, e := os.ReadFile(filepath.Join(dest, p))
		if e != nil || len(b) == 0 {
			t.Fatal(p, e)
		}
	}
	info, e := os.Stat(filepath.Join(dest, "scripts", "seed-suspects.sh"))
	if e != nil || info.Mode().Perm() != 0755 {
		t.Fatal(info, e)
	}
	if _, e = CopyBundledInto("correctness-review", dest); !errors.Is(e, os.ErrExist) {
		t.Fatal("existing destination not rejected", e)
	}
	target := t.TempDir()
	link := filepath.Join(parent, "link")
	if e = os.Symlink(target, link); e != nil {
		t.Fatal(e)
	}
	if _, e = CopyBundledInto("correctness-review", link); !errors.Is(e, os.ErrInvalid) {
		t.Fatal("symlink destination", e)
	}
	for _, name := range []string{"", ".", "..", "../x", "a/b", "unknown-fixture-skill"} {
		p := filepath.Join(parent, "unknown")
		ok, e = CopyBundledInto(name, p)
		if e != nil || ok {
			t.Fatal(name, ok, e)
		}
		if _, e = os.Stat(p); !os.IsNotExist(e) {
			t.Fatal("unknown wrote destination", name, e)
		}
	}
}
