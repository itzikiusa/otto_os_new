package native

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// VerifyVendor proves the version metadata corresponds to the compiled inputs.
// It is test-only: the daemon does not embed or read C source files at runtime.
func VerifyVendor() error {
	data, err := os.ReadFile("tree-sitter/MANIFEST.json")
	if err != nil {
		return err
	}
	var manifest struct {
		Version, Origin, ArchiveSHA256 string
		Files                          map[string]string
	}
	if err = json.Unmarshal(data, &manifest); err != nil {
		return err
	}
	if manifest.Version != CoreVersion() || manifest.Origin != "https://static.crates.io/crates/tree-sitter/tree-sitter-0.27.1.crate" || len(manifest.ArchiveSHA256) != 64 || len(manifest.Files) < 30 {
		return fmt.Errorf("unexpected vendor provenance: %+v", manifest)
	}
	for name, want := range manifest.Files {
		if filepath.IsAbs(name) || strings.Contains(name, "\\") || filepath.Clean(name) != name || strings.HasPrefix(name, "../") {
			return fmt.Errorf("invalid manifest path %q", name)
		}
		content, err := os.ReadFile(filepath.Join("tree-sitter", name))
		if err != nil {
			return err
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != want {
			return fmt.Errorf("vendor checksum mismatch: %s", name)
		}
	}
	return filepath.WalkDir("tree-sitter", func(path string, entry os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			return nil
		}
		rel, err := filepath.Rel("tree-sitter", path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel != "MANIFEST.json" && manifest.Files[rel] == "" {
			return fmt.Errorf("unlisted vendor source: %s", rel)
		}
		if entry.Type()&os.ModeSymlink != 0 {
			return fmt.Errorf("vendor symlink: %s", rel)
		}
		return nil
	})
}
