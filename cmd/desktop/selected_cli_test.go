package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedCLIRejectsIncompleteAmbiguousAndUnownedSelectors(t *testing.T) {
	for _, extra := range [][]string{
		{"--selected-prepared-dir", "/private/selected"},
		{"--selected-prepared-sha", strings.Repeat("a", 64)},
		{"--selected-prepared-dir", "relative", "--selected-prepared-sha", strings.Repeat("a", 64)},
		{"--selected-prepared-dir", "/private/selected", "--selected-prepared-sha", strings.Repeat("A", 64)},
		{"--selected-prepared-dir", "/private/selected", "--selected-prepared-sha", "bad"},
	} {
		profile := filepath.Join(t.TempDir(), "never-created")
		args := append([]string{"--data-dir", profile}, extra...)
		var out, diagnostic bytes.Buffer
		if code := run(context.Background(), args, &out, &diagnostic); code != 2 {
			t.Fatal(args, code, diagnostic.String())
		}
		if _, err := os.Lstat(profile); !os.IsNotExist(err) {
			t.Fatal("rejected selection mutated profile", err)
		}
	}
}
func TestSelectedCLIExplicitPairReachesSelectedBoundaryBeforeDaemon(t *testing.T) {
	base := t.TempDir()
	profile := filepath.Join(base, "never-created-profile")
	selection := filepath.Join(base, "missing-selection")
	ui := filepath.Join(base, "ui")
	if err := os.Mkdir(ui, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ui, "index.html"), []byte("<main>fixture</main>"), 0600); err != nil {
		t.Fatal(err)
	}
	var out, diagnostic bytes.Buffer
	code := run(context.Background(), []string{"--data-dir", profile, "--ui-dir", ui, "--selected-prepared-dir", selection, "--selected-prepared-sha", strings.Repeat("a", 64)}, &out, &diagnostic)
	if code != 1 || !strings.Contains(diagnostic.String(), "selected prepared") {
		t.Fatalf("explicit selection did not reach pre-daemon selected loader: code %d, diagnostic %q", code, diagnostic.String())
	}
	if _, err := os.Lstat(profile); !os.IsNotExist(err) {
		t.Fatal("unqualified selected boundary created a profile", err)
	}
}
