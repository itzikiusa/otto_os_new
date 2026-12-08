package recap

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"otto/internal/telemetry"
	"path/filepath"
)

const (
	journalMinBytes = 2 * 1024 * 1024
	journalMaxBytes = 128 * 1024 * 1024
	journalMaxRow   = 384 * 1024
	journalMaxOther = 8192
	journalStride   = 128
)

type JournalIdentity struct {
	Device       uint64 `json:"dev"`
	Inode        uint64 `json:"inode"`
	Bytes        int64  `json:"len"`
	ModifiedSec  int64  `json:"msec"`
	ModifiedNano int64  `json:"mnano"`
	ChangedSec   int64  `json:"csec"`
	ChangedNano  int64  `json:"cnano"`
}

type JournalInput struct {
	Root     string          `json:"root"`
	Archive  string          `json:"archive"`
	Expected JournalIdentity `json:"expected"`
}

type JournalRow struct {
	Sequence uint64 `json:"sequence"`
	Offset   uint64 `json:"offset"`
	Length   uint64 `json:"length"`
}

type JournalCandidate struct {
	Rows         uint64       `json:"rows"`
	Extent       uint64       `json:"extent"`
	FileBytes    uint64       `json:"file_bytes"`
	Offsets      []JournalRow `json:"offsets"`
	Other        []JournalRow `json:"other"`
	SuspectBreak bool         `json:"suspect_break"`
}

type JournalProjector func(context.Context, JournalInput) (JournalCandidate, bool)

type journalIndex struct {
	offsets      []offset
	last, extent uint64
}

// A failed or declined accelerated scan never changes archive state. The
// original typed scanner continues on the same owner-authorized descriptor.
func (a *Archive) selectedIndex(ctx context.Context, f *os.File, info os.FileInfo, project JournalProjector) (journalIndex, bool) {
	if project == nil || ctx.Err() != nil || a.state.metadata.Status != Stopped ||
		!info.Mode().IsRegular() || info.Size() < journalMinBytes || info.Size() > journalMaxBytes ||
		!filepath.IsAbs(a.path) || len(filepath.Base(a.path)) != 36 || !eligibleJournal(f, info.Size()) {
		return journalIndex{}, false
	}
	input := JournalInput{
		Root: filepath.Dir(a.path), Archive: filepath.Base(a.path), Expected: journalIdentity(info),
	}
	index, err := telemetry.MeasureResult(ctx, "plugin.rooms.archive_index", func(ctx context.Context) (journalIndex, error) {
		candidate, ok := project(ctx, input)
		if ok && ctx.Err() == nil {
			index, valid := candidate.validate(f, input.Expected)
			if valid && journalStillCurrent(a.path, f, input.Expected) {
				return index, nil
			}
		}
		return journalIndex{}, errors.New("installed journal index unavailable")
	})
	return index, err == nil
}

func journalStillCurrent(dir string, f *os.File, identity JournalIdentity) bool {
	open, err := f.Stat()
	if err != nil || !open.Mode().IsRegular() || journalIdentity(open) != identity {
		return false
	}
	path, err := os.Lstat(filepath.Join(dir, "events.jsonl"))
	return err == nil && path.Mode().IsRegular() && journalIdentity(path) == identity
}

func eligibleJournal(f *os.File, extent int64) bool {
	reader := bufio.NewReaderSize(io.NewSectionReader(f, 0, extent), journalMaxRow)
	for seq := uint64(1); seq <= 16; seq++ {
		row, err := reader.ReadSlice('\n')
		if err != nil || !typedJournalRow(row, seq) {
			return false
		}
	}
	const sampleSize = 32 * 1024
	marker := []byte(`"payload":{"type":"terminal","data_base64":`)
	sample := make([]byte, sampleSize)
	var observed, terminal int
	for sixth := int64(0); sixth < 6; sixth++ {
		start := sixth * (extent - sampleSize) / 5
		if _, err := f.ReadAt(sample, start); err != nil {
			return false
		}
		remaining := sample
		if start != 0 {
			_, remaining, _ = bytes.Cut(remaining, []byte{'\n'})
		}
		for {
			line, rest, ok := bytes.Cut(remaining, []byte{'\n'})
			if !ok {
				break
			}
			observed += len(line) + 1
			if bytes.Contains(line[:min(len(line), 256)], marker) {
				terminal += len(line) + 1
			}
			remaining = rest
		}
	}
	return observed > 0 && terminal*5 >= observed*4
}

func typedJournalRow(row []byte, seq uint64) bool {
	var event Event
	return len(row) > 0 && row[len(row)-1] == '\n' && json.Unmarshal(row, &event) == nil && event.Seq == seq
}

func (c JournalCandidate) validate(f *os.File, identity JournalIdentity) (journalIndex, bool) {
	if c.FileBytes != uint64(identity.Bytes) || c.Rows > c.Extent || c.Extent > c.FileBytes ||
		uint64(len(c.Offsets)) != (c.Rows+journalStride-1)/journalStride || len(c.Other) > journalMaxOther {
		return journalIndex{}, false
	}
	index := journalIndex{offsets: make([]offset, 0, len(c.Offsets)), last: c.Rows, extent: c.Extent}
	for i, row := range c.Offsets {
		if row.Sequence != uint64(i)*journalStride+1 || row.Offset >= c.Extent || row.Length != 0 ||
			(i == 0 && row.Offset != 0) || (i > 0 && row.Offset <= index.offsets[i-1].position) {
			return journalIndex{}, false
		}
		index.offsets = append(index.offsets, offset{row.Sequence, row.Offset})
	}

	var previousSeq, previousEnd uint64
	var scratch []byte
	for _, row := range c.Other {
		if row.Sequence <= previousSeq || row.Sequence > c.Rows || row.Offset < previousEnd ||
			row.Offset >= c.Extent || row.Length < 1 || row.Length > min(journalMaxRow, c.Extent-row.Offset) {
			return journalIndex{}, false
		}
		end := row.Offset + row.Length
		stride := (row.Sequence - 1) / journalStride
		start := index.offsets[stride]
		if row.Offset < start.position || (start.seq == row.Sequence && row.Offset != start.position) ||
			(stride+1 < uint64(len(index.offsets)) && end > index.offsets[stride+1].position) {
			return journalIndex{}, false
		}
		previousSeq, previousEnd = row.Sequence, end
		n := int(row.Length)
		if cap(scratch) < n {
			scratch = make([]byte, n)
		}
		scratch = scratch[:n]
		if _, err := f.ReadAt(scratch, int64(row.Offset)); err != nil {
			return journalIndex{}, false
		}
		if !typedJournalRow(scratch, row.Sequence) {
			index.last, index.extent = row.Sequence-1, row.Offset
			index.offsets = index.offsets[:(index.last+journalStride-1)/journalStride]
			return index, true
		}
	}
	if c.SuspectBreak {
		return journalIndex{}, false
	}
	if c.Extent < c.FileBytes {
		var last [1]byte
		if _, err := f.ReadAt(last[:], int64(c.FileBytes-1)); err != nil || last[0] == '\n' {
			return journalIndex{}, false
		}
	}
	return index, true
}
