package assistant

import (
	"context"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"unicode/utf8"

	"otto/internal/transcript"
)

const HermesMaxFileBytes = 1024 * 1024
const HermesMaxEntryChars = 4000
const HermesMaxEntries = 500

type HermesFile struct {
	Name    string
	Entries []string
}
type HermesFileSummary struct {
	Name    string `json:"name"`
	Entries uint64 `json:"entries"`
}
type HermesEntry struct {
	File      string `json:"file"`
	Text      string `json:"text"`
	Duplicate bool   `json:"duplicate"`
}
type HermesPreview struct {
	Available bool                `json:"available"`
	Files     []HermesFileSummary `json:"files"`
	Entries   []HermesEntry       `json:"entries"`
}
type HermesImportResp struct {
	Queued     uint64   `json:"queued"`
	Duplicates uint64   `json:"duplicates"`
	Files      []string `json:"files"`
}

// A captured explicit HOME is the only input; construction never consults an
// ambient user profile or scans. Callers invoke scan only for an actual request.
func HermesDirectory(home string) *string {
	if home == "" {
		return nil
	}
	path := transcript.JoinPath(home, ".hermes", "memories")
	return &path
}
func ParseHermesEntries(content string) []string {
	out := []string{}
	for _, part := range strings.Split(content, "§") {
		part = strings.TrimSpace(part)
		if part != "" {
			out = append(out, takeChars(part, HermesMaxEntryChars))
		}
	}
	return out
}
func HermesTags(file string) []string {
	tags := []string{"hermes"}
	if asciiEqualFold(file, "USER.md") {
		tags = append(tags, "profile")
	}
	return tags
}
func asciiEqualFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range len(a) {
		x, y := a[i], b[i]
		if x >= 'A' && x <= 'Z' {
			x += 'a' - 'A'
		}
		if y >= 'A' && y <= 'Z' {
			y += 'a' - 'A'
		}
		if x != y {
			return false
		}
	}
	return true
}

// ScanHermesDir implements the read-only source scanner: no recursion, locks,
// provisioning or writes. Static symlinks and nonregular/oversized files skip;
// the source lstat/open ordering is retained rather than a new folder policy.
func ScanHermesDir(dir string) []HermesFile {
	entries, e := os.ReadDir(dir)
	if e != nil {
		return []HermesFile{}
	}
	type candidate struct{ name, path string }
	names := []candidate{}
	for _, entry := range entries {
		raw := entry.Name()
		name := transcript.LossyUTF8([]byte(raw))
		if strings.HasSuffix(name, ".md") && !strings.HasPrefix(name, ".") {
			names = append(names, candidate{name, transcript.JoinPath(dir, raw)})
		}
	}
	slices.SortFunc(names, func(a, b candidate) int {
		if c := strings.Compare(a.name, b.name); c != 0 {
			return c
		}
		return strings.Compare(a.path, b.path)
	})
	out := []HermesFile{}
	total := 0
	for _, candidate := range names {
		info, e := os.Lstat(candidate.path)
		if e != nil || !info.Mode().IsRegular() || info.Size() > HermesMaxFileBytes {
			continue
		}
		file, e := os.Open(candidate.path)
		if e != nil {
			continue
		}
		raw, e := io.ReadAll(io.LimitReader(file, HermesMaxFileBytes))
		file.Close()
		if e != nil || !utf8.Valid(raw) {
			continue
		}
		parts := ParseHermesEntries(string(raw))
		if len(parts) > HermesMaxEntries-total {
			parts = parts[:HermesMaxEntries-total]
		}
		total += len(parts)
		out = append(out, HermesFile{Name: candidate.name, Entries: parts})
		if total >= HermesMaxEntries {
			break
		}
	}
	return out
}
func (s *Memories) HermesPreview(ctx context.Context, owner string, dir *string) HermesPreview {
	result := HermesPreview{Files: []HermesFileSummary{}, Entries: []HermesEntry{}}
	if dir == nil {
		return result
	}
	if info, e := os.Stat(*dir); e == nil {
		result.Available = info.IsDir()
	}
	files := ScanHermesDir(*dir)
	for _, file := range files {
		result.Files = append(result.Files, HermesFileSummary{Name: file.Name, Entries: uint64(len(file.Entries))})
		for _, text := range file.Entries {
			result.Entries = append(result.Entries, HermesEntry{File: file.Name, Text: text, Duplicate: s.IsDuplicate(ctx, owner, text)})
		}
	}
	return result
}
func (s *Memories) ImportHermes(ctx context.Context, owner string, dir *string) HermesImportResp {
	result := HermesImportResp{Files: []string{}}
	if dir == nil {
		return result
	}
	files := ScanHermesDir(*dir)
	for _, file := range files {
		result.Files = append(result.Files, file.Name)
		for _, text := range file.Entries {
			if s.IsDuplicate(ctx, owner, text) {
				result.Duplicates++
				continue
			}
			kind := "fact"
			name := file.Name
			if _, e := s.Save(ctx, owner, MemorySave{Text: text, Kind: &kind, Tags: HermesTags(file.Name), SourceKind: "hermes", SourceRef: &name, Pending: true}); e == nil {
				result.Queued++
			} else {
				slog.Warn("assistant: hermes import entry skipped", "error", e)
			}
		}
	}
	return result
}
