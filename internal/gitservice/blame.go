package gitservice

import (
	"context"
	"strconv"
	"strings"
	"time"
)

const BlameStdoutCap = 32 * 1024 * 1024
const BlameLineCap = 1000

type BlamePrevious struct {
	SHA  string `json:"sha"`
	Path string `json:"path"`
}
type BlameLine struct {
	SHA       string         `json:"sha"`
	ShortSHA  string         `json:"short_sha"`
	Author    string         `json:"author"`
	At        string         `json:"at"`
	OrigLine  uint32         `json:"orig_line"`
	LineStart uint32         `json:"line_start"`
	Count     uint32         `json:"count"`
	Summary   string         `json:"summary"`
	Text      []string       `json:"text"`
	Previous  *BlamePrevious `json:"previous,omitempty"`
}
type BlameResponse struct {
	Path  string      `json:"path"`
	Rev   string      `json:"rev"`
	Lines []BlameLine `json:"lines"`
}
type blameHeader struct {
	sha                string
	orig, start, count uint32
	opens              bool
}

func parseBlameHeader(line string) *blameHeader {
	parts := strings.Split(line, " ")
	if len(parts) != 3 && len(parts) != 4 {
		return nil
	}
	sha := parts[0]
	if len(sha) != 40 && len(sha) != 64 {
		return nil
	}
	for _, c := range []byte(sha) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F') {
			return nil
		}
	}
	orig, e := strconv.ParseUint(parts[1], 10, 32)
	if e != nil {
		return nil
	}
	start, e := strconv.ParseUint(parts[2], 10, 32)
	if e != nil {
		return nil
	}
	count := uint64(1)
	if len(parts) == 4 {
		count, e = strconv.ParseUint(parts[3], 10, 32)
		if e != nil {
			return nil
		}
	}
	return &blameHeader{sha, uint32(orig), uint32(start), uint32(count), len(parts) == 4}
}
func ParseBlame(porcelain string) []BlameLine {
	type metadata struct {
		author, at, summary string
		previous            *BlamePrevious
	}
	seen := map[string]metadata{}
	rows := []BlameLine{}
	var current *blameHeader
	meta := metadata{}
	for _, line := range strings.Split(strings.TrimSuffix(porcelain, "\n"), "\n") {
		line = strings.TrimSuffix(line, "\r")
		if header := parseBlameHeader(line); header != nil {
			current = header
			meta = metadata{}
			continue
		}
		if content, ok := strings.CutPrefix(line, "\t"); ok {
			if current == nil {
				continue
			}
			h := current
			current = nil
			runes := []rune(content)
			if len(runes) > BlameLineCap {
				content = string(runes[:BlameLineCap])
			}
			remembered, ok := seen[h.sha]
			if !ok {
				remembered = meta
				if remembered.author == "" {
					remembered.author = "unknown"
				}
				seen[h.sha] = remembered
			}
			if !h.opens && len(rows) > 0 {
				last := &rows[len(rows)-1]
				if last.SHA == h.sha && uint64(last.LineStart)+uint64(len(last.Text)) == uint64(h.start) {
					last.Text = append(last.Text, content)
					if last.Count < uint32(len(last.Text)) {
						last.Count = uint32(len(last.Text))
					}
					continue
				}
			}
			rows = append(rows, BlameLine{h.sha, h.sha[:8], remembered.author, remembered.at, h.orig, h.start, h.count, remembered.summary, []string{content}, remembered.previous})
			continue
		}
		if value, ok := strings.CutPrefix(line, "author "); ok {
			meta.author = value
		} else if value, ok := strings.CutPrefix(line, "author-time "); ok {
			if secs, e := strconv.ParseInt(strings.TrimSpace(value), 10, 64); e == nil {
				at := time.Unix(secs, 0).UTC()
				if at.Year() >= -262143 && at.Year() <= 262142 {
					meta.at = at.Format(time.RFC3339)
				}
			}
		} else if value, ok := strings.CutPrefix(line, "summary "); ok {
			meta.summary = value
		} else if value, ok := strings.CutPrefix(line, "previous "); ok {
			if sha, path, ok := strings.Cut(value, " "); ok {
				meta.previous = &BlamePrevious{sha, path}
			}
		}
	}
	return rows
}
func (g *LocalGit) Blame(ctx context.Context, path, rev string) (BlameResponse, error) {
	result := BlameResponse{Path: path, Rev: rev, Lines: []BlameLine{}}
	if err := guardRef(rev); err != nil {
		return result, err
	}
	if err := guardPath(path); err != nil {
		return result, err
	}
	if read := g.options.InstalledBlameRead; read != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.StdoutLimit == StdoutCeiling {
		attempt, cancel := context.WithTimeout(ctx, g.options.LocalTimeout)
		res, ok := read(attempt, g.path, path, rev)
		cancel()
		if ok {
			g.SeedCommitGraph()
			return res, nil
		}
	}
	limit := BlameStdoutCap
	if g.options.StdoutLimit < limit {
		limit = g.options.StdoutLimit
	}
	out, err := g.capture(ctx, []string{"blame", "--porcelain", rev, "--", path}, nil, nil, localRead, limit, false, nil)
	if err != nil {
		return result, err
	}
	if out.code != 0 {
		return result, classifyError(string(out.stderr), string(out.stdout), out.code)
	}
	g.SeedCommitGraph()
	result.Lines = ParseBlame(lossyUTF8(out.stdout))
	return result, nil
}
