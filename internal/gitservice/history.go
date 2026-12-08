package gitservice

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"otto/internal/core"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const logFormat = "--pretty=format:%H%x1f%h%x1f%an%x1f%aI%x1f%s%x1f%P%x1f%D%x1e"

func (g *LocalGit) Log(ctx context.Context, options LogOptions) ([]CommitInfo, error) {
	if options.Follow && options.Path == nil {
		return nil, invalid("follow requires exactly one path")
	}
	if options.Path != nil {
		if err := guardPath(*options.Path); err != nil {
			return nil, err
		}
	}
	if options.Until != nil {
		if len(*options.Until) < 4 || len(*options.Until) > 64 {
			return nil, invalid("until must be a 4–64 character hex commit sha")
		}
		if _, err := hex.DecodeString(*options.Until + strings.Repeat("0", len(*options.Until)%2)); err != nil {
			return nil, invalid("until must be a 4–64 character hex commit sha")
		}
	}
	// Both paths share the existing local deadline and normalized options.
	// Only the HTTP handler's saved repositories receive the optional reader.
	if read := g.options.InstalledHistoryRead; read != nil && g.options.GitBinary == "git" &&
		len(g.options.Environment) == 0 && g.options.StdoutLimit == StdoutCeiling && options.All &&
		options.Until == nil && options.Limit > 0 && options.Limit <= 200 && installedHistoryEligible(options) {
		ctx, cancel := context.WithTimeout(ctx, g.options.LocalTimeout)
		defer cancel()
		if rows, ok := read(ctx, g.path, options); ok {
			return rows, nil
		}
		return g.logNative(ctx, options)
	}
	return g.logNative(ctx, options)
}

func installedHistoryEligible(options LogOptions) bool {
	if options.Path == nil {
		return options.Grep != nil && !options.Follow
	}
	return options.Follow && options.Grep == nil && options.Author == nil && filepath.IsLocal(*options.Path)
}

func (g *LocalGit) logNative(ctx context.Context, options LogOptions) ([]CommitInfo, error) {
	args := []string{"log", "--no-show-signature"}
	if options.All {
		args = append(args, "--all", "--date-order")
	}
	if options.Limit > 0 && options.Until == nil {
		args = append(args, "-n", strconv.FormatUint(uint64(options.Limit), 10))
	}
	args = append(args, "--skip", strconv.FormatUint(uint64(options.Skip), 10), logFormat)
	if options.Grep != nil {
		args = append(args, "--grep="+*options.Grep)
	}
	if options.Author != nil {
		args = append(args, "--author="+*options.Author)
	}
	if options.Grep != nil || options.Author != nil {
		args = append(args, "--regexp-ignore-case", "--fixed-strings")
	}
	if options.Follow {
		args = append(args, "--follow")
	}
	if options.Path != nil {
		args = append([]string{"--literal-pathspecs"}, args...)
		args = append(args, "--", *options.Path)
	}
	var text string
	var err error
	if options.Until != nil {
		completed, offset := 0, 0
		seen := false
		target := strings.ToLower(*options.Until)
		stop := func(data []byte) bool {
			for {
				at := bytes.IndexByte(data[offset:], 0x1e)
				if at < 0 {
					return false
				}
				end := offset + at
				record := strings.TrimLeft(string(data[offset:end]), "\n\r")
				completed++
				if strings.HasPrefix(strings.ToLower(record), target) {
					seen = true
				}
				offset = end + 1
				if seen && completed >= int(options.Limit) {
					return true
				}
			}
		}
		output, captureErr := g.capture(ctx, args, nil, nil, localRead, g.options.StdoutLimit, false, stop)
		err = captureErr
		if err == nil && output.code != 0 {
			err = classifyError(string(output.stderr), string(output.stdout), output.code)
		}
		text = lossyUTF8(output.stdout)
	} else {
		text, err = g.RunRead(ctx, args)
	}
	if err != nil {
		if options.Until == nil && !options.All && !g.HeadExists(ctx) {
			return []CommitInfo{}, nil
		}
		return nil, err
	}
	if options.All {
		g.SeedCommitGraph()
	}
	result, err := ParseLog(text)
	if err != nil {
		return nil, err
	}
	if options.Until != nil {
		for i, row := range result {
			if strings.HasPrefix(strings.ToLower(row.SHA), strings.ToLower(*options.Until)) {
				end := max(int(options.Limit), i+1)
				return result[:min(end, len(result))], nil
			}
		}
	}
	return result, nil
}
func ParseLog(text string) ([]CommitInfo, error) {
	records := []CommitInfo{}
	for _, record := range strings.Split(text, "\x1e") {
		record = strings.TrimLeft(record, "\n\r")
		if record == "" {
			continue
		}
		fields := strings.SplitN(record, "\x1f", 7)
		if len(fields) < 5 {
			return nil, core.Error{Kind: core.Internal, Detail: fmt.Sprintf("bad log record: %q", record)}
		}
		date, err := time.Parse(time.RFC3339, strings.TrimSpace(fields[3]))
		if err != nil {
			date = time.Unix(0, 0).UTC()
			raw := strings.TrimSpace(fields[3])
			if len(raw) >= 19 {
				if wall, parseErr := time.ParseInLocation("2006-01-02T15:04:05", raw[:19], time.UTC); parseErr == nil {
					date = wall
				}
			}
		}
		row := CommitInfo{SHA: fields[0], ShortSHA: fields[1], Author: fields[2], Date: date.UTC(), Subject: fields[4], Parents: []string{}, Refs: []string{}}
		if len(fields) > 5 {
			row.Parents = append(row.Parents, strings.Fields(fields[5])...)
		}
		if len(fields) > 6 {
			for _, reference := range strings.Split(strings.TrimSpace(fields[6]), ",") {
				reference = strings.TrimSpace(reference)
				if reference != "" {
					row.Refs = append(row.Refs, reference)
				}
			}
		}
		records = append(records, row)
	}
	return records, nil
}
