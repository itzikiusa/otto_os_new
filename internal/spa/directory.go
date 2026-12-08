package spa

import (
	"io"
	"io/fs"
	"os"
)

// Directory provides the same virtual asset names as an embedded loader while
// reading a development build's current bytes on every request. os.Root keeps
// symlink traversal confined to the configured root rather than exposing files
// through an ordinary filepath.Join / ReadFile fallback.
type Directory struct{ root *os.Root }

func NewDirectory(path string) (*Directory, error) {
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	return &Directory{root: root}, nil
}
func (d *Directory) Close() error { return d.root.Close() }

func (d *Directory) Load(name string) ([]byte, bool) {
	// Embedded names never contain empty, dot or parent segments. Do not clean
	// such names into real assets; misses retain the source fallback decision.
	if !fs.ValidPath(name) || name == "." {
		return nil, false
	}
	file, err := d.root.Open(name)
	if err != nil {
		return nil, false
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return nil, false
	}
	data, err := io.ReadAll(file)
	return data, err == nil
}
