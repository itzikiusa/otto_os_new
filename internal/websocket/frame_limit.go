package websocket

import (
	"encoding/binary"
	"errors"
	"io"
)

var errFrameTooLarge = errors.New("WebSocket frame exceeds source limit")

// frameLimitReader enforces Tungstenite's per-frame bound independently of
// Gorilla's aggregate message limit. It preserves fragmentation/masking bytes;
// Gorilla remains responsible for the protocol, unmasking and control frames.
type frameLimitReader struct {
	source    io.Reader
	limit     uint64
	header    []byte
	remaining uint64
}

func newFrameLimitReader(source io.Reader, limit uint64) *frameLimitReader {
	return &frameLimitReader{source: source, limit: limit}
}

// NewFrameLimitReader applies a per-frame bound to WebSocket frame bytes.
// HTTP upgrade headers and TLS records must be consumed before this reader.
// It does not impose an aggregate message limit or change protocol validation.
func NewFrameLimitReader(source io.Reader, limit uint64) io.Reader {
	return newFrameLimitReader(source, limit)
}
func (r *frameLimitReader) Read(dst []byte) (int, error) {
	if len(dst) == 0 {
		return 0, nil
	}
	if len(r.header) > 0 {
		n := copy(dst, r.header)
		r.header = r.header[n:]
		return n, nil
	}
	if r.remaining > 0 {
		n, e := r.source.Read(dst[:min(uint64(len(dst)), r.remaining)])
		r.remaining -= uint64(n)
		return n, e
	}
	var header [14]byte
	if _, e := io.ReadFull(r.source, header[:2]); e != nil {
		return 0, e
	}
	size := uint64(header[1] & 127)
	n := 2
	if size == 126 {
		n += 2
	} else if size == 127 {
		n += 8
	}
	if header[1]&128 != 0 {
		n += 4
	}
	if _, e := io.ReadFull(r.source, header[2:n]); e != nil {
		return 0, e
	}
	if size == 126 {
		size = uint64(binary.BigEndian.Uint16(header[2:4]))
	} else if size == 127 {
		size = binary.BigEndian.Uint64(header[2:10])
	}
	if size > r.limit {
		return 0, errFrameTooLarge
	}
	r.remaining = size
	r.header = append(r.header, header[:n]...)
	return r.Read(dst)
}
