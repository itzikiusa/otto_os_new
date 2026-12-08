package websocket

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func frameBytes(op byte, payload []byte) []byte {
	b := []byte{op, 0x80}
	switch {
	case len(payload) < 126:
		b[1] |= byte(len(payload))
	case len(payload) <= 65535:
		b[1] |= 126
		b = binary.BigEndian.AppendUint16(b, uint16(len(payload)))
	default:
		b[1] |= 127
		b = binary.BigEndian.AppendUint64(b, uint64(len(payload)))
	}
	b = append(b, 0, 0, 0, 0)
	return append(b, payload...)
}
func TestFrameLimitIsPerFrameAndPreservesFragmentedMessages(t *testing.T) {
	a := frameBytes(1, []byte("12345678"))
	b := frameBytes(0x80, []byte("abcdefgh"))
	raw := append(a, b...)
	r := newFrameLimitReader(bytes.NewReader(raw), 8)
	got, e := io.ReadAll(r)
	if e != nil || !bytes.Equal(got, raw) {
		t.Fatalf("legal fragmented message changed %x %v", got, e)
	}
	r = newFrameLimitReader(bytes.NewReader(frameBytes(0x81, []byte("123456789"))), 8)
	if _, e = io.ReadAll(r); !errors.Is(e, errFrameTooLarge) {
		t.Fatal("oversize frame accepted", e)
	}
}
func TestFrameLimitRejectsExtendedDeclaredLengthBeforePayload(t *testing.T) {
	for _, size := range []uint64{126, 65536, 1 << 63} {
		header := []byte{0x81, 0xff}
		header = binary.BigEndian.AppendUint64(header, size)
		header = append(header, 0, 0, 0, 0)
		r := newFrameLimitReader(bytes.NewReader(header), 8)
		if _, e := io.ReadAll(r); !errors.Is(e, errFrameTooLarge) {
			t.Fatal(size, e)
		}
	}
	raw := frameBytes(0x81, bytes.Repeat([]byte{'x'}, 300))
	r := newFrameLimitReader(bytes.NewReader(raw), 300)
	var out []byte
	small := make([]byte, 1)
	for {
		n, e := r.Read(small)
		out = append(out, small[:n]...)
		if e == io.EOF {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
	}
	if !bytes.Equal(out, raw) {
		t.Fatal("partial header/payload reads changed bytes")
	}
}
