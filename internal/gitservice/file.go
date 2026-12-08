package gitservice

import (
	"bytes"
	"context"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	MaxGitFileBytes   = 4 * 1024 * 1024
	gitFileTimeout    = 3 * time.Second
	gitRenameTimeout  = 2 * time.Second
	maxGitRenameBytes = 1024 * 1024
)

type RepoFileResp struct {
	Exists    bool    `json:"exists"`
	Content   *string `json:"content"`
	Binary    bool    `json:"binary"`
	Truncated bool    `json:"truncated"`
}

func missingRepoFile() RepoFileResp {
	return RepoFileResp{Exists: false, Content: nil, Binary: false, Truncated: false}
}

func NormalizeRepoRelPath(raw string) (string, error) {
	if raw == "" {
		return "", invalid("path must not be empty")
	}
	if strings.ContainsAny(raw, "\x00\n\r") {
		return "", invalid("path contains a control character")
	}
	if strings.HasPrefix(strings.TrimLeftFunc(raw, unicode.IsSpace), "-") {
		return "", invalid("refusing option-like repository path '" + raw + "'")
	}
	if strings.HasPrefix(raw, "/") || strings.Contains(raw, "\\") {
		return "", invalid("path must be repository-relative")
	}
	parts := strings.Split(raw, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		if seg == "." || seg == ".." {
			return "", invalid("path traversal is not allowed")
		}
		clean = append(clean, seg)
	}
	if len(clean) == 0 {
		return "", invalid("path must not be empty")
	}
	return strings.Join(clean, "/"), nil
}

func NormalizeFileRev(raw string) (string, error) {
	rev := strings.TrimSpace(raw)
	if rev == "" {
		rev = "HEAD"
	}
	if err := guardRef(rev); err != nil {
		return "", err
	}
	if strings.Contains(rev, ":") || strings.IndexFunc(rev, unicode.IsSpace) >= 0 {
		return "", invalid("invalid git revision '" + rev + "'")
	}
	return rev, nil
}

func isMissingBlobStderr(stderr string) bool {
	low := strings.ToLower(stderr)
	markers := []string{
		"not a valid object name",
		"does not exist in",
		"exists on disk, but not in",
		"invalid object name",
		"bad revision",
		"unknown revision",
		"ambiguous argument",
		"is a tree",
		"bad file",
	}
	for _, m := range markers {
		if strings.Contains(low, m) {
			return true
		}
	}
	return false
}

func trimIncompleteUTF8Tail(b []byte) []byte {
	if len(b) == 0 || b[len(b)-1] < 0x80 {
		return b
	}
	for back := 1; back <= 3 && back <= len(b); back++ {
		start := len(b) - back
		if utf8.RuneStart(b[start]) {
			if !utf8.FullRune(b[start:]) {
				return b[:start]
			}
			return b
		}
	}
	return b
}

func blobBytesToResp(out []byte, truncated bool) RepoFileResp {
	if bytes.IndexByte(out, 0) >= 0 {
		return RepoFileResp{Exists: true, Content: nil, Binary: true, Truncated: truncated}
	}
	slice := out
	if truncated {
		slice = trimIncompleteUTF8Tail(out)
	}
	content := lossyUTF8(slice)
	return RepoFileResp{Exists: true, Content: &content, Binary: false, Truncated: truncated}
}

func (g *LocalGit) readBlobOnce(ctx context.Context, rev, relPath string) (*RepoFileResp, error) {
	spec := rev + ":" + relPath
	out, err := g.captureWithOptions(ctx, []string{"cat-file", "blob", spec}, nil, nil, localRead, MaxGitFileBytes+1, true, nil, gitFileTimeout, true)
	if err != nil {
		return nil, err
	}
	truncated := out.cut || len(out.stdout) > MaxGitFileBytes
	if !truncated && out.code != 0 {
		if isMissingBlobStderr(string(out.stderr)) {
			return nil, nil
		}
		return nil, classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	data := out.stdout
	if len(data) > MaxGitFileBytes {
		data = data[:MaxGitFileBytes]
	}
	resp := blobBytesToResp(data, truncated)
	return &resp, nil
}

func (g *LocalGit) findStagedRenameOrig(ctx context.Context, relPath string) string {
	out, err := g.captureWithOptions(ctx, []string{"diff", "--cached", "--name-status", "-M", "-l1000", "-z", "--diff-filter=R"}, nil, nil, localRead, maxGitRenameBytes, false, nil, gitRenameTimeout, false)
	if err != nil || out.code != 0 {
		return ""
	}
	fields := bytes.Split(out.stdout, []byte{0})
	for i := 0; i < len(fields); {
		status := fields[i]
		if len(status) == 0 {
			i++
			continue
		}
		if status[0] == 'R' || status[0] == 'C' {
			if i+2 >= len(fields) {
				break
			}
			orig := fields[i+1]
			dest := fields[i+2]
			if string(dest) == relPath {
				if clean, normErr := NormalizeRepoRelPath(string(orig)); normErr == nil {
					return clean
				}
				return ""
			}
			i += 3
		} else {
			i += 2
		}
	}
	return ""
}

func (g *LocalGit) ReadFile(ctx context.Context, rawPath, rawRev string) (RepoFileResp, error) {
	relPath, err := NormalizeRepoRelPath(rawPath)
	if err != nil {
		return RepoFileResp{}, err
	}
	rev, err := NormalizeFileRev(rawRev)
	if err != nil {
		return RepoFileResp{}, err
	}
	if resp, err := g.readBlobOnce(ctx, rev, relPath); err != nil {
		return RepoFileResp{}, err
	} else if resp != nil {
		return *resp, nil
	}
	if rev == "HEAD" {
		if origRel := g.findStagedRenameOrig(ctx, relPath); origRel != "" {
			if resp, err := g.readBlobOnce(ctx, "HEAD", origRel); err != nil {
				return RepoFileResp{}, err
			} else if resp != nil {
				return *resp, nil
			}
		}
	}
	return missingRepoFile(), nil
}
