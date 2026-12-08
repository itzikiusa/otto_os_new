package repomap

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Compare observable ignore decisions with the unchanged glob compiler, rather
// than inspecting whether a pattern happened to use a particular storage form.
func TestAnchoredLiteralIgnoreDecisionsMatchCompiledReference(t *testing.T) {
	base := t.TempDir()
	sets := []struct {
		name  string
		lines []string
	}{
		{"literal", []string{"/literal.rs", "/nested/name.rs", "/directory/", "/unicodé.rs", "/file(1)+name.rs", "/trailing-space.rs ", "/carriage.rs\r", "/double//slash.rs", "/"}},
		{"fallback-and-priority", []string{"#comment", "", "*.rs", "!/allowed.rs", "/literal.rs", "!/literal.rs", "/directory/", `\#escaped.rs`, `/escaped\ space.rs`, "/glob?.rs", "/class[ab].rs", "/{one,two}.rs", "/**/deep.rs", "/invalid[.rs", "\xff"}},
		{"later-literal-overrides-allow", []string{"*.rs", "!/literal.rs", "/literal.rs", "!/directory/allowed.rs"}},
	}
	paths := []struct {
		name string
		dir  bool
	}{
		{"literal.rs", false}, {"nested/literal.rs", false}, {"nested/name.rs", false}, {"directory", true}, {"directory", false}, {"directory/allowed.rs", false}, {"unicodé.rs", false}, {"file(1)+name.rs", false}, {"trailing-space.rs", false}, {"carriage.rs", false}, {"double/slash.rs", false}, {"allowed.rs", false}, {"#escaped.rs", false}, {"escaped space.rs", false}, {"globa.rs", false}, {"classa.rs", false}, {"one.rs", false}, {"two.rs", false}, {"nested/deep.rs", false}, {"invalid[.rs", false}, {"invalid-\xff.rs", false}, {"other.txt", false},
	}
	for _, set := range sets {
		t.Run(set.name, func(t *testing.T) {
			contents := strings.Join(set.lines, "\n") + "\n"
			path := filepath.Join(base, "rules-"+set.name)
			if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			actual := readPatterns(path)
			var reference []ignorePattern
			for _, line := range strings.Split(contents, "\n") {
				line = strings.TrimSuffix(line, "\r")
				if pattern, ok := compileIgnore(line); ok {
					reference = append(reference, pattern)
				}
			}
			for _, input := range paths {
				path := filepath.Join(base, input.name)
				got := matchPatterns(actual, base, path, input.dir)
				want := matchPatterns(reference, base, path, input.dir)
				if got != want {
					t.Fatalf("%q dir=%v: got decision %d, compiled reference %d", input.name, input.dir, got, want)
				}
			}
		})
	}
}

func largeAnchoredIgnoreRepository(tb testing.TB) string {
	tb.Helper()
	base, err := os.MkdirTemp("/tmp", "otto-repomap-large-ignore-")
	if err != nil {
		tb.Fatal(err)
	}
	tb.Cleanup(func() {
		if err := os.RemoveAll(base); err != nil {
			tb.Errorf("remove owned ignore repository: %v", err)
		}
	})
	home := filepath.Join(base, "home")
	repo := filepath.Join(base, "repo")
	if err := os.MkdirAll(filepath.Join(repo, ".git", "info"), 0700); err != nil {
		tb.Fatal(err)
	}
	if err := os.MkdirAll(home, 0700); err != nil {
		tb.Fatal(err)
	}
	tb.Setenv("HOME", home)
	tb.Setenv("XDG_CONFIG_HOME", filepath.Join(home, ".config"))
	tb.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(home, "global-config"))
	tb.Setenv("GIT_CONFIG_SYSTEM", filepath.Join(home, "system-config"))
	var excludes strings.Builder
	for i := 0; i < 4096; i++ {
		fmt.Fprintf(&excludes, "/generated-%04d/long/scoped/entry/that/cannot/match/our/kept/repository/definition.rs\n", i)
	}
	excludes.WriteString("/blocked.rs\n/blocked-directory/\n")
	files := map[string]string{
		".git/info/exclude":         excludes.String(),
		"kept.rs":                   "fn retained_definition() {}\n",
		"blocked.rs":                "fn excluded_definition() {}\n",
		"blocked-directory/code.rs": "fn excluded_directory_definition() {}\n",
	}
	for relative, contents := range files {
		path := filepath.Join(repo, relative)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			tb.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0600); err != nil {
			tb.Fatal(err)
		}
	}
	return repo
}

func TestDirectoryWithManyAnchoredExcludesKeepsDefinitionsWithinSourceBudget(t *testing.T) {
	root := largeAnchoredIgnoreRepository(t)
	text, ok := Build(root, DefaultOptions())
	if !ok || !strings.Contains(text, "retained_definition") {
		t.Fatalf("source-default budget lost the kept definition behind unrelated excludes: %q, %v", text, ok)
	}
	if strings.Contains(text, "excluded_definition") || strings.Contains(text, "excluded_directory_definition") {
		t.Fatalf("large ignore file stopped filtering matching entries: %q", text)
	}
}

func BenchmarkDirectoryWithManyAnchoredExcludes(b *testing.B) {
	root := largeAnchoredIgnoreRepository(b)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		text, ok := Build(root, DefaultOptions())
		if !ok || !strings.Contains(text, "retained_definition") || strings.Contains(text, "excluded_definition") || strings.Contains(text, "excluded_directory_definition") {
			b.Fatalf("source-default map/filter contract failed: %q, %v", text, ok)
		}
	}
}
