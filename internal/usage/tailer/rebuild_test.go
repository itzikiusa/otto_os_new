package tailer

import (
	"bufio"
	"io"
	"os"
	"otto/internal/transcript"
	"path/filepath"
	"testing"
	"unicode/utf8"
)

// The Rust rebuild helpers are themselves cfg(test), not a live historical
// rewrite path. Keep their source assertions test-only here as well.
func completeLines(path string, visit func(uint64, string) bool) (uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	reader := bufio.NewReaderSize(f, 256*1024)
	offset := uint64(0)
	for {
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if err == io.EOF {
				return offset, nil
			}
			return offset, err
		}
		more := visit(offset, transcript.LossyUTF8(line))
		offset += uint64(len(line))
		if !more {
			return offset, nil
		}
	}
}
func rebuildMinDate(paths []string) (int, *string) {
	n := 0
	var earliest *string
	for _, p := range paths {
		hasUsage := false
		_, _ = completeLines(p, func(_ uint64, line string) bool {
			u := transcript.ParseClaudeLine(line)
			if u == nil {
				return true
			}
			hasUsage = true
			if u.Timestamp == nil || len(*u.Timestamp) < 10 || !utf8.ValidString((*u.Timestamp)[:10]) {
				return true
			}
			date := (*u.Timestamp)[:10]
			if earliest == nil || date < *earliest {
				earliest = &date
			}
			return false
		})
		if hasUsage {
			n++
		}
	}
	return n, earliest
}
func TestSourceRebuildStreamsDedupsAndKeepsFinalUsage(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a.jsonl"), filepath.Join(root, "b.jsonl")
	writeTranscript(t, a, assistantRecord("m1", 3, false)+"{\"type\":\"user\"}\n"+assistantRecord("m1", 9, true))
	writeTranscript(t, b, assistantRecord("m1", 9, true)+assistantRecord("m2", 4, true)+"{\"x")
	paths := []string{a, b}
	n, date := rebuildMinDate(paths)
	if n != 2 || date == nil || *date != "2026-10-03" {
		t.Fatal(n, date)
	}
	tr, _, _, _ := driverFixture(t)
	counted := map[transcript.SeenHash]bool{}
	keys := []transcript.SeenHash{}
	offsets := []uint64{}
	for _, p := range paths {
		open := map[transcript.SeenHash]int{}
		lines := []transcript.ClaudeLine{}
		offset, err := completeLines(p, func(_ uint64, line string) bool {
			parsed := transcript.ParseClaudeLine(line)
			if parsed == nil {
				return true
			}
			if parsed.DedupKey == nil {
				lines = append(lines, *parsed)
				return true
			}
			hash := transcript.SeenKeyHash(*parsed.DedupKey)
			if counted[hash] {
				return true
			}
			if index, ok := open[hash]; ok {
				transcript.MergeMax(&lines[index], *parsed)
			} else {
				open[hash] = len(lines)
				lines = append(lines, *parsed)
			}
			return true
		})
		if err != nil {
			t.Fatal(err)
		}
		offsets = append(offsets, offset)
		for _, line := range lines {
			if line.DedupKey != nil {
				hash := transcript.SeenKeyHash(*line.DedupKey)
				counted[hash] = true
				keys = append(keys, hash)
			}
			tr.record(line.Usage, line.Timestamp, [2]string{"external", ClaudeSessionStem(p)}, "claude", nil)
		}
	}
	if len(tr.pending) != 2 || tr.pending[0].OutputTokens != 9 || tr.pending[1].OutputTokens != 4 || len(keys) != 2 {
		t.Fatal(tr.pending, keys)
	}
	md, _ := os.Stat(b)
	if offsets[1] != uint64(md.Size()-3) {
		t.Fatal(offsets)
	}
}
