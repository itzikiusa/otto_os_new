package history

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"sort"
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
	target := ""
	if options.Until != nil {
		target = strings.TrimSpace(*options.Until)
		if target == "" {
			options.Until = nil
		} else {
			_, badHex := hex.DecodeString(target + strings.Repeat("0", len(target)%2))
			if len(target) < 4 || len(target) > 64 || badHex != nil {
				return nil, fmt.Errorf("until must be a commit sha: %s", target)
			}
			target = strings.ToLower(target)
		}
	}
	args := []string{"log", "--no-show-signature"}
	unfiltered := options.Path == nil && options.Grep == nil && options.Author == nil && !options.Follow
	if options.NativeGraph {
		if !unfiltered || !options.All {
			return nil, invalid("native graph ordering requires unfiltered all-ref history")
		}
		return g.graphLog(ctx, options, target)
	}
	if unfiltered {
		args = append(args, "--decorate=full", "--decorate-refs=refs/*", "--decorate-refs=HEAD")
	}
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
		stop := func(data []byte) bool {
			for {
				at := bytes.IndexByte(data[offset:], 0x1e)
				if at < 0 {
					return false
				}
				end := offset + at
				record := strings.TrimLeft(string(data[offset:end]), "\n\r")
				completed++
				if strings.HasPrefix(record, target) {
					seen = true
				}
				offset = end + 1
				if seen && completed >= int(options.Limit) {
					return true
				}
			}
		}
		output, captureErr := g.capture(ctx, args, stdoutCeiling, false, stop, 0)
		err = captureErr
		if err == nil && output.code != 0 {
			err = classifyError(string(output.stderr), string(output.stdout), output.code)
		}
		if seen && completed >= int(options.Limit) {
			output.stdout = output.stdout[:offset]
		}
		text = lossyUTF8(output.stdout)
	} else {
		text, err = g.RunRead(ctx, args)
	}
	if err != nil {
		if ctx.Err() == nil && options.Until == nil && !options.All && !g.HeadExists(ctx) {
			return []CommitInfo{}, nil
		}
		return nil, err
	}
	result, err := parseLog(text, unfiltered)
	if err != nil {
		return nil, err
	}
	if options.Until != nil {
		for i, row := range result {
			if strings.HasPrefix(row.SHA, target) {
				end := max(int(options.Limit), i+1)
				return result[:min(end, len(result))], nil
			}
		}
	}
	return result, nil
}
func parseLog(text string, fullDecorations bool) ([]CommitInfo, error) {
	records := []CommitInfo{}
	for _, record := range strings.Split(text, "\x1e") {
		record = strings.Trim(record, "\n\r")
		if record == "" {
			continue
		}
		fields := strings.Split(record, "\x1f")
		if len(fields) < 5 {
			return nil, fmt.Errorf("bad log record: %q", record)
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
		if fullDecorations && len(row.SHA) == 40 {
			row.ShortSHA = row.SHA[:7]
		}
		if len(fields) > 6 {
			row.Refs = logDecorations(fields[6], fullDecorations)
		}
		records = append(records, row)
	}
	return records, nil
}

// The daemon's unfiltered libgit2 path emits HEAD first, then reference
// names in full-ref order. Use complete names so local and remote names are
// unambiguous. Git's comma-space separator leaves legal embedded commas intact.
func logDecorations(value string, full bool) []string {
	delimiter := ","
	if full {
		delimiter = ", "
	}
	refs := []string{}
	for ref := range strings.SplitSeq(value, delimiter) {
		if ref = strings.TrimSpace(ref); ref != "" {
			refs = append(refs, ref)
		}
	}
	if !full {
		return refs
	}
	sort.SliceStable(refs, func(i, j int) bool {
		return strings.TrimPrefix(refs[i], "tag: ") < strings.TrimPrefix(refs[j], "tag: ")
	})
	for i, ref := range refs {
		switch {
		case strings.HasPrefix(ref, "HEAD -> "):
			if branch, ok := strings.CutPrefix(ref, "HEAD -> refs/heads/"); ok {
				refs[i] = "HEAD -> " + branch
			} else {
				refs[i] = "HEAD"
			}
		case strings.HasPrefix(ref, "refs/heads/"):
			refs[i] = strings.TrimPrefix(ref, "refs/heads/")
		case strings.HasPrefix(ref, "refs/remotes/"):
			refs[i] = strings.TrimPrefix(ref, "refs/remotes/")
		case strings.HasPrefix(ref, "tag: refs/tags/"):
			refs[i] = "tag: " + strings.TrimPrefix(ref, "tag: refs/tags/")
		}
	}
	return refs
}
