package tailer

import (
	"bytes"
	"fmt"
	"io"
	"math"
	"os"
	"otto/internal/transcript"
	"strings"
)

type File struct {
	Path string
	Size uint64
}
type Line[T any] struct {
	Offset uint64
	Value  T
}
type Window[T any] struct {
	Lines    []Line[T]
	Consumed uint64
	More     bool
}

// ReadLinesWindow consumes complete lines only. It widens a giant single line
// instead of wedging its source cursor, matching otto-usage/driver.rs exactly.
func ReadLinesWindow[T any](path string, cursor, size, window uint64, parse func(string) *T) (*Window[T], error) {
	if window == 0 {
		return nil, fmt.Errorf("usage read window must be positive")
	}
	if size <= cursor {
		return nil, nil
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	if cursor > math.MaxInt64 {
		return nil, fmt.Errorf("usage cursor exceeds file offset")
	}
	if _, e = f.Seek(int64(cursor), io.SeekStart); e != nil {
		return nil, e
	}
	var buf []byte
	var lastNL int
	var end uint64
	for {
		end = size
		if window <= math.MaxUint64-cursor && cursor+window < end {
			end = cursor + window
		}
		want := end - cursor
		if want > uint64(int(^uint(0)>>1)) {
			return nil, fmt.Errorf("usage window exceeds addressable memory")
		}
		have := len(buf)
		buf = append(buf, make([]byte, int(want)-have)...)
		if _, e = io.ReadFull(f, buf[have:]); e != nil {
			return nil, e
		}
		lastNL = bytes.LastIndexByte(buf, '\n')
		if lastNL >= 0 {
			break
		}
		if end >= size {
			return nil, nil
		}
		if window > math.MaxUint64/2 {
			window = math.MaxUint64
		} else {
			window *= 2
		}
	}
	buf = buf[:lastNL+1]
	consumed := cursor + uint64(len(buf))
	text := transcript.LossyUTF8(buf)
	out := []Line[T]{}
	offset := cursor
	for len(text) > 0 {
		i := strings.IndexByte(text, '\n')
		if i < 0 {
			break
		}
		line := text[:i+1]
		start := offset
		offset += uint64(len(line))
		if v := parse(line); v != nil {
			out = append(out, Line[T]{start, *v})
		}
		text = text[i+1:]
	}
	return &Window[T]{out, consumed, end < size}, nil
}
func components(path string) []string {
	out := []string{}
	if strings.HasPrefix(path, "/") {
		out = append(out, "/")
	}
	for i, part := range strings.Split(path, "/") {
		if part != "" && (part != "." || i == 0 && len(out) == 0) {
			out = append(out, part)
		}
	}
	return out
}
func fileName(path string) string {
	parts := components(path)
	if len(parts) == 0 {
		return ""
	}
	name := parts[len(parts)-1]
	if name == "/" || name == "." || name == ".." {
		return ""
	}
	return name
}
func fileStem(path string) string {
	name := fileName(path)
	if i := strings.LastIndexByte(name, '.'); i > 0 {
		return name[:i]
	}
	return name
}
func jsonl(path string) bool {
	name := fileName(path)
	i := strings.LastIndexByte(name, '.')
	return i > 0 && name[i+1:] == "jsonl"
}
func relativeParts(root, path string) ([]string, bool) {
	if !transcript.PathStartsWith(path, root) {
		return nil, false
	}
	a, b := components(root), components(path)
	return b[len(a):], true
}
func IsClaudeTranscript(root, path string) bool {
	parts, ok := relativeParts(root, path)
	if !ok || !jsonl(path) {
		return false
	}
	return len(parts) == 2 || len(parts) == 4 && parts[2] == "subagents"
}
func IsCodexRollout(root, path string) bool {
	parts, ok := relativeParts(root, path)
	return ok && len(parts) == 4 && jsonl(path) && strings.HasPrefix(fileName(path), "rollout-")
}
func ClaudeSessionStem(path string) string {
	parent := transcript.ParentPath(path)
	if parent != nil && fileName(*parent) == "subagents" {
		if p := transcript.ParentPath(*parent); p != nil {
			if sid := fileName(*p); sid != "" {
				return transcript.LossyUTF8([]byte(sid))
			}
		}
	}
	return transcript.LossyUTF8([]byte(fileStem(path)))
}
func CodexThreadUUID(path string) string {
	stem := transcript.LossyUTF8([]byte(fileStem(path)))
	parts := strings.Split(stem, "-")
	if len(parts) >= 5 {
		return strings.Join(parts[len(parts)-5:], "-")
	}
	return stem
}
func entries(dir string) []os.DirEntry {
	f, e := os.Open(dir)
	if e != nil {
		return nil
	}
	defer f.Close()
	items, _ := f.ReadDir(-1)
	return items
}
func subdirs(dir string) []string {
	out := []string{}
	for _, entry := range entries(dir) {
		if entry.IsDir() {
			out = append(out, transcript.JoinPath(dir, entry.Name()))
		}
	}
	return out
}
func files(dir string, nameOK func(string) bool) []File {
	out := []File{}
	for _, entry := range entries(dir) {
		path := transcript.JoinPath(dir, entry.Name())
		if !jsonl(path) || !nameOK(entry.Name()) {
			continue
		}
		md, e := os.Stat(path)
		if e != nil {
			continue
		}
		out = append(out, File{path, uint64(md.Size())})
	}
	return out
}
func ListClaudeFiles(root string) []File {
	out := []File{}
	for _, project := range subdirs(root) {
		out = append(out, files(project, func(string) bool { return true })...)
		for _, session := range subdirs(project) {
			out = append(out, files(transcript.JoinPath(session, "subagents"), func(string) bool { return true })...)
		}
	}
	return out
}
func ListCodexFiles(root string) []File {
	out := []File{}
	for _, year := range subdirs(root) {
		for _, month := range subdirs(year) {
			for _, day := range subdirs(month) {
				out = append(out, files(day, func(name string) bool { return strings.HasPrefix(name, "rollout-") })...)
			}
		}
	}
	return out
}
