package skillfiles

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/itzikiusa/otto-plugin-skills-lab/internal/rustutf8"
)

const (
	previewBytes = 2 * 1024 * 1024
	binaryBytes  = 8000
)

// Preview is the current Skills Lab file-open response, including the hash
// the host's existing writer accepts as an optimistic edit precondition.
type Preview struct {
	Path    string `json:"path"`
	Content string `json:"content"`
	Binary  bool   `json:"binary"`
	Hash    string `json:"hash"`
}

// ReadPreview hashes every byte from the same open file that supplies the
// preview. Otto passes the canonical target relative to its authorized skill
// directory and the original requested path it exposes to the editor.
func ReadPreview(ctx context.Context, root, relative, requested string) (Preview, error) {
	if !filepath.IsAbs(root) || !filepath.IsLocal(relative) || !validRequestedPath(requested) {
		return Preview{}, errors.New("invalid skill file scope")
	}
	directory, err := os.OpenRoot(root)
	if err != nil {
		return Preview{}, err
	}
	defer directory.Close()
	file, err := directory.Open(relative)
	if err != nil {
		return Preview{}, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return Preview{}, errors.New("skill file is unavailable")
	}

	hash := sha256.New()
	var preview strings.Builder
	preview.Grow(int(min(info.Size(), previewBytes)))
	source := fileReader{ctx: ctx, file: file}
	if _, err := io.Copy(io.MultiWriter(hash, &preview), io.LimitReader(source, previewBytes)); err != nil {
		return Preview{}, err
	}
	if _, err := io.Copy(hash, source); err != nil {
		return Preview{}, err
	}
	content := preview.String()
	binary := strings.IndexByte(content[:min(len(content), binaryBytes)], 0) >= 0
	if !utf8.ValidString(content) {
		content = rustutf8.Lossy([]byte(content))
	}
	return Preview{Path: requested, Content: content, Binary: binary, Hash: hex.EncodeToString(hash.Sum(nil))}, nil
}

type fileReader struct {
	ctx  context.Context
	file *os.File
}

func (reader fileReader) Read(data []byte) (int, error) {
	if err := reader.ctx.Err(); err != nil {
		return 0, err
	}
	return reader.file.Read(data)
}

func validRequestedPath(path string) bool {
	for _, segment := range strings.Split(strings.TrimSpace(path), "/") {
		if segment == "" || segment == "." || segment == ".." {
			return false
		}
		for _, c := range segment {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '-' || c == '_') {
				return false
			}
		}
	}
	return true
}
