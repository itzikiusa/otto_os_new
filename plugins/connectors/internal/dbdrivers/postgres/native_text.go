package postgres

import (
	"encoding/binary"
	"fmt"
	"strconv"
	"strings"
)

// numericText keeps PostgreSQL's decimal display scale and special values.
// The wire groups are base 10,000, with weight groups preceding the decimal.
func numericText(raw []byte) (string, bool) {
	if len(raw) < 8 {
		return "", false
	}
	digits := int(binary.BigEndian.Uint16(raw[:2]))
	weight := int(int16(binary.BigEndian.Uint16(raw[2:4])))
	scale := int(binary.BigEndian.Uint16(raw[6:8]))
	var out strings.Builder
	switch binary.BigEndian.Uint16(raw[4:6]) {
	case 0x0000:
	case 0x4000:
		out.WriteByte('-')
	case 0xc000:
		return "NaN", true
	case 0xd000:
		return "Infinity", true
	case 0xf000:
		return "-Infinity", true
	default:
		return "", false
	}
	if len(raw) < 8+digits*2 {
		return "", false
	}
	group := func(i int) uint16 {
		if i < 0 || i >= digits {
			return 0
		}
		return binary.BigEndian.Uint16(raw[8+2*i:])
	}
	if weight < 0 {
		out.WriteByte('0')
	} else {
		out.WriteString(strconv.Itoa(int(group(0))))
		for i := 1; i <= weight; i++ {
			fmt.Fprintf(&out, "%04d", group(i))
		}
	}
	if scale > 0 {
		var fractional strings.Builder
		for i := weight + 1; fractional.Len() < scale; i++ {
			fmt.Fprintf(&fractional, "%04d", group(i))
		}
		out.WriteByte('.')
		out.WriteString(fractional.String()[:scale])
	}
	return out.String(), true
}

// bitText renders the high bits of each native BIT/VARBIT wire byte.
func bitText(raw []byte) (string, bool) {
	if len(raw) < 4 {
		return "", false
	}
	size := int32(binary.BigEndian.Uint32(raw[:4]))
	if size < 0 || uint64(size) > uint64(len(raw)-4)*8 {
		return "", false
	}
	var out strings.Builder
	out.Grow(int(size))
	for i := range int(size) {
		if raw[4+i/8]&(0x80>>(i%8)) != 0 {
			out.WriteByte('1')
		} else {
			out.WriteByte('0')
		}
	}
	return out.String(), true
}
