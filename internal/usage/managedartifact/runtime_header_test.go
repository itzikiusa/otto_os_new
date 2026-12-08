package managedartifact

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

type headerBudgetReader struct {
	data             []byte
	calls, requested int
}

func (r *headerBudgetReader) ReadAt(p []byte, off int64) (int, error) {
	r.calls++
	r.requested += len(p)
	if off != 0 || len(p) != 32 || r.calls != 1 {
		return 0, errors.New("runtime identity verification read outside its one fixed32-byte header budget")
	}
	return bytes.NewReader(r.data).ReadAt(p, off)
}
func boundedRuntimeHeaderFixture() []byte {
	data := make([]byte, 32)
	// Actual qualified arm64 runtime header claims23 load commands/2936bytes.
	// No command/symbol/string data is supplied: full SHA verification already
	// authenticates those bytes; architecture/type checking needs header only.
	binary.LittleEndian.PutUint32(data[0:4], 0xfeedfacf)
	binary.LittleEndian.PutUint32(data[4:8], 0x0100000c)
	binary.LittleEndian.PutUint32(data[12:16], 2)
	binary.LittleEndian.PutUint32(data[16:20], 23)
	binary.LittleEndian.PutUint32(data[20:24], 2936)
	return data
}
func TestRuntimeHeaderIdentityReadsExactlyOneFixedHeader(t *testing.T) {
	reader := &headerBudgetReader{data: boundedRuntimeHeaderFixture()}
	if err := VerifyRuntimeHeader(reader); err != nil {
		t.Fatal("qualified fixed header required eager symbol/command parsing", err)
	}
	if reader.calls != 1 || reader.requested != 32 {
		t.Fatal("runtime header verification exceeded constant read budget", reader.calls, reader.requested)
	}
}
func TestRuntimeHeaderIdentityRejectsWrongMagicArchitectureTypeAndTruncation(t *testing.T) {
	for _, bad := range []string{"32bit", "big-endian", "amd64", "library", "truncated"} {
		t.Run(bad, func(t *testing.T) {
			data := boundedRuntimeHeaderFixture()
			switch bad {
			case "32bit":
				binary.LittleEndian.PutUint32(data[0:4], 0xfeedface)
			case "big-endian":
				binary.BigEndian.PutUint32(data[0:4], 0xfeedfacf)
			case "amd64":
				binary.LittleEndian.PutUint32(data[4:8], 0x01000007)
			case "library":
				binary.LittleEndian.PutUint32(data[12:16], 6)
			case "truncated":
				data = data[:31]
			}
			reader := &headerBudgetReader{data: data}
			if err := VerifyRuntimeHeader(reader); err == nil {
				t.Fatal("invalid runtime header accepted", bad)
			}
			if reader.calls != 1 || reader.requested != 32 {
				t.Fatal("invalid header caused unbounded parsing", reader.calls, reader.requested)
			}
		})
	}
	if err := VerifyRuntimeHeader(nil); err == nil {
		t.Fatal("nil header source accepted")
	}
}

var _ io.ReaderAt = (*headerBudgetReader)(nil)
