// Package skillfiles lists a host-authorized Otto library skill directory.
package skillfiles

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/rustutf8"
)

type Entry struct {
	Path   string `json:"path"`
	Size   uint64 `json:"size"`
	Binary bool   `json:"binary"`
}

// List returns the native Skills Lab file tree. The worker may inspect only
// files under the skill root, and never follows a directory entry's symlink.
func List(path string) ([]Entry, error) {
	return ListContext(context.Background(), path)
}

// ListContext stops walking once the supervising host cancels the request.
func ListContext(ctx context.Context, path string) ([]Entry, error) {
	if !filepath.IsAbs(path) {
		return nil, errors.New("an absolute skill directory is required")
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	out := []Entry{}
	collect(ctx, root, "", &out)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	slices.SortStableFunc(out, func(a, b Entry) int { return cmp.Compare(a.Path, b.Path) })
	return out, nil
}

func collect(ctx context.Context, root *os.Root, prefix string, out *[]Entry) {
	dir, err := root.Open(".")
	if err != nil {
		return
	}
	entries, _ := dir.ReadDir(-1)
	_ = dir.Close()
	for _, entry := range entries {
		if ctx.Err() != nil {
			return
		}
		name := entry.Name()
		rel := filepath.Join(prefix, name)
		if entry.IsDir() {
			if child, err := root.OpenRoot(name); err == nil {
				collect(ctx, child, rel, out)
				_ = child.Close()
			}
		} else if entry.Type().IsRegular() {
			item := inspect(root, name)
			item.Path = strings.ReplaceAll(rustutf8.Lossy([]byte(rel)), `\`, "/")
			*out = append(*out, item)
		}
	}
}

func inspect(root *os.Root, name string) Entry {
	file, err := root.Open(name)
	if err != nil {
		info, _ := root.Lstat(name)
		if info != nil && info.Size() >= 0 {
			return Entry{Size: uint64(info.Size())}
		}
		return Entry{}
	}
	defer file.Close()
	var item Entry
	if info, err := file.Stat(); err == nil && info.Size() >= 0 {
		item.Size = uint64(info.Size())
	}
	var head [512]byte
	n, err := file.Read(head[:])
	item.Binary = err == nil && bytes.IndexByte(head[:n], 0) >= 0
	return item
}
