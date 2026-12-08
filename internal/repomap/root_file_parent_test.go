package repomap

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestExplicitRootFileSkipsManyAncestorIgnorePatterns(t *testing.T) {
	parent := t.TempDir()
	var excludes strings.Builder
	for i := 0; i < 4096; i++ {
		fmt.Fprintf(&excludes, "/unrelated-%04d/very/long/ancestor/path/that/cannot/filter/the/explicit/root/file/\n", i)
	}
	// A root file is admitted explicitly even if parent rules would ignore it
	// as a descendant. Rust ignore::Walk does not load those parent matchers.
	excludes.WriteString("/single.rs\n")
	write(t, parent, ".git/info/exclude", excludes.String())
	write(t, parent, ".ignore", "single.rs\n")
	write(t, parent, "single.rs", "fn only() {}")
	text, ok := Build(filepath.Join(parent, "single.rs"), DefaultOptions())
	if !ok || text != ":\n  1: fn only() {}" {
		t.Fatalf("explicit root-file map consumed unrelated parent ignores: %q, %v", text, ok)
	}
}
