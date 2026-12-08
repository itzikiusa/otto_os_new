package lsp

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRegistrySourceTenLanguagesFallbackAndFileDetection(t *testing.T) {
	d := t.TempDir()
	for _, name := range []string{"pylsp", "css-languageserver", "typescript-language-server"} {
		if e := os.WriteFile(filepath.Join(d, name), nil, 0600); e != nil {
			t.Fatal(e)
		}
	}
	r := NewRegistry([]string{"PATH=" + d})
	all := r.DetectAll()
	if len(all) != 10 {
		t.Fatal(len(all))
	}
	if all[0].Lang != "go" || all[0].Available || all[0].Command != "gopls" {
		t.Fatal(all[0])
	}
	if !all[1].Available || all[1].Command != filepath.Join(d, "pylsp") || len(all[1].Args) != 0 {
		t.Fatal(all[1])
	}
	if all[2].Command != all[3].Command || !all[2].Available {
		t.Fatal(all[2:4])
	}
	if all[4].Command != filepath.Join(d, "css-languageserver") || len(all[4].Args) != 1 {
		t.Fatal(all[4])
	}
	if _, ok := r.Resolve("Go"); ok {
		t.Fatal("language casing changed")
	}
	if all[6].InstallCommand != nil {
		t.Fatal("java invented installer")
	}
	if all[9].Extensions[0] != ".rs" {
		t.Fatal(all[9])
	}
}
