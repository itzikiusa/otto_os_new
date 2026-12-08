package gitservice

import (
	"fmt"
	"os"
	"otto/internal/core"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const CollectionsDirectory = "collections"

type CollectionFile struct {
	Name    string `json:"name"`
	Content string `json:"content"`
}

func CollectionRelativePath(name string) string {
	safe := strings.NewReplacer("/", "_", `\`, "_").Replace(name)
	if !strings.HasSuffix(safe, ".json") {
		safe += ".json"
	}
	return CollectionsDirectory + "/" + safe
}
func ReadCollectionFiles(repo string) []CollectionFile {
	result := []CollectionFile{}
	dir := filepath.Join(repo, CollectionsDirectory)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() {
		return result
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return result
	}
	for _, entry := range entries {
		if filepath.Ext(entry.Name()) != ".json" || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err == nil && utf8.Valid(data) {
			result = append(result, CollectionFile{entry.Name(), string(data)})
		}
	}
	return result
}
func (g *LocalGit) WriteCollectionFiles(files []CollectionFile) error {
	dir := filepath.Join(g.path, CollectionsDirectory)
	if info, err := os.Lstat(dir); err == nil && !info.IsDir() {
		return invalid("refusing to write collections/: it is a symlink or not a directory")
	}
	targets := make([]string, len(files))
	for i, file := range files {
		absolute, err := g.confinedFile(file.Name, false)
		if err != nil {
			return err
		}
		targets[i] = absolute
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return core.Error{Kind: core.Internal, Detail: "create collections dir: " + err.Error()}
	}
	for i, file := range files {
		if err := writeViaRename(targets[i], []byte(file.Content)); err != nil {
			return core.Error{Kind: core.Internal, Detail: fmt.Sprintf("write %s: %v", file.Name, err)}
		}
	}
	return nil
}
func writeViaRename(absolute string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(absolute), "."+filepath.Base(absolute)+".otto-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	if _, err = temp.Write(data); err != nil {
		temp.Close()
		return err
	}
	if err = temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), absolute)
}
