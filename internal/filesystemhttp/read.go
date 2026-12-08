package filesystemhttp

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unicode/utf8"
)

const maxReadBytes = 400 * 1024

func (h *handler) read(ctx context.Context, path string, restricted bool) (Read, error) {
	out := Read{}
	if e := checkCancel(ctx); e != nil {
		return out, e
	}
	expanded, e := h.expand(path)
	if e != nil {
		return out, e
	}
	p, e := canonical(expanded)
	if e != nil {
		return out, filesystemError("resolve file", expanded, e)
	}
	if restricted {
		if e = h.deny(p); e != nil {
			return out, e
		}
	}
	m, e := os.Stat(p)
	if e != nil {
		return out, filesystemError("inspect file", p, e)
	}
	if !m.Mode().IsRegular() {
		return out, invalid("not a regular file: " + p)
	}
	// Canonical final component must not be replaced by a symlink/FIFO after
	// its permission check. Inspect the opened handle as well as pre-open stat.
	b, e := readCanonicalBytes(p, maxReadBytes+1)
	if e != nil {
		return out, filesystemError("read file", p, e)
	}
	out.Path = displayPath(p)
	out.Language = langFromPath(p)
	probe := len(b)
	if probe > 8192 {
		probe = 8192
	}
	if strings.IndexByte(string(b[:probe]), 0) >= 0 {
		out.Truncated = true
		return out, checkCancel(ctx)
	}
	out.Content = lossyUTF8(b)
	out.Truncated = len(b) > maxReadBytes || len(out.Content) > maxReadBytes
	if len(out.Content) > maxReadBytes {
		end := maxReadBytes
		for end > 0 && !utf8.RuneStart(out.Content[end]) {
			end--
		}
		out.Content = out.Content[:end]
	}
	return out, checkCancel(ctx)
}

// Rust emits a replacement for each invalid UTF-8 sequence; Go's
// strings.ToValidUTF8 merges consecutive invalid bytes, so decode explicitly.
func lossyUTF8(b []byte) string {
	var out strings.Builder
	for len(b) > 0 {
		r, n := utf8.DecodeRune(b)
		if r == utf8.RuneError && n == 1 {
			expected := 0
			switch {
			case b[0] >= 0xc2 && b[0] <= 0xdf:
				expected = 2
			case b[0] >= 0xe0 && b[0] <= 0xef:
				expected = 3
			case b[0] >= 0xf0 && b[0] <= 0xf4:
				expected = 4
			}
			for n < expected && n < len(b) {
				v := b[n]
				if v < 0x80 || v > 0xbf {
					break
				}
				if n == 1 && ((b[0] == 0xe0 && v < 0xa0) || (b[0] == 0xed && v > 0x9f) || (b[0] == 0xf0 && v < 0x90) || (b[0] == 0xf4 && v > 0x8f)) {
					break
				}
				n++
			}
		}
		out.WriteRune(r)
		b = b[n:]
	}
	return out.String()
}
func langFromPath(path string) string {
	ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(path), "."))
	switch ext {
	case "rs":
		return "rust"
	case "ts", "tsx":
		return "typescript"
	case "js", "jsx":
		return "javascript"
	case "svelte", "html", "vue", "xml":
		return "xml"
	case "css":
		return "css"
	case "scss":
		return "scss"
	case "json":
		return "json"
	case "md":
		return "markdown"
	case "py":
		return "python"
	case "go":
		return "go"
	case "java":
		return "java"
	case "kt":
		return "kotlin"
	case "swift":
		return "swift"
	case "c", "h":
		return "c"
	case "cpp", "hpp":
		return "cpp"
	case "cs":
		return "csharp"
	case "rb":
		return "ruby"
	case "php":
		return "php"
	case "sh", "bash", "zsh":
		return "bash"
	case "yml", "yaml":
		return "yaml"
	case "toml":
		return "ini"
	case "sql":
		return "sql"
	}
	return ""
}

func readCanonicalBytes(path string, limit int64) ([]byte, error) {
	f, e := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	m, e := f.Stat()
	if e != nil {
		return nil, e
	}
	if !m.Mode().IsRegular() {
		return nil, syscall.EINVAL
	}
	return io.ReadAll(io.LimitReader(f, limit))
}
