package transcript

import (
	"bytes"
	"io"
	"os"
)

// lineTail also notices inode replacement (unlike the conversation Tailer).
// Scratch partial-line scans never advance the durable scan state.
type lineTail struct {
	path         string
	base, offset uint64
	partial      []byte
	identity     os.FileInfo
}

func (t *lineTail) read(reset func(), feed func(string)) bool {
	f, err := os.Open(t.path)
	if err != nil {
		return false
	}
	defer f.Close()
	meta, err := f.Stat()
	if err != nil {
		return false
	}
	size := uint64(meta.Size())
	restarted := size < t.offset || (t.identity != nil && !os.SameFile(t.identity, meta))
	t.identity = meta
	if restarted {
		t.offset = t.base
		t.partial = nil
		reset()
	}
	if size > t.offset {
		if _, err = f.Seek(int64(t.offset), io.SeekStart); err != nil {
			return true
		}
		fresh, err := io.ReadAll(io.LimitReader(f, int64(size-t.offset)))
		if err != nil {
			return true
		}
		t.offset += uint64(len(fresh))
		buffer := append(t.partial, fresh...)
		if nl := bytes.LastIndexByte(buffer, '\n'); nl >= 0 {
			for _, line := range bytes.Split(buffer[:nl], []byte{'\n'}) {
				feed(lossyUTF8(line))
			}
			t.partial = append([]byte{}, buffer[nl+1:]...)
		} else {
			t.partial = buffer
		}
	}
	return true
}

type ClaudeTail struct {
	lines lineTail
	state ClaudeScanState
}

func NewClaudeTail(path string) *ClaudeTail { return ClaudeTailFromOffset(path, 0) }
func ClaudeTailFromOffset(path string, base uint64) *ClaudeTail {
	return &ClaudeTail{lines: lineTail{path: path, base: base, offset: base}}
}
func (t *ClaudeTail) Path() string   { return t.lines.path }
func (t *ClaudeTail) Offset() uint64 { return t.lines.offset }
func (t *ClaudeTail) Poll() *ClaudeScan {
	if !t.lines.read(func() { t.state = ClaudeScanState{} }, t.state.FeedLine) {
		return nil
	}
	out := t.state.View()
	if len(t.lines.partial) > 0 {
		scratch := t.state
		scratch.scan = out
		scratch.FeedLine(lossyUTF8(t.lines.partial))
		out = scratch.View()
	}
	return &out
}

type CodexTail struct {
	lines        lineTail
	scan         CodexScan
	afterOrdinal uint64
}

func NewCodexTail(path string, afterOrdinal uint64) *CodexTail {
	return &CodexTail{lines: lineTail{path: path}, afterOrdinal: afterOrdinal}
}
func (t *CodexTail) Path() string         { return t.lines.path }
func (t *CodexTail) AfterOrdinal() uint64 { return t.afterOrdinal }
func (t *CodexTail) Poll() *CodexScan {
	if !t.lines.read(func() { t.scan = CodexScan{} }, func(line string) { FeedCodexLine(&t.scan, line, &t.afterOrdinal) }) {
		return nil
	}
	out := t.scan
	if len(t.lines.partial) > 0 {
		FeedCodexLine(&out, lossyUTF8(t.lines.partial), &t.afterOrdinal)
	}
	return &out
}
