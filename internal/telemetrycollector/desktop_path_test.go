package telemetrycollector

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDesktopSourceExecutableSameFileLogicalAlias(t *testing.T) {
	dir := t.TempDir()
	realRoot := filepath.Join(dir, "Cryptex", "WebKit.framework")
	logicalRoot := filepath.Join(dir, "System", "WebKit.framework")
	suffix := filepath.Join("Versions", "A", "XPCServices", "com.apple.WebKit.WebContent.xpc", "Contents", "MacOS", "com.apple.WebKit.WebContent")
	actual := filepath.Join(realRoot, suffix)
	logical := filepath.Join(logicalRoot, suffix)
	if err := os.MkdirAll(filepath.Dir(actual), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(logicalRoot), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(actual, []byte("owned private identity fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realRoot, logicalRoot); err != nil {
		t.Fatal(err)
	}
	if got := desktopSourceExecutable(actual, logicalRoot); got != logical {
		t.Fatalf("same-file source metadata alias lost: %q", got)
	}
	if got := desktopSourceExecutable(logical, logicalRoot); got != logical {
		t.Fatalf("original source path changed: %q", got)
	}
	copied := filepath.Join(dir, "FakeCryptex", "WebKit.framework", suffix)
	if err := os.MkdirAll(filepath.Dir(copied), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copied, []byte("owned private identity fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(dir, "outside")
	if err := os.WriteFile(outside, []byte("escape"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(realRoot, "escape")); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{copied, outside, realRoot + "-lookalike/" + suffix, realRoot + "/../WebKit.framework/" + suffix, filepath.Join(realRoot, "missing")} {
		if got := desktopSourceExecutable(path, logicalRoot); got != path {
			t.Errorf("unverified/escape/lookalike path became source alias: %q -> %q", path, got)
		}
	}
	// A resolved process executable points outside the trusted system framework;
	// an in-framework symlink to it is not a reason to classify that outside path.
	if got := desktopSourceExecutable(outside, logicalRoot); got != outside {
		t.Fatal(got)
	}
}
