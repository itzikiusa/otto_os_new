package orchestrator

import (
	"bytes"
	"io"
	"os"
	"otto/internal/transcript"
	"unicode/utf8"
)

// ReplyTail preserves the fresh-run source protocol separately from managed
// transcript.ClaudeTail: partial records require strict UTF-8, while complete
// records use Rust-lossy decoding; only file shrink resets the cursor. Event
// interpretation always uses the single shared Claude scanner.
type ReplyTail struct {
	offset  uint64
	partial []byte
	state   transcript.ClaudeScanState
}

func (t *ReplyTail) Feed(raw []byte) {
	t.offset += uint64(len(raw))
	buf := append(t.partial, raw...)
	if n := bytes.LastIndexByte(buf, '\n'); n >= 0 {
		for _, line := range bytes.Split(buf[:n], []byte{'\n'}) {
			t.state.FeedLine(transcript.LossyUTF8(line))
		}
		t.partial = append([]byte{}, buf[n+1:]...)
	} else {
		t.partial = buf
	}
}
func (t *ReplyTail) partialScan() transcript.ClaudeScan {
	if !utf8.Valid(t.partial) {
		return transcript.ClaudeScan{}
	}
	return transcript.ScanClaude(string(t.partial))
}
func (t *ReplyTail) Reply() *string {
	if value := t.partialScan().LastTurnText; value != nil {
		return value
	}
	return t.state.View().LastTurnText
}
func (t *ReplyTail) APIError() *string {
	if value := t.state.View().APIError; value != nil {
		return value
	}
	return t.partialScan().APIError
}
func (t *ReplyTail) Poll(path string) (uint64, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := uint64(info.Size())
	if size < t.offset {
		*t = ReplyTail{}
	}
	if size == t.offset {
		return 0, nil
	}
	if _, err = f.Seek(int64(t.offset), io.SeekStart); err != nil {
		return 0, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, int64(size-t.offset)))
	if err != nil {
		return 0, err
	}
	t.Feed(raw)
	return uint64(len(raw)), nil
}
