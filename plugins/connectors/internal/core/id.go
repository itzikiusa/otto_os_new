package core

import (
	"crypto/rand"
	"encoding/binary"
	"time"
)

// NewID generates an uppercase ULID, matching otto_core::new_id.
// Its first 48 bits are a Unix millisecond timestamp; the remaining 80 bits
// come from the operating system's cryptographic random source.
func NewID() string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	var raw [16]byte
	binary.BigEndian.PutUint64(raw[:8], uint64(time.Now().UnixMilli())<<16)
	if _, err := rand.Read(raw[6:]); err != nil {
		panic(err)
	}
	// ULIDs encode 128 bits in 26 base32 characters. The first character
	// contains only three data bits, leaving the two leading bits zero.
	var encoded [26]byte
	encoded[0] = alphabet[raw[0]>>5]
	var bits uint32 = uint32(raw[0] & 31)
	available, pos := 5, 1
	for _, b := range raw[1:] {
		bits = bits<<8 | uint32(b)
		available += 8
		for available >= 5 {
			available -= 5
			encoded[pos] = alphabet[(bits>>available)&31]
			pos++
		}
	}
	return string(encoded[:])
}
