package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSelectedCLIDuplicateSelectorsAreAmbiguous(t *testing.T) {
	for _, extra := range [][]string{
		{"--selected-prepared-dir", "/private/one", "--selected-prepared-dir", "/private/two", "--selected-prepared-sha", strings.Repeat("a", 64)},
		{"--selected-prepared-dir=/private/one", "--selected-prepared-dir=/private/one", "--selected-prepared-sha=" + strings.Repeat("a", 64)},
		{"--selected-prepared-dir", "/private/one", "--selected-prepared-sha", strings.Repeat("a", 64), "--selected-prepared-sha", strings.Repeat("b", 64)},
	} {
		profile := filepath.Join(t.TempDir(), "untouched")
		var out, diagnostic bytes.Buffer
		code := run(context.Background(), append([]string{"--data-dir", profile}, extra...), &out, &diagnostic)
		if code != 2 {
			t.Fatal("ambiguous selection accepted", code, diagnostic.String())
		}
		if _, err := os.Lstat(profile); !os.IsNotExist(err) {
			t.Fatal("ambiguous selection created target", err)
		}
	}
}
