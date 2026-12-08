// Package transcript is the common on-disk transcript parsing service used by
// conversation, history, turn detection and usage consumers.
package transcript

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"otto/internal/serdejson"
	"strings"
	"unicode/utf8"
)

const UnparseableType = "__unparseable__"

// ParseLine preserves malformed complete records as a stable record index.
func ParseLine(line string) any {
	value, err := decodeSourceValue([]byte(strings.TrimSpace(line)))
	if err != nil {
		return map[string]any{"type": UnparseableType}
	}
	return value
}
func decodeSourceValue(raw []byte) (any, error) {
	if _, err := serdejson.ParseValue(raw); err != nil {
		return nil, err
	}
	var value any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return normalizeValue(value), nil
}
func normalizeValue(v any) any {
	switch x := v.(type) {
	case json.Number:
		n, _ := serdejson.NormalizeNumber(string(x))
		return n
	case []any:
		for i, v := range x {
			x[i] = normalizeValue(v)
		}
	case map[string]any:
		for k, v := range x {
			x[k] = normalizeValue(v)
		}
	}
	return v
}

// ForEachRecord omits incomplete trailing writes and blank lines, while keeping
// every malformed complete record. CRLF is the same single line as in Rust.
func ForEachRecord(raw []byte, visit func(any)) int {
	end := bytes.LastIndexByte(raw, '\n')
	if end < 0 {
		return 0
	}
	text := lossyUTF8(raw[:end+1])
	n := 0
	for _, line := range strings.Split(text, "\n") {
		if strings.TrimSpace(line) != "" {
			visit(ParseLine(line))
			n++
		}
	}
	return n
}
func ParseRecords(raw []byte) []any {
	out := []any{}
	ForEachRecord(raw, func(v any) { out = append(out, v) })
	return out
}
func ReadRecords(path string) ([]any, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return ParseRecords(raw), nil
}
func ReadHeadTail(path string, head, tail uint64) ([]any, []any, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	size := uint64(stat.Size())
	if size <= head || size-head <= tail {
		raw, err := io.ReadAll(f)
		if err != nil {
			return nil, nil, err
		}
		return ParseRecords(raw), []any{}, nil
	}
	hb := make([]byte, head)
	if _, err = io.ReadFull(f, hb); err != nil {
		return nil, nil, err
	}
	if _, err = f.Seek(int64(size-tail), io.SeekStart); err != nil {
		return nil, nil, err
	}
	tb, err := io.ReadAll(f)
	if err != nil {
		return nil, nil, err
	}
	tr := []any{}
	if seam := bytes.IndexByte(tb, '\n'); seam >= 0 {
		tr = ParseRecords(tb[seam+1:])
	}
	return ParseRecords(hb), tr, nil
}

// Rust String::from_utf8_lossy replaces one invalid sequence, including its
// valid truncated prefix, rather than collapsing a run of unrelated bad bytes.
func lossyUTF8(raw []byte) string {
	if utf8.Valid(raw) {
		return string(raw)
	}
	var out strings.Builder
	for len(raw) > 0 {
		_, n := utf8.DecodeRune(raw)
		if n > 1 || raw[0] < utf8.RuneSelf {
			out.Write(raw[:n])
			raw = raw[n:]
			continue
		}
		expected := 1
		c := raw[0]
		if c >= 0xc2 && c <= 0xdf {
			expected = 2
		} else if c >= 0xe0 && c <= 0xef {
			expected = 3
		} else if c >= 0xf0 && c <= 0xf4 {
			expected = 4
		}
		consumed := 1
		for consumed < expected && consumed < len(raw) {
			b := raw[consumed]
			if b < 0x80 || b > 0xbf {
				break
			}
			if consumed == 1 && ((c == 0xe0 && b < 0xa0) || (c == 0xed && b >= 0xa0) || (c == 0xf0 && b < 0x90) || (c == 0xf4 && b >= 0x90)) {
				break
			}
			consumed++
		}
		out.WriteRune(utf8.RuneError)
		raw = raw[consumed:]
	}
	return out.String()
}
