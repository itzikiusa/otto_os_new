package status

import (
	"bytes"
	"strconv"
	"strings"
	"unicode/utf8"
)

// parseStatus consumes Git's porcelain v2 -z form. The path is the entire
// remainder of a row. A rename or copy consumes one extra NUL record.
func parseStatus(raw []byte, untrackedCap uint32) response {
	result := response{Changes: make([]fileChange, 0)}
	var untracked uint32
	for len(raw) > 0 {
		row, remaining, _ := bytes.Cut(raw, []byte{0})
		raw = remaining
		if len(row) < 2 || row[1] != ' ' {
			continue
		}
		switch row[0] {
		case '#':
			parseHeader(&result, row[2:])
		case '1':
			if xy, path, ok := trackedPath(row, 8); ok {
				result.Changes = append(result.Changes, trackedChange(xy, path, nil))
			}
		case '2':
			var original []byte
			original, raw, _ = bytes.Cut(raw, []byte{0})
			if xy, path, ok := trackedPath(row, 9); ok {
				var orig *string
				if len(original) > 0 {
					value := lossyUTF8(original)
					orig = &value
				}
				result.Changes = append(result.Changes, trackedChange(xy, path, orig))
			}
		case 'u':
			if _, path, ok := trackedPath(row, 10); ok {
				result.Changes = append(result.Changes, fileChange{
					Path: lossyUTF8(path), Kind: "conflicted", Unstaged: true,
				})
			}
		case '?':
			untracked++
			if untracked <= untrackedCap {
				result.Changes = append(result.Changes, fileChange{
					Path: lossyUTF8(row[2:]), Kind: "untracked", Unstaged: true,
				})
			}
		}
	}
	if untracked > untrackedCap {
		result.UntrackedTotal = untracked
		result.UntrackedTruncated = true
	}
	return result
}

func parseHeader(result *response, data []byte) {
	key, value, ok := bytes.Cut(data, []byte{' '})
	if !ok {
		return
	}
	switch string(key) {
	case "branch.head":
		result.Branch = lossyUTF8(value)
	case "branch.upstream":
		upstream := lossyUTF8(value)
		result.Upstream = &upstream
	case "branch.ab":
		for _, term := range strings.Fields(string(value)) {
			n, err := strconv.ParseUint(term[1:], 10, 32)
			if err != nil {
				n = 0
			}
			switch term[0] {
			case '+':
				result.Ahead = uint32(n)
			case '-':
				result.Behind = uint32(n)
			}
		}
	}
}

func trackedPath(row []byte, separators int) (xy, path []byte, ok bool) {
	row = row[2:]
	for field := 1; field < separators; field++ {
		var value []byte
		value, row, ok = bytes.Cut(row, []byte{' '})
		if !ok {
			return nil, nil, false
		}
		if field == 1 {
			xy = value
		}
	}
	return xy, row, true
}

func trackedChange(xy, path []byte, orig *string) fileChange {
	x, y := byte('.'), byte('.')
	if len(xy) != 0 {
		x = xy[0]
	}
	if len(xy) > 1 {
		y = xy[1]
	}
	kind := "modified"
	switch {
	case x == 'R' || y == 'R':
		kind = "renamed"
	case x == 'A' || y == 'A' || x == 'C' || y == 'C':
		kind = "added"
	case x == 'D' || y == 'D':
		kind = "deleted"
	}
	return fileChange{
		Path: lossyUTF8(path), OrigPath: orig, Kind: kind,
		Staged: x != '.', Unstaged: y != '.',
	}
}

// Match Rust's from_utf8_lossy, which emits one replacement per invalid
// sequence. JSON's default conversion in Go replaces invalid bytes one by one.
func lossyUTF8(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var result strings.Builder
	for len(data) > 0 {
		r, size := utf8.DecodeRune(data)
		if r == utf8.RuneError && size == 1 {
			size = malformedPrefixLength(data)
		}
		result.WriteRune(r)
		data = data[size:]
	}
	return result.String()
}

func malformedPrefixLength(data []byte) int {
	first, lower, upper := data[0], byte(0x80), byte(0xbf)
	var width int
	switch {
	case first >= 0xc2 && first <= 0xdf:
		width = 2
	case first >= 0xe0 && first <= 0xef:
		width = 3
	case first >= 0xf0 && first <= 0xf4:
		width = 4
	default:
		return 1
	}
	switch first {
	case 0xe0:
		lower = 0xa0
	case 0xed:
		upper = 0x9f
	case 0xf0:
		lower = 0x90
	case 0xf4:
		upper = 0x8f
	}
	i := 1
	for i < min(len(data), width) && data[i] >= lower && data[i] <= upper {
		i++
		lower, upper = 0x80, 0xbf
	}
	return i
}
