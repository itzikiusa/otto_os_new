package filesystemhttp

import (
	"context"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// The first source mode is deliberately a named, pure-Go main file. Refuse
// package mode rather than producing an incomplete binary by ignoring peers.
func validateLocalGoDebugSource(ctx context.Context, file rootedIDEFile, fd *os.File) ([]string, error) {
	if strings.HasSuffix(file.name, "_test.go") || strings.HasPrefix(file.name, "_") || strings.HasPrefix(file.name, ".") {
		return nil, invalid("Go source Debug requires a non-test main file")
	}
	dir, err := file.dir.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		names, err := dir.Readdirnames(128)
		for _, other := range names {
			if other != file.name && strings.HasSuffix(other, ".go") && !strings.HasSuffix(other, "_test.go") &&
				!strings.HasPrefix(other, "_") && !strings.HasPrefix(other, ".") {
				return nil, invalid("Go source Debug currently supports a single main file")
			}
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
	}
	data, err := io.ReadAll(io.LimitReader(fd, maxIDEFileBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxIDEFileBytes {
		return nil, invalid("Go source Debug file is too large")
	}
	parsed, err := parser.ParseFile(token.NewFileSet(), file.path, data, parser.ParseComments)
	if err != nil {
		return nil, invalid("invalid Go debug source: " + err.Error())
	}
	if parsed.Name.Name != "main" {
		return nil, invalid("Go source Debug requires package main")
	}
	var imports []string
	for _, entry := range parsed.Imports {
		name, err := strconv.Unquote(entry.Path.Value)
		first, _, _ := strings.Cut(name, "/")
		if err != nil || !filepath.IsLocal(name) || filepath.Clean(name) != name || strings.Contains(first, ".") || name == "C" {
			return nil, invalid("Go source Debug supports standard-library imports only")
		}
		imports = append(imports, name)
	}
	for _, group := range parsed.Comments {
		for _, comment := range group.List {
			if strings.HasPrefix(comment.Text, "//go:embed") {
				return nil, invalid("Go source Debug does not support embedded paths")
			}
		}
	}
	return imports, nil
}
