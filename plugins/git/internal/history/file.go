package history

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const maxBlobBytes = 4 * 1024 * 1024

type FileResponse struct {
	Exists    bool    `json:"exists"`
	Content   *string `json:"content"`
	Binary    bool    `json:"binary"`
	Truncated bool    `json:"truncated"`
}

func normalizeRepoFile(path string) (string, error) {
	if err := guardPath(path); err != nil {
		return "", err
	}
	if strings.HasPrefix(strings.TrimLeftFunc(path, unicode.IsSpace), "-") {
		return "", fmt.Errorf("refusing option-like repository path '%s'", path)
	}
	if strings.HasPrefix(path, "/") || strings.Contains(path, "\\") {
		return "", invalid("path must be repository-relative")
	}
	pieces := []string{}
	for i, part := range strings.Split(path, "/") {
		switch {
		case part == ".." || i == 0 && part == ".":
			return "", invalid("path traversal is not allowed")
		case part == "" || part == ".":
		default:
			pieces = append(pieces, part)
		}
	}
	if len(pieces) == 0 {
		return "", invalid("path must not be empty")
	}
	return strings.Join(pieces, "/"), nil
}

func (g *LocalGit) File(ctx context.Context, path, rev string) (FileResponse, error) {
	path, err := normalizeRepoFile(path)
	if err != nil {
		return FileResponse{}, err
	}
	if err := guardRef(rev); err != nil {
		return FileResponse{}, err
	}
	if strings.Contains(rev, ":") || strings.IndexFunc(rev, unicode.IsSpace) >= 0 {
		return FileResponse{}, fmt.Errorf("invalid git revision '%s'", rev)
	}
	result, err := g.readBlob(ctx, path, rev)
	if err != nil || result.Exists || rev != "HEAD" {
		return result, err
	}
	if original := g.stagedRenameSource(ctx, path); original != "" {
		return g.readBlob(ctx, original, rev)
	}
	return result, nil
}

func (g *LocalGit) readBlob(ctx context.Context, path, rev string) (FileResponse, error) {
	out, err := g.capture(ctx, []string{"cat-file", "blob", rev + ":" + path}, maxBlobBytes, true, nil, 3*time.Second)
	if err != nil {
		return FileResponse{}, err
	}
	if out.code != 0 {
		stderr := lossyUTF8(out.stderr)
		lower := strings.ToLower(stderr)
		for _, marker := range []string{"not a valid object name", "does not exist in", "exists on disk, but not in", "invalid object name", "bad revision", "unknown revision", "ambiguous argument", "is a tree", "bad file"} {
			if strings.Contains(lower, marker) {
				return FileResponse{}, nil
			}
		}
		return FileResponse{}, classifyError(stderr, "", out.code)
	}
	result := FileResponse{Exists: true, Truncated: out.cut, Binary: bytes.IndexByte(out.stdout, 0) >= 0}
	if result.Binary {
		return result, nil
	}
	content := out.stdout
	if out.cut && len(content) > 0 {
		i := len(content) - 1
		for i > max(0, len(content)-utf8.UTFMax) && content[i]&0xc0 == 0x80 {
			i--
		}
		if !utf8.FullRune(content[i:]) {
			content = content[:i]
		}
	}
	result.Content = ptr(lossyUTF8(content))
	return result, nil
}

func (g *LocalGit) stagedRenameSource(ctx context.Context, destination string) string {
	out, err := g.capture(ctx, []string{"diff", "--cached", "--name-status", "-M", "-l1000", "-z", "--diff-filter=R"},
		1024*1024, false, nil, 2*time.Second)
	if err != nil || out.code != 0 {
		return ""
	}
	fields := bytes.Split(out.stdout, []byte{0})
	for i := 0; i+1 < len(fields) && len(fields[i]) > 0; {
		if (fields[i][0] == 'R' || fields[i][0] == 'C') && i+2 < len(fields) {
			original, dest := fields[i+1], fields[i+2]
			if string(dest) == destination && utf8.Valid(original) {
				normalized, _ := normalizeRepoFile(string(original))
				return normalized
			}
			i += 3
		} else {
			i += 2
		}
	}
	return ""
}
