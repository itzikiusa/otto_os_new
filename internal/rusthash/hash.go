// Package rusthash reproduces the 64-bit Rust std DefaultHasher::new byte
// protocol. It is a deterministic compatibility hash, not a credential hash.
package rusthash

import (
	"encoding/binary"
	"math/bits"
	"sort"
)

// Hasher implements SipHash-1-3 with zero keys, as Rust's DefaultHasher::new
// does. Primitive helpers encode Rust Hash on the source's 64-bit target.
// A Hasher belongs to one caller; independent values require separate hashers.
type Hasher struct {
	v      [4]uint64
	length uint64
	tail   [8]byte
	n      int
}

func New() *Hasher {
	return &Hasher{v: [4]uint64{0x736f6d6570736575, 0x646f72616e646f6d, 0x6c7967656e657261, 0x7465646279746573}}
}
func round(v *[4]uint64) {
	v[0] += v[1]
	v[1] = bits.RotateLeft64(v[1], 13)
	v[1] ^= v[0]
	v[0] = bits.RotateLeft64(v[0], 32)
	v[2] += v[3]
	v[3] = bits.RotateLeft64(v[3], 16)
	v[3] ^= v[2]
	v[0] += v[3]
	v[3] = bits.RotateLeft64(v[3], 21)
	v[3] ^= v[0]
	v[2] += v[1]
	v[1] = bits.RotateLeft64(v[1], 17)
	v[1] ^= v[2]
	v[2] = bits.RotateLeft64(v[2], 32)
}
func (h *Hasher) block(m uint64) { h.v[3] ^= m; round(&h.v); h.v[0] ^= m }
func (h *Hasher) Write(p []byte) (int, error) {
	size := len(p)
	h.length += uint64(size)
	if h.n > 0 {
		n := copy(h.tail[h.n:], p)
		h.n += n
		p = p[n:]
		if h.n < 8 {
			return size, nil
		}
		h.block(binary.LittleEndian.Uint64(h.tail[:]))
		h.n = 0
	}
	for len(p) >= 8 {
		h.block(binary.LittleEndian.Uint64(p[:8]))
		p = p[8:]
	}
	h.n = copy(h.tail[:], p)
	return size, nil
}

// Finish does not consume or modify the stream.
func (h *Hasher) Finish() uint64 {
	c := *h
	b := (c.length & 255) << 56
	for i := 0; i < c.n; i++ {
		b |= uint64(c.tail[i]) << (8 * i)
	}
	c.block(b)
	c.v[2] ^= 255
	round(&c.v)
	round(&c.v)
	round(&c.v)
	return c.v[0] ^ c.v[1] ^ c.v[2] ^ c.v[3]
}
func (h *Hasher) Str(s string) { _, _ = h.Write([]byte(s)); _, _ = h.Write([]byte{255}) }
func (h *Hasher) Bool(v bool) {
	b := byte(0)
	if v {
		b = 1
	}
	_, _ = h.Write([]byte{b})
}
func (h *Hasher) Usize(v uint64) {
	var b [8]byte
	binary.LittleEndian.PutUint64(b[:], v)
	_, _ = h.Write(b[:])
}
func (h *Hasher) I64(v int64) { h.Usize(uint64(v)) }
func (h *Hasher) OptionString(v *string) {
	if v == nil {
		h.Usize(0)
		return
	}
	h.Usize(1)
	h.Str(*v)
}
func (h *Hasher) OptionI64(v *int64) {
	if v == nil {
		h.Usize(0)
		return
	}
	h.Usize(1)
	h.I64(*v)
}

// StringMap encodes BTreeMap<String,String>: count then ordered key/value pairs.
func (h *Hasher) StringMap(v map[string]string) {
	h.Usize(uint64(len(v)))
	keys := make([]string, 0, len(v))
	for k := range v {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		h.Str(k)
		h.Str(v[k])
	}
}
func HashString(s string) uint64 { h := New(); h.Str(s); return h.Finish() }
