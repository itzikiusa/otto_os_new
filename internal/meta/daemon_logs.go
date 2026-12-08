package meta

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"otto/internal/core"
	"otto/internal/rustutf8"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"
)

const MaxLogContentBytes uint64 = 4 * 1024 * 1024
const allLogFiles = "__all__"

type DaemonLogsParams struct {
	File   string
	Mode   string
	Lines  *uint64
	Offset *uint64
}
type LogFileEntry struct {
	Name       string `json:"name"`
	Size       uint64 `json:"size"`
	ModifiedMS uint64 `json:"modified_ms"`
}
type DaemonLogs struct {
	LogDir     string         `json:"log_dir"`
	Files      []LogFileEntry `json:"files"`
	Selected   string         `json:"selected"`
	Mode       string         `json:"mode"`
	Content    string         `json:"content"`
	Offset     uint64         `json:"offset"`
	NextOffset uint64         `json:"next_offset"`
	Truncated  bool           `json:"truncated"`
}
type logChunk struct {
	Content            string
	Offset, NextOffset uint64
	Truncated          bool
}

func logError(what string, e error) error {
	return core.Error{Kind: core.Internal, Detail: what + ": " + e.Error()}
}
func ReadDaemonLogs(ctx context.Context, dir string, p DaemonLogsParams) (DaemonLogs, error) {
	out := DaemonLogs{LogDir: dir, Files: []LogFileEntry{}, Mode: p.Mode}
	if e := ctx.Err(); e != nil {
		return out, e
	}
	entries, e := os.ReadDir(dir)
	if e != nil {
		return out, logError("read log directory "+dir, e)
	}
	for _, entry := range entries {
		if e = ctx.Err(); e != nil {
			return out, e
		}
		name := entry.Name()
		if !utf8.ValidString(name) || !strings.HasPrefix(name, "ottod.log") {
			continue
		}
		// DirEntry metadata describes a symlink itself, rather than its target.
		info, e := entry.Info()
		if e != nil || !info.Mode().IsRegular() {
			continue
		}
		modified := info.ModTime().UnixMilli()
		if modified < 0 {
			modified = 0
		}
		out.Files = append(out.Files, LogFileEntry{Name: name, Size: uint64(info.Size()), ModifiedMS: uint64(modified)})
	}
	sort.Slice(out.Files, func(i, j int) bool { return out.Files[i].Name < out.Files[j].Name })
	selected := p.File
	if strings.TrimSpace(selected) == "" {
		selected = allLogFiles
		if len(out.Files) > 0 {
			selected = out.Files[len(out.Files)-1].Name
		}
	}
	out.Selected = selected
	if out.Mode != "tail" && out.Mode != "since" {
		out.Mode = "all"
	}
	var chunk logChunk
	if selected == allLogFiles {
		chunk, e = readAllLogFiles(ctx, dir, out.Files)
	} else {
		path, err := safeLogPath(dir, selected, out.Files)
		if err != nil {
			return out, err
		}
		switch out.Mode {
		case "tail":
			n := uint64(500)
			if p.Lines != nil {
				n = *p.Lines
			}
			n = max(uint64(1), min(uint64(50000), n))
			chunk, e = readLogsCapped(ctx, path, 0, MaxLogContentBytes)
			if e != nil {
				e = logError("tail log "+selected, e)
			} else {
				parts := strings.SplitAfter(chunk.Content, "\n")
				if len(parts) > 0 && parts[len(parts)-1] == "" {
					parts = parts[:len(parts)-1]
				}
				start := max(0, len(parts)-int(n))
				if start > 0 {
					for _, v := range parts[:start] {
						chunk.Offset += uint64(len(v))
					}
					chunk.Content = strings.Join(parts[start:], "")
				}
			}
		default:
			offset := uint64(0)
			if out.Mode == "since" && p.Offset != nil {
				offset = *p.Offset
			}
			chunk, e = readLogsCapped(ctx, path, offset, MaxLogContentBytes)
			if e != nil {
				what := "read log "
				if out.Mode == "since" {
					what = "read log update "
				}
				e = logError(what+selected, e)
			}
		}
	}
	if e != nil {
		return out, e
	}
	out.Content = chunk.Content
	out.Offset = chunk.Offset
	out.NextOffset = chunk.NextOffset
	out.Truncated = chunk.Truncated
	return out, nil
}
func safeLogPath(dir, selected string, files []LogFileEntry) (string, error) {
	if strings.ContainsAny(selected, "/\\") || strings.Contains(selected, "..") {
		return "", core.Error{Kind: core.Invalid, Detail: "invalid log file name"}
	}
	for _, f := range files {
		if f.Name == selected {
			return filepath.Join(dir, selected), nil
		}
	}
	return "", core.Error{Kind: core.NotFound, Detail: fmt.Sprintf("log file '%s'", selected)}
}
func readLogsCapped(ctx context.Context, path string, start, cap uint64) (logChunk, error) {
	var out logChunk
	if e := ctx.Err(); e != nil {
		return out, e
	}
	f, e := os.Open(path)
	if e != nil {
		return out, e
	}
	defer f.Close()
	info, e := f.Stat()
	if e != nil {
		return out, e
	}
	size := uint64(info.Size())
	start = min(start, size)
	if size-start > cap {
		start = size - cap
		out.Truncated = true
	}
	if _, e = f.Seek(int64(start), io.SeekStart); e != nil {
		return out, e
	}
	// Limit allocation by trusted cap, never by a caller-supplied offset or count.
	content, e := io.ReadAll(io.LimitReader(&logContextReader{ctx: ctx, r: f}, int64(size-start)))
	if e != nil {
		return out, e
	}
	skip := 0
	if out.Truncated {
		if n := bytes.IndexByte(content, '\n'); n >= 0 {
			skip = n + 1
		}
	}
	out.Content = rustutf8.Lossy(content[skip:])
	out.Offset = start + uint64(skip)
	out.NextOffset = start + uint64(len(content))
	return out, ctx.Err()
}

type logContextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r *logContextReader) Read(p []byte) (int, error) {
	if e := r.ctx.Err(); e != nil {
		return 0, e
	}
	return r.r.Read(p)
}
func readAllLogFiles(ctx context.Context, dir string, files []LogFileEntry) (logChunk, error) {
	out := logChunk{}
	budget := MaxLogContentBytes
	type part struct{ name, body string }
	var parts []part
	for i := len(files) - 1; i >= 0; i-- {
		if budget == 0 {
			out.Truncated = true
			break
		}
		path, e := safeLogPath(dir, files[i].Name, files)
		if e != nil {
			return out, e
		}
		chunk, e := readLogsCapped(ctx, path, 0, budget)
		if e != nil {
			return out, logError("read log "+files[i].Name, e)
		}
		if i == len(files)-1 {
			out.NextOffset = chunk.NextOffset
		}
		budget -= min(budget, uint64(len(chunk.Content)))
		out.Truncated = out.Truncated || chunk.Truncated
		parts = append(parts, part{files[i].Name, chunk.Content})
	}
	var text strings.Builder
	for i := len(parts) - 1; i >= 0; i-- {
		if text.Len() > 0 {
			text.WriteByte('\n')
		}
		fmt.Fprintf(&text, "===== %s =====\n%s", parts[i].name, parts[i].body)
	}
	out.Content = text.String()
	return out, nil
}
