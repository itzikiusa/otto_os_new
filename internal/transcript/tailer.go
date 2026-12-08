package transcript

import (
	"bytes"
	"errors"
	"io"
	"os"
)

// Tailer offsets include bytes already carried in PartialLine. Callers discard
// their fold when Restarted is true. A Tailer is owned by one polling goroutine.
type Tailer struct {
	Path        string
	Offset      uint64
	PartialLine []byte
}
type TailDelta struct {
	Records   []any
	Restarted bool
}

func NewTailer(path string) *Tailer { return TailerAt(path, 0) }
func TailerAt(path string, offset uint64) *Tailer {
	return &Tailer{Path: path, Offset: offset, PartialLine: []byte{}}
}
func (t *Tailer) Poll() (TailDelta, error) { return t.pollPrefix(^uint64(0), ^uint64(0), nil) }
func (t *Tailer) PollLimited(maxBytes, maxRecords uint64) (TailDelta, error) {
	return t.pollPrefix(maxBytes, maxRecords, nil)
}
func (t *Tailer) PollUpTo(end, maxRecords uint64) (TailDelta, error) {
	return t.pollPrefix(end, maxRecords, &end)
}
func (t *Tailer) pollPrefix(maxBytes, maxRecords uint64, end *uint64) (TailDelta, error) {
	out := TailDelta{Records: []any{}}
	f, err := os.Open(t.Path)
	if os.IsNotExist(err) {
		return out, nil
	}
	if err != nil {
		return out, err
	}
	defer f.Close()
	stat, err := f.Stat()
	if err != nil {
		return out, err
	}
	size := uint64(stat.Size())
	if end != nil && size > *end {
		size = *end
	}
	if size < t.Offset {
		t.Offset = 0
		t.PartialLine = []byte{}
		out.Restarted = true
	}
	if size == t.Offset {
		return out, nil
	}
	if _, err = f.Seek(int64(t.Offset), io.SeekStart); err != nil {
		return out, err
	}
	remaining := uint64(0)
	if maxBytes > uint64(len(t.PartialLine)) {
		remaining = maxBytes - uint64(len(t.PartialLine))
	}
	freshLen := size - t.Offset
	if freshLen > remaining {
		return out, errors.New("transcript tail byte budget")
	}
	fresh, err := io.ReadAll(io.LimitReader(f, int64(freshLen)))
	if err != nil {
		return out, err
	}
	if uint64(len(fresh)) > remaining || uint64(bytes.Count(fresh, []byte{'\n'})) > maxRecords {
		return out, errors.New("transcript tail record budget")
	}
	t.Offset += uint64(len(fresh))
	buf := append(t.PartialLine, fresh...)
	if nl := bytes.LastIndexByte(buf, '\n'); nl >= 0 {
		out.Records = ParseRecords(buf[:nl+1])
		t.PartialLine = append([]byte{}, buf[nl+1:]...)
	} else {
		t.PartialLine = buf
	}
	return out, nil
}
func CurrentLen(path string) uint64 {
	stat, err := os.Stat(path)
	if err != nil {
		return 0
	}
	return uint64(stat.Size())
}
