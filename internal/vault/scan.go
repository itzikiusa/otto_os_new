package vault

import (
	"errors"
	"os"
	"otto/internal/secretpaths"
	"sort"
	"strings"
	"time"
)

const MaxFTSBytes = 4 * 1024 * 1024

type WalkEntry struct {
	Rel           string
	Size, MtimeNS int64
}
type WalkResult struct {
	Complete     bool
	Directories  []string
	Notes, Files []WalkEntry
}

func IsSkippedDir(name string) bool { return strings.HasPrefix(name, ".") || name == "node_modules" }
func joinPath(root, rel string) string {
	if root == "" {
		return rel
	}
	if strings.HasSuffix(root, "/") {
		return root + rel
	}
	return root + "/" + rel
}
func mtime(info os.FileInfo) int64 {
	t := info.ModTime()
	if t.Before(time.Unix(0, 0)) {
		return 0
	}
	return int64(uint64(t.Unix())*1_000_000_000 + uint64(t.Nanosecond()))
}
func Walk(root string) (WalkResult, error) { return walkWithPolicy(root, secretpaths.Current()) }
func walkWithPolicy(root string, policy *secretpaths.ProtectedSet) (WalkResult, error) {
	out := WalkResult{Complete: true, Directories: []string{}, Notes: []WalkEntry{}, Files: []WalkEntry{}}
	filter := !policy.InProtectedDir(root)
	type directory struct{ path, rel string }
	stack := []directory{{root, ""}}
	for len(stack) > 0 {
		current := stack[len(stack)-1]
		relDir := current.rel
		stack = stack[:len(stack)-1]
		dir := current.path
		entries, e := os.ReadDir(dir)
		if e != nil {
			out.Complete = false
		}
		for _, entry := range entries {
			name := lossyUTF8([]byte(entry.Name()))
			path := joinPath(dir, entry.Name())
			meta, e := entry.Info()
			if e != nil {
				out.Complete = false
				continue
			}
			rel := name
			if relDir != "" {
				rel = relDir + "/" + name
			}
			if meta.IsDir() {
				if !IsSkippedDir(name) && !(filter && policy.IsProtectedDir(path, secretpaths.MetadataID(meta))) {
					out.Directories = append(out.Directories, rel)
					stack = append(stack, directory{path, rel})
				}
				continue
			}
			if strings.HasPrefix(name, ".") || (filter && policy.IsDeniedFile(path)) {
				continue
			}
			if !meta.Mode().IsRegular() {
				continue
			}
			v := WalkEntry{strings.ReplaceAll(rel, `\`, "/"), meta.Size(), mtime(meta)}
			if strings.HasSuffix(sourceLower(name), ".md") {
				out.Notes = append(out.Notes, v)
			} else {
				out.Files = append(out.Files, v)
			}
		}
	}
	sort.Slice(out.Notes, func(i, j int) bool { return out.Notes[i].Rel < out.Notes[j].Rel })
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Rel < out.Files[j].Rel })
	return out, nil
}
func childDirectories(root, rel string, policy *secretpaths.ProtectedSet) ([]string, error) {
	filter := !policy.InProtectedDir(root)
	dir := root
	for _, part := range strings.Split(rel, "/") {
		if part == "" {
			continue
		}
		if IsSkippedDir(part) {
			return []string{}, nil
		}
		dir = joinPath(dir, part)
		meta, e := os.Lstat(dir)
		if errors.Is(e, os.ErrNotExist) {
			return []string{}, nil
		}
		if e != nil {
			return nil, e
		}
		if !meta.IsDir() || (filter && policy.IsProtectedDir(dir, secretpaths.MetadataID(meta))) {
			return []string{}, nil
		}
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return nil, e
	}
	out := []string{}
	for _, entry := range entries {
		name := lossyUTF8([]byte(entry.Name()))
		if IsSkippedDir(name) || !entry.IsDir() {
			continue
		}
		meta, e := entry.Info()
		if e != nil {
			return nil, e
		}
		if meta.IsDir() && !(filter && policy.IsProtectedDir(joinPath(dir, entry.Name()), secretpaths.MetadataID(meta))) {
			p := name
			if rel != "" {
				p = rel + "/" + name
			}
			out = append(out, p)
		}
	}
	return out, nil
}
func ExactRegularFile(root, rel string) (bool, error) {
	dir := root
	parts := strings.Split(rel, "/")
	for i, part := range parts {
		entries, e := os.ReadDir(dir)
		if errors.Is(e, os.ErrNotExist) {
			return false, nil
		}
		if e != nil {
			return false, e
		}
		var found os.DirEntry
		for _, entry := range entries {
			if entry.Name() == part {
				found = entry
				break
			}
		}
		if found == nil {
			return false, nil
		}
		if i == len(parts)-1 {
			return found.Type().IsRegular(), nil
		}
		if !found.IsDir() {
			return false, nil
		}
		dir = joinPath(dir, part)
	}
	return false, nil
}
func Diff(disk []WalkEntry, indexed []Signature) ([]string, []string) {
	idx := map[string]Signature{}
	for _, s := range indexed {
		idx[s.Path] = s
	}
	seen := map[string]bool{}
	changed, removed := []string{}, []string{}
	for _, d := range disk {
		seen[d.Rel] = true
		if old, ok := idx[d.Rel]; !ok || old.Size != d.Size || old.MtimeNS != d.MtimeNS {
			changed = append(changed, d.Rel)
		}
	}
	for _, s := range indexed {
		if !seen[s.Path] {
			removed = append(removed, s.Path)
		}
	}
	return changed, removed
}
