package site

import (
	"encoding/binary"
	"hash/crc32"
	"otto/internal/chronotime"
	"time"
	"unicode/utf8"
)

type DOSTimestamp struct{ Time, Date uint16 }

func CRC32(b []byte) uint32 { return crc32.ChecksumIEEE(b) }
func DOSDatetime(t chronotime.Time) DOSTimestamp {
	// Chrono's second field stays 59 for a leap second. Deliberately omit the
	// nanoseconds when deriving calendar fields, avoiding leap normalization.
	v := time.Unix(t.Unix(), 0).UTC()
	year := v.Year()
	if year < 1980 {
		year = 1980
	}
	if year > 2107 {
		year = 2107
	}
	return DOSTimestamp{uint16(v.Hour()<<11 | v.Minute()<<5 | v.Second()/2), uint16((year-1980)<<9 | int(v.Month())<<5 | v.Day())}
}
func WriteZIP(files []File, stamp DOSTimestamp) []byte {
	out, central := []byte{}, []byte{}
	u16 := func(b *[]byte, v uint16) { *b = binary.LittleEndian.AppendUint16(*b, v) }
	u32 := func(b *[]byte, v uint32) { *b = binary.LittleEndian.AppendUint32(*b, v) }
	for _, f := range files {
		offset := uint32(len(out))
		crc, size := CRC32(f.Bytes), uint32(len(f.Bytes))
		u32(&out, 0x04034b50)
		for _, v := range []uint16{20, 1 << 11, 0, stamp.Time, stamp.Date} {
			u16(&out, v)
		}
		for _, v := range []uint32{crc, size, size} {
			u32(&out, v)
		}
		u16(&out, uint16(len(f.Name)))
		u16(&out, 0)
		out = append(out, []byte(f.Name)...)
		out = append(out, f.Bytes...)
		u32(&central, 0x02014b50)
		for _, v := range []uint16{20, 20, 1 << 11, 0, stamp.Time, stamp.Date} {
			u16(&central, v)
		}
		for _, v := range []uint32{crc, size, size} {
			u32(&central, v)
		}
		for _, v := range []uint16{uint16(len(f.Name)), 0, 0, 0, 0} {
			u16(&central, v)
		}
		u32(&central, 0)
		u32(&central, offset)
		central = append(central, []byte(f.Name)...)
	}
	offset, size := uint32(len(out)), uint32(len(central))
	out = append(out, central...)
	u32(&out, 0x06054b50)
	for _, v := range []uint16{0, 0, uint16(len(files)), uint16(len(files))} {
		u16(&out, v)
	}
	u32(&out, size)
	u32(&out, offset)
	u16(&out, 0)
	return out
}

// ReadZIP is the source stored-archive sanity reader, not an import validator.
func ReadZIP(z []byte) ([]File, bool) {
	span := func(at, n uint64) ([]byte, bool) {
		if at > uint64(len(z)) || n > uint64(len(z))-at {
			return nil, false
		}
		return z[at : at+n], true
	}
	u16 := func(at uint64) (uint16, bool) {
		b, ok := span(at, 2)
		if !ok {
			return 0, false
		}
		return binary.LittleEndian.Uint16(b), true
	}
	u32 := func(at uint64) (uint32, bool) {
		b, ok := span(at, 4)
		if !ok {
			return 0, false
		}
		return binary.LittleEndian.Uint32(b), true
	}
	if len(z) < 22 {
		return nil, false
	}
	end := uint64(len(z) - 22)
	sig, ok := u32(end)
	if !ok || sig != 0x06054b50 {
		return nil, false
	}
	count, ok := u16(end + 10)
	if !ok {
		return nil, false
	}
	offset, ok := u32(end + 16)
	if !ok {
		return nil, false
	}
	at := uint64(offset)
	out := make([]File, 0, int(count))
	for i := uint16(0); i < count; i++ {
		sig, ok := u32(at)
		if !ok || sig != 0x02014b50 {
			return nil, false
		}
		crc, a := u32(at + 16)
		size, b := u32(at + 24)
		nl, c := u16(at + 28)
		extra, d := u16(at + 30)
		comment, e := u16(at + 32)
		local, f := u32(at + 42)
		if !a || !b || !c || !d || !e || !f {
			return nil, false
		}
		name, ok := span(at+46, uint64(nl))
		if !ok || !utf8.Valid(name) {
			return nil, false
		}
		sig, ok = u32(uint64(local))
		if !ok || sig != 0x04034b50 {
			return nil, false
		}
		ln, a := u16(uint64(local) + 26)
		le, b := u16(uint64(local) + 28)
		if !a || !b {
			return nil, false
		}
		data, ok := span(uint64(local)+30+uint64(ln)+uint64(le), uint64(size))
		if !ok || CRC32(data) != crc {
			return nil, false
		}
		copyData := make([]byte, len(data))
		copy(copyData, data)
		out = append(out, File{string(name), copyData})
		at += 46 + uint64(nl) + uint64(extra) + uint64(comment)
	}
	return out, true
}
