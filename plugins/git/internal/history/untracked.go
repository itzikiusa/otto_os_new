package history

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"strings"
)

const untrackedSummaryLimit = 4 * 1024 * 1024

func untrackedFile(path string) FileDiff {
	return FileDiff{Path: path, Language: language(path), Status: ptr("added"), Hunks: []Hunk{}, Added: numberPtr(0), Deleted: numberPtr(0)}
}

func readUntracked(root *os.Root, path string, limit int) ([]byte, bool, error) {
	file, err := openUntracked(root, path)
	if err != nil {
		return nil, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, false, err
	}
	if !info.Mode().IsRegular() {
		return nil, false, invalid("untracked path is not a regular file")
	}
	data, err := io.ReadAll(io.LimitReader(file, int64(limit)+1))
	if err != nil {
		return nil, false, err
	}
	return data[:min(len(data), limit)], len(data) > limit, nil
}

func untrackedBinary(data []byte) bool {
	return bytes.IndexByte(data[:min(len(data), 8000)], 0) >= 0
}

func untrackedLines(data []byte) int {
	count := bytes.Count(data, []byte{'\n'})
	if len(data) > 0 && data[len(data)-1] != '\n' {
		count++
	}
	return count
}

func summarizeUntracked(root *os.Root, path string) FileDiff {
	row := untrackedFile(path)
	row.HunksOmitted = truePtr()
	info, err := root.Lstat(path)
	if err != nil {
		return row
	}
	if info.Mode()&os.ModeSymlink != 0 {
		row.Added = numberPtr(1)
		return row
	}
	if !info.Mode().IsRegular() || info.Size() == 0 {
		return row
	}
	if info.Size() > untrackedSummaryLimit {
		row.TooLarge = truePtr()
		row.Added, row.Deleted = nil, nil
		return row
	}
	bytes, cut, err := readUntracked(root, path, untrackedSummaryLimit)
	switch {
	case err != nil:
		row.Added, row.Deleted = nil, nil
	case cut:
		row.TooLarge = truePtr()
		row.Added, row.Deleted = nil, nil
	case untrackedBinary(bytes):
		row.IsBinary = true
		row.Added, row.Deleted = nil, nil
	default:
		row.Added = numberPtr(uint32(untrackedLines(bytes)))
	}
	return row
}

type diffBudget struct {
	caps         *DiffCaps
	lines, bytes int
	captured     int
	truncated    bool
}

func (b *diffBudget) store(lines, bytes int, row *FileDiff) bool {
	row.Added = numberPtr(uint32(lines))
	if b.caps == nil {
		return true
	}
	if lines > b.caps.FileLines || bytes > b.caps.FileBytes {
		row.TooLarge, row.HunksOmitted = truePtr(), truePtr()
		return false
	}
	if b.truncated || b.lines+lines > b.caps.TotalLines || b.bytes+bytes > b.caps.TotalBytes {
		b.truncated = true
		row.HunksOmitted = truePtr()
		return false
	}
	b.lines += lines
	b.bytes += bytes
	return true
}

func untrackedPatch(root *os.Root, path string, b *diffBudget) (FileDiff, bool, error) {
	row := untrackedFile(path)
	info, err := root.Lstat(path)
	if err != nil {
		return row, false, nil
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := root.Readlink(path)
		if err != nil {
			return row, false, nil
		}
		content := lossyUTF8([]byte(target))
		b.captured += len(content) + 1
		if b.caps == nil && b.captured > stdoutCeiling {
			return row, false, workingDiffLimit()
		}
		if b.store(1, len(content)+1, &row) {
			row.Hunks = []Hunk{{Header: "@@ -0,0 +1 @@", Lines: []DiffLine{{Origin: "add", Content: content, NewLine: numberPtr(1)}}}}
		}
		return row, true, nil
	}
	if !info.Mode().IsRegular() {
		return row, false, nil
	}
	limit := max(0, stdoutCeiling-b.captured)
	if b.caps != nil {
		fileMax := min(stdoutCeiling, b.caps.FileBytes*2+64*1024)
		aggregateMax := min(stdoutCeiling, b.caps.TotalBytes*2+64*1024)
		limit = min(fileMax, aggregateMax)
		if info.Size() > int64(limit) {
			b.captured += limit
			row = summarizeUntracked(root, path)
			if aggregateMax < fileMax {
				b.truncated = true
			} else {
				row.TooLarge = truePtr()
			}
			if b.captured > aggregateMax {
				b.truncated = true
			}
			return row, true, nil
		}
	} else if info.Size() > int64(limit) {
		return row, false, workingDiffLimit()
	}
	data, cut, err := readUntracked(root, path, limit)
	if err != nil {
		return row, false, nil
	}
	b.captured += len(data)
	if cut {
		if b.caps == nil {
			return row, false, workingDiffLimit()
		}
		row = summarizeUntracked(root, path)
		fileMax := min(stdoutCeiling, b.caps.FileBytes*2+64*1024)
		aggregateMax := min(stdoutCeiling, b.caps.TotalBytes*2+64*1024)
		if aggregateMax < fileMax {
			b.truncated = true
		} else {
			row.TooLarge = truePtr()
		}
		return row, true, nil
	}
	if untrackedBinary(data) {
		row.IsBinary = true
		row.Added, row.Deleted = nil, nil
		return row, true, nil
	}
	if len(data) == 0 {
		return row, true, nil
	}
	lines, size := 0, 0
	for line := range bytes.SplitAfterSeq(data, []byte{'\n'}) {
		if part, ok := lineContent(line); ok {
			lines++
			size += len(part) + 1
		}
	}
	if b.store(lines, size, &row) {
		hunk := Hunk{Header: "@@ -0,0 +1 @@", Lines: make([]DiffLine, 0, lines)}
		if lines > 1 {
			hunk.Header = fmt.Sprintf("@@ -0,0 +1,%d @@", lines)
		}
		for line := range bytes.SplitAfterSeq(data, []byte{'\n'}) {
			if part, ok := lineContent(line); ok {
				hunk.Lines = append(hunk.Lines, DiffLine{Origin: "add", Content: lossyUTF8(part), NewLine: numberPtr(uint32(len(hunk.Lines) + 1))})
			}
		}
		row.Hunks = []Hunk{hunk}
	}
	return row, true, nil
}

func lineContent(line []byte) ([]byte, bool) {
	if len(line) == 0 {
		return nil, false
	}
	return bytes.TrimSuffix(bytes.TrimSuffix(line, []byte{'\n'}), []byte{'\r'}), true
}

func workingDiffLimit() error {
	return fmt.Errorf("working diff exceeds the %d-byte aggregate patch limit; request individual files", stdoutCeiling)
}

func (g *LocalGit) appendUntrackedDiff(ctx context.Context, paths []string, options DiffOptions, result *DiffResponse, captured int) error {
	args := []string{"--literal-pathspecs", "ls-files", "-z", "--others", "--exclude-standard"}
	if len(paths) > 0 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	text, err := g.RunRead(ctx, args)
	if err != nil {
		return err
	}
	if text == "" {
		return nil
	}
	root, err := os.OpenRoot(g.repoPath)
	if err != nil {
		return err
	}
	defer root.Close()
	lines, size := renderedResponse(*result)
	budget := diffBudget{caps: options.Caps, lines: lines, bytes: size, captured: captured, truncated: result.Truncated != nil && *result.Truncated}
	for path := range strings.SplitSeq(text, "\x00") {
		if path == "" {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if options.Summary || budget.truncated || options.Caps != nil && budget.captured >= options.Caps.TotalBytes*2+64*1024 {
			result.Files = append(result.Files, summarizeUntracked(root, path))
			if !options.Summary {
				budget.truncated = true
			}
			continue
		}
		row, ok, err := untrackedPatch(root, path, &budget)
		if err != nil {
			return err
		}
		if ok {
			result.Files = append(result.Files, row)
		}
	}
	if budget.truncated {
		result.Truncated = truePtr()
	}
	return nil
}
