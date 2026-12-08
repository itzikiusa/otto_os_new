package history

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type DiffLine struct {
	Origin  string  `json:"origin"`
	Content string  `json:"content"`
	OldLine *uint32 `json:"old_line"`
	NewLine *uint32 `json:"new_line"`
}
type Hunk struct {
	Header string     `json:"header"`
	Lines  []DiffLine `json:"lines"`
}
type FileDiff struct {
	Fingerprint  string  `json:"fingerprint"`
	Path         string  `json:"path"`
	OldPath      *string `json:"old_path"`
	IsBinary     bool    `json:"is_binary"`
	Hunks        []Hunk  `json:"hunks"`
	TooLarge     *bool   `json:"too_large"`
	HunksOmitted *bool   `json:"hunks_omitted,omitempty"`
	Added        *uint32 `json:"added"`
	Deleted      *uint32 `json:"deleted"`
	Status       *string `json:"status,omitempty"`
	Language     *string `json:"language"`
}
type DiffResponse struct {
	Files             []FileDiff `json:"files"`
	Truncated         *bool      `json:"truncated,omitempty"`
	TotalAdded        *uint64    `json:"total_added,omitempty"`
	TotalDeleted      *uint64    `json:"total_deleted,omitempty"`
	RenamesIncomplete *bool      `json:"renames_incomplete,omitempty"`
}
type DiffCaps struct{ FileLines, FileBytes, TotalLines, TotalBytes int }

var DefaultDiffCaps = DiffCaps{5000, 200 * 1024, 20000, 4 * 1024 * 1024}
var FullFileDiffCaps = DiffCaps{50000, 5 * 1024 * 1024, 50000, 5 * 1024 * 1024}

type DiffOptions struct {
	Path, OldPath    *string
	Summary          bool
	IgnoreWhitespace bool
	Caps             *DiffCaps
}

func truePtr() *bool                 { value := true; return &value }
func numberPtr(value uint32) *uint32 { return &value }
func renderedResponse(response DiffResponse) (int, int) {
	lines, size := 0, 0
	for _, file := range response.Files {
		for _, hunk := range file.Hunks {
			for _, line := range hunk.Lines {
				lines++
				size += len(line.Content) + 1
			}
		}
	}
	return lines, size
}
func fillTotals(response *DiffResponse) {
	a, d := uint64(0), uint64(0)
	for _, file := range response.Files {
		if file.Added != nil {
			a += uint64(*file.Added)
		}
		if file.Deleted != nil {
			d += uint64(*file.Deleted)
		}
	}
	response.TotalAdded = &a
	response.TotalDeleted = &d
}
func language(path string) *string {
	ext := filepath.Ext(path)
	if ext == filepath.Base(path) {
		return nil
	}
	if value, ok := languageByExtension[strings.TrimPrefix(ext, ".")]; ok {
		return ptr(value)
	}
	return nil
}

var languageByExtension = map[string]string{"rs": "rust", "go": "go", "py": "python", "js": "javascript", "mjs": "javascript", "cjs": "javascript", "ts": "typescript", "mts": "typescript", "cts": "typescript", "tsx": "tsx", "jsx": "jsx", "svelte": "svelte", "vue": "vue", "java": "java", "kt": "kotlin", "scala": "scala", "c": "c", "h": "c", "cpp": "cpp", "cc": "cpp", "cxx": "cpp", "hpp": "cpp", "cs": "csharp", "rb": "ruby", "php": "php", "swift": "swift", "sh": "shell", "bash": "shell", "zsh": "shell", "yaml": "yaml", "yml": "yaml", "toml": "toml", "json": "json", "md": "markdown", "sql": "sql", "html": "html", "css": "css", "scss": "scss", "sass": "scss", "xml": "xml"}

func unquoteGit(value string) string {
	if len(value) < 2 || value[0] != '"' || value[len(value)-1] != '"' {
		return value
	}
	inner := []byte(value[1 : len(value)-1])
	out := make([]byte, 0, len(inner))
	for i := 0; i < len(inner); {
		c := inner[i]
		i++
		if c != '\\' || i == len(inner) {
			out = append(out, c)
			continue
		}
		c = inner[i]
		i++
		switch c {
		case 't':
			c = '\t'
		case 'n':
			c = '\n'
		case 'r':
			c = '\r'
		case 'a':
			c = 7
		case 'b':
			c = 8
		case 'f':
			c = 12
		case 'v':
			c = 11
		default:
			if c >= '0' && c <= '3' && i+1 < len(inner) && inner[i] >= '0' && inner[i] <= '7' && inner[i+1] >= '0' && inner[i+1] <= '7' {
				c = (c-'0')*64 + (inner[i]-'0')*8 + inner[i+1] - '0'
				i += 2
			}
		}
		out = append(out, c)
	}
	return lossyUTF8(out)
}
func diffHeaderPaths(line string) (*string, *string) {
	body, ok := strings.CutPrefix(line, "diff --git ")
	if !ok {
		return nil, nil
	}
	split := -1
	mid := max(0, len(body)-1) / 2
	if strings.HasPrefix(body, "a/") && mid >= 2 && mid+3 <= len(body) && strings.HasPrefix(body[mid:], " b/") && body[2:mid] == body[mid+3:] {
		split = mid
	}
	if split < 0 {
		split = strings.LastIndex(body, " \"b/")
	}
	if split < 0 {
		split = strings.LastIndex(body, " b/")
	}
	if split < 0 {
		return nil, nil
	}
	old := strings.TrimPrefix(unquoteGit(strings.TrimSpace(body[:split])), "a/")
	newPath := strings.TrimPrefix(unquoteGit(strings.TrimSpace(body[split+1:])), "b/")
	return &old, &newPath
}
func stripPrefixPath(value string) *string {
	value = unquoteGit(strings.TrimSpace(value))
	if value == os.DevNull {
		return nil
	}
	if prefix := strings.TrimPrefix(value, "a/"); prefix != value {
		value = prefix
	} else {
		value = strings.TrimPrefix(value, "b/")
	}
	return ptr(value)
}
func ParseDiff(data []byte, caps *DiffCaps, fingerprint bool) DiffResponse {
	result := DiffResponse{Files: []FileDiff{}}
	starts := []int{}
	offset := 0
	for line := range bytes.SplitAfterSeq(data, []byte{'\n'}) {
		if bytes.HasPrefix(line, []byte("diff --git ")) || bytes.HasPrefix(line, []byte("diff --cc ")) || bytes.HasPrefix(line, []byte("diff --combined ")) {
			starts = append(starts, offset)
		}
		offset += len(line)
	}
	starts = append(starts, len(data))
	usedLines, usedBytes := 0, 0
	exhausted := false
	previousHeader := ""
	groupStart := 0
	groupHash := sha256.New()
	for i := 0; i+1 < len(starts); i++ {
		raw := data[starts[i]:starts[i+1]]
		file := parseFileDiff(raw, caps, exhausted, fingerprint)
		lines, size := renderedResponse(DiffResponse{Files: []FileDiff{file}})
		if caps != nil && file.TooLarge == nil && len(file.Hunks) > 0 {
			if exhausted || usedLines+lines > caps.TotalLines || usedBytes+size > caps.TotalBytes {
				exhausted = true
				file.Hunks = []Hunk{}
				file.HunksOmitted = truePtr()
			} else {
				usedLines += lines
				usedBytes += size
			}
		}
		if exhausted {
			result.Truncated = truePtr()
		}
		header := string(bytes.SplitN(raw, []byte{'\n'}, 2)[0])
		if header != previousHeader {
			previousHeader = header
			groupStart = len(result.Files)
			groupHash.Reset()
		}
		if fingerprint {
			_, _ = groupHash.Write(raw)
		}
		result.Files = append(result.Files, file)
		if fingerprint && len(result.Files)-groupStart > 1 {
			sum := groupHash.Sum(nil)
			for j := groupStart; j < len(result.Files); j++ {
				result.Files[j].Fingerprint = hex.EncodeToString(sum)
			}
		}
	}
	fillTotals(&result)
	return result
}
func parseFileDiff(raw []byte, caps *DiffCaps, omit bool, fingerprint bool) FileDiff {
	file := FileDiff{Hunks: []Hunk{}, Status: ptr("modified"), Added: numberPtr(0), Deleted: numberPtr(0)}
	if fingerprint {
		sum := sha256.Sum256(raw)
		file.Fingerprint = hex.EncodeToString(sum[:])
	}
	var minus, plus, old, newPath *string
	oldLine, newLine := uint32(0), uint32(0)
	inHunk, combined := false, false
	storedLines, storedBytes := 0, 0
	first := true
	for rawLine := range bytes.SplitAfterSeq(raw, []byte{'\n'}) {
		if len(rawLine) == 0 {
			continue
		}
		line := strings.TrimRight(lossyUTF8(rawLine), "\r\n")
		if first {
			first = false
			if strings.HasPrefix(line, "diff --cc ") {
				file.Path = unquoteGit(strings.TrimPrefix(line, "diff --cc "))
				combined = true
			}
			if strings.HasPrefix(line, "diff --combined ") {
				file.Path = unquoteGit(strings.TrimPrefix(line, "diff --combined "))
				combined = true
			}
			if strings.HasPrefix(line, "diff --git ") {
				old, newPath = diffHeaderPaths(line)
			}
			continue
		}
		if strings.HasPrefix(line, "@@@") {
			combined = true
		}
		if combined {
			continue
		}
		if strings.HasPrefix(line, "@@") {
			var oldStart, newStart uint32
			fields := strings.Fields(line)
			if len(fields) >= 3 {
				oldField := strings.Split(strings.TrimPrefix(fields[1], "-"), ",")[0]
				newField := strings.Split(strings.TrimPrefix(fields[2], "+"), ",")[0]
				a, e1 := strconv.ParseUint(oldField, 10, 32)
				b, e2 := strconv.ParseUint(newField, 10, 32)
				if e1 == nil && e2 == nil {
					oldStart = uint32(a)
					newStart = uint32(b)
					oldLine = oldStart
					newLine = newStart
					inHunk = true
					if !omit && file.TooLarge == nil {
						file.Hunks = append(file.Hunks, Hunk{Header: line, Lines: []DiffLine{}})
					}
					continue
				}
			}
		}
		if inHunk {
			origin := "context"
			content := line
			var oldPointer, newPointer *uint32
			if len(line) > 0 {
				switch line[0] {
				case ' ':
					content = line[1:]
				case '+':
					origin = "add"
					content = line[1:]
				case '-':
					origin = "del"
					content = line[1:]
				case '\\':
					continue
				default:
					inHunk = false
				}
			}
			if inHunk {
				switch origin {
				case "add":
					newPointer = numberPtr(newLine)
					newLine++
					*file.Added++
				case "del":
					oldPointer = numberPtr(oldLine)
					oldLine++
					*file.Deleted++
				default:
					oldPointer = numberPtr(oldLine)
					newPointer = numberPtr(newLine)
					oldLine++
					newLine++
				}
				if !omit && file.TooLarge == nil && len(file.Hunks) > 0 {
					last := len(file.Hunks) - 1
					file.Hunks[last].Lines = append(file.Hunks[last].Lines, DiffLine{Origin: origin, Content: content, OldLine: oldPointer, NewLine: newPointer})
					storedLines++
					storedBytes += len(content) + 1
					if caps != nil && (storedLines > caps.FileLines || storedBytes > caps.FileBytes) {
						file.TooLarge = truePtr()
						file.HunksOmitted = truePtr()
						file.Hunks = []Hunk{}
					}
				}
				if omit {
					file.HunksOmitted = truePtr()
				}
				continue
			}
		}
		switch {
		case strings.HasPrefix(line, "Binary files ") || strings.HasPrefix(line, "GIT binary patch"):
			file.IsBinary = true
		case strings.HasPrefix(line, "new file mode "):
			file.Status = ptr("added")
		case strings.HasPrefix(line, "deleted file mode "):
			file.Status = ptr("deleted")
		case strings.HasPrefix(line, "rename from "):
			file.Status = ptr("renamed")
			old = ptr(unquoteGit(strings.TrimPrefix(line, "rename from ")))
		case strings.HasPrefix(line, "rename to "):
			newPath = ptr(unquoteGit(strings.TrimPrefix(line, "rename to ")))
		case strings.HasPrefix(line, "copy from "):
			file.Status = ptr("copied")
			old = ptr(unquoteGit(strings.TrimPrefix(line, "copy from ")))
		case strings.HasPrefix(line, "copy to "):
			newPath = ptr(unquoteGit(strings.TrimPrefix(line, "copy to ")))
		case strings.HasPrefix(line, "--- "):
			minus = stripPrefixPath(strings.TrimPrefix(line, "--- "))
		case strings.HasPrefix(line, "+++ "):
			plus = stripPrefixPath(strings.TrimPrefix(line, "+++ "))
		}
	}
	for _, candidate := range []*string{plus, newPath, minus, old} {
		if candidate != nil {
			file.Path = *candidate
			break
		}
	}
	if old != nil && *old != file.Path {
		file.OldPath = old
	}
	if minus != nil && plus != nil && *minus != *plus {
		file.OldPath = minus
	}
	file.Language = language(file.Path)
	if file.IsBinary {
		file.Added = nil
		file.Deleted = nil
	}
	return file
}
func ParseRawNumstat(data []byte) DiffResponse {
	type rawRow struct {
		path     string
		old      *string
		status   string
		unmerged bool
	}
	type statRow struct {
		path string
		a, d *uint32
	}
	raw := []rawRow{}
	stats := []statRow{}
	tokens := strings.Split(lossyUTF8(data), "\x00")
	for i := 0; i < len(tokens); i++ {
		token := tokens[i]
		if token == "" {
			continue
		}
		if strings.HasPrefix(token, ":") {
			fields := strings.Fields(token)
			if len(fields) == 0 {
				continue
			}
			statusCode := fields[len(fields)-1][0]
			status := "modified"
			switch statusCode {
			case 'A':
				status = "added"
			case 'D':
				status = "deleted"
			case 'R':
				status = "renamed"
			case 'C':
				status = "copied"
			case 'T':
				status = "typechange"
			}
			i++
			if i >= len(tokens) {
				break
			}
			row := rawRow{path: tokens[i], status: status, unmerged: statusCode == 'U'}
			if statusCode == 'R' || statusCode == 'C' {
				row.old = ptr(row.path)
				i++
				if i >= len(tokens) {
					break
				}
				row.path = tokens[i]
			}
			raw = append(raw, row)
			continue
		}
		fields := strings.SplitN(token, "\t", 3)
		if len(fields) != 3 {
			continue
		}
		row := statRow{path: fields[2]}
		if value, err := strconv.ParseUint(fields[0], 10, 32); err == nil {
			row.a = numberPtr(uint32(value))
		}
		if value, err := strconv.ParseUint(fields[1], 10, 32); err == nil {
			row.d = numberPtr(uint32(value))
		}
		if row.path == "" {
			i += 2
			if i < len(tokens) {
				row.path = tokens[i]
			}
		}
		stats = append(stats, row)
	}
	result := DiffResponse{Files: []FileDiff{}}
	byPath := map[string]statRow{}
	for _, row := range stats {
		byPath[row.path] = row
	}
	nonconflict := map[string]bool{}
	for _, row := range raw {
		if !row.unmerged {
			nonconflict[row.path] = true
		}
	}
	for i, row := range raw {
		if row.unmerged && nonconflict[row.path] {
			continue
		}
		stat, exists := byPath[row.path]
		if len(raw) == len(stats) {
			stat = stats[i]
			exists = true
		}
		if !exists {
			stat.a = numberPtr(0)
			stat.d = numberPtr(0)
		}
		result.Files = append(result.Files, FileDiff{Path: row.path, OldPath: row.old, Status: ptr(row.status), IsBinary: stat.a == nil && stat.d == nil, Hunks: []Hunk{}, HunksOmitted: truePtr(), Added: stat.a, Deleted: stat.d, Language: language(row.path)})
	}
	fillTotals(&result)
	return result
}
