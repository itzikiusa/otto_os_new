package sandbox

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Frozen pre-refactor production helper, renamed only. This differential oracle
// protects original profile bytes independently of the new shared builder.
func frozenAmbientToolPolicy(outDir string) Policy {
	p := Policy{Network: None}
	push := func(path string) {
		if path != "" {
			p.WritableRoots = append(p.WritableRoots, canonicalizeLenient(path))
		}
	}
	for _, path := range []string{outDir, os.TempDir(), "/tmp", "/private/tmp", "/private/var/folders"} {
		push(path)
	}
	if home, ok := os.LookupEnv("HOME"); ok {
		for _, rel := range []string{"Library/Application Support/Blender", "Library/Caches", ".config/blender", ".cache"} {
			push(filepath.Join(home, rel))
		}
	}
	p.WritableRoots = unique(p.WritableRoots)
	return p
}

func TestCapturedToolPolicyKeepsOriginalAmbientProfileBytes(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"absent-home", "empty-home", "normal-home", "raw-home", "empty-temp", "quoted-home"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("TMPDIR", filepath.Join(root, "temporary"))
			home := filepath.Join(root, "home")
			if name == "empty-home" {
				home = ""
			}
			if name == "raw-home" {
				home = filepath.Join(root, "alias") + "/.."
			}
			if name == "quoted-home" {
				home = filepath.Join(root, `home"quoted`)
			}
			t.Setenv("HOME", home)
			if name == "absent-home" {
				if err := os.Unsetenv("HOME"); err != nil {
					t.Fatal(err)
				}
			}
			if name == "empty-temp" {
				t.Setenv("TMPDIR", "")
			}
			var capturedHome *string
			if value, ok := os.LookupEnv("HOME"); ok {
				capturedHome = &value
			}
			temporary := os.TempDir()
			out := filepath.Join(root, "out")
			old := frozenAmbientToolPolicy(out).ToSBPL()
			if got := ForTool(out).ToSBPL(); got != old {
				t.Fatal("ambient source profile bytes changed", old, got)
			}
			captured := ForToolCaptured(out, temporary, capturedHome)
			if captured.ToSBPL() != old {
				t.Fatal("captured roots differ from same source environment profile", old, captured.ToSBPL())
			}
			t.Setenv("HOME", filepath.Join(root, "later-ambient-home"))
			t.Setenv("TMPDIR", filepath.Join(root, "later-ambient-temp"))
			if got := ForToolCaptured(out, temporary, capturedHome).ToSBPL(); got != old {
				t.Fatal("captured roots reread ambient environment", old, got)
			}
			if captured.Network != None || captured.MachServices != nil || len(captured.DenyRead) != 0 || len(captured.TrailingRules) != 0 {
				t.Fatal("new tool permissions were introduced", captured)
			}
		})
	}
}
func TestCapturedToolPolicyDistinguishesAbsentAndEmptyHomeAndSourceEmptyTemp(t *testing.T) {
	without := ForToolCaptured("/owned-out", "", nil)
	empty := ""
	withEmpty := ForToolCaptured("/owned-out", "", &empty)
	if len(withEmpty.WritableRoots) <= len(without.WritableRoots) {
		t.Fatal("present empty HOME lost source relative cache roots", without, withEmpty)
	}
	if strings.Contains(without.ToSBPL(), `(subpath "")`) {
		t.Fatal("source empty temporary root must be omitted")
	}
}
