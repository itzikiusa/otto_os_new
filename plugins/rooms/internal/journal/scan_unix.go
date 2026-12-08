//go:build darwin || linux

package journal

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

const (
	maxJournalBytes = 128 * 1024 * 1024
	maxRecordBytes  = 384 * 1024
	maxOtherRecords = 8192
	indexStride     = 128
)

func Scan(req Input) (*Index, error) {
	if !filepath.IsAbs(req.Root) || !validArchiveID(req.Archive) {
		return nil, errors.New("unsupported journal")
	}
	root, err := os.OpenRoot(req.Root)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	archive, err := root.Lstat(req.Archive)
	if err != nil || !archive.IsDir() {
		return nil, errors.New("unsupported journal")
	}
	file, err := root.OpenFile(filepath.Join(req.Archive, "events.jsonl"), os.O_RDONLY|syscall.O_NONBLOCK|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || scanIdentity(info) != req.Expected || info.Size() > maxJournalBytes {
		return nil, errors.New("unsupported journal")
	}
	index := &Index{
		FileBytes: uint64(info.Size()),
		Offsets:   make([]Record, 0),
		Other:     make([]Record, 0),
	}
	reader := bufio.NewReaderSize(io.LimitReader(file, info.Size()), maxRecordBytes)
	for {
		line, err := reader.ReadSlice('\n')
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		seq := index.Rows + 1
		if index.Rows%indexStride == 0 {
			index.Offsets = append(index.Offsets, Record{Sequence: seq, Offset: index.Extent})
		}
		if !canonicalTerminal(line, seq) {
			if len(index.Other) == maxOtherRecords {
				return nil, errors.New("unsupported row distribution")
			}
			index.Other = append(index.Other, Record{
				Sequence: seq, Offset: index.Extent, Length: uint64(len(line)),
			})
			index.SuspectBreak = !json.Valid(line)
		}
		index.Rows = seq
		index.Extent += uint64(len(line))
		if index.SuspectBreak {
			break
		}
	}
	after, err := file.Stat()
	if err != nil || scanIdentity(after) != req.Expected {
		return nil, errors.New("journal changed")
	}
	return index, nil
}

// Recognize the common schema and wire encoding from serde_json. Everything
// outside this exact subset is submitted to the original typed validator.
func canonicalTerminal(line []byte, expected uint64) bool {
	body, ok := bytes.CutPrefix(line, []byte(`{"seq":`))
	if !ok {
		return false
	}
	seq, body, ok := unsignedBefore(body, []byte(`,"created_at":"`))
	if !ok || seq != expected {
		return false
	}
	created, body, ok := bytes.Cut(body, []byte(`","capture_epoch":`))
	if !ok || !asciiPlainString(created) {
		return false
	}
	_, body, ok = unsignedBefore(body, []byte(`,"payload":{"type":"terminal","data_base64":"`))
	if !ok {
		return false
	}
	payload, ok := bytes.CutSuffix(body, []byte("\"}}\n"))
	return ok && asciiPlainString(payload)
}

func unsignedBefore(input, separator []byte) (uint64, []byte, bool) {
	raw, rest, found := bytes.Cut(input, separator)
	if !found || len(raw) == 0 || len(raw) > 20 || (len(raw) > 1 && raw[0] == '0') {
		return 0, nil, false
	}
	n, err := strconv.ParseUint(string(raw), 10, 64)
	return n, rest, err == nil
}

func asciiPlainString(input []byte) bool {
	for _, value := range input {
		if value < ' ' || value > '~' || value == '\\' || value == '"' {
			return false
		}
	}
	return true
}

func validArchiveID(id string) bool {
	if len(id) != 36 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		switch i {
		case 8, 13, 18, 23:
			if c != '-' {
				return false
			}
		default:
			if !('0' <= c && c <= '9' || 'a' <= c && c <= 'f' || 'A' <= c && c <= 'F') {
				return false
			}
		}
	}
	return true
}
