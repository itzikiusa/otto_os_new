// Port of pinned vt1000.16.2 cell.rs/attrs.rs; MIT, see LICENSE.
package vt

import (
	"bytes"
	"strconv"
	"unicode/utf8"
)

type color [4]byte           // tag (default/indexed/RGB), index-or-red, green, blue
func indexed(i byte) color   { return color{1, i, 0, 0} }
func rgb(r, g, b byte) color { return color{2, r, g, b} }

type attrs struct {
	fg, bg color
	mode   byte
}
type cell struct {
	data   [22]byte
	length byte
	attrs  attrs
}

func (c cell) contents() string   { return string(c.data[:c.length&31]) }
func (c cell) hasContents() bool  { return c.length&31 > 0 }
func (c cell) wide() bool         { return c.length&128 != 0 }
func (c cell) continuation() bool { return c.length&64 != 0 }
func (c *cell) setContinuation(on bool) {
	if on {
		c.length |= 64
	} else {
		c.length &^= 64
	}
}
func (c *cell) set(r rune, a attrs) {
	c.length = 0
	c.appendRune(r)
	if RuneWidth(r) > 1 {
		c.length |= 128
	}
	c.attrs = a
}
func (c *cell) appendRune(r rune) {
	n := int(c.length & 31)
	if n >= 18 {
		return
	}
	if n == 0 && RuneWidth(r) == 0 {
		c.data[0] = ' '
		n = 1
		c.length++
	}
	count := utf8.EncodeRune(c.data[n:], r)
	c.length += byte(count)
}
func (c *cell) clear(a attrs) { c.length = 0; c.attrs = a }
func (c cell) equal(other cell) bool {
	return c.length == other.length && c.attrs == other.attrs && bytes.Equal(c.data[:c.length&31], other.data[:other.length&31])
}
func appendNumber(out []byte, n int) []byte { return strconv.AppendInt(out, int64(n), 10) }
func (a attrs) diff(out []byte, prev attrs) []byte {
	if a == prev {
		return out
	}
	if a == (attrs{}) {
		return append(out, "\x1b[m"...)
	}
	params := []int{}
	addColor := func(c color, foreground bool) {
		base := 40
		if foreground {
			base = 30
		}
		switch c[0] {
		case 0:
			params = append(params, base+9)
		case 1:
			i := int(c[1])
			if i < 8 {
				params = append(params, base+i)
			} else if i < 16 {
				params = append(params, base+i+52)
			} else {
				params = append(params, base+8, 5, i)
			}
		case 2:
			params = append(params, base+8, 2, int(c[1]), int(c[2]), int(c[3]))
		}
	}
	if a.fg != prev.fg {
		addColor(a.fg, true)
	}
	if a.bg != prev.bg {
		addColor(a.bg, false)
	}
	if a.mode&3 != prev.mode&3 {
		value := int(a.mode & 3)
		if value == 0 {
			value = 22
		}
		params = append(params, value)
	}
	for _, m := range []struct {
		bit     byte
		on, off int
	}{{4, 3, 23}, {8, 4, 24}, {16, 7, 27}} {
		if a.mode&m.bit != prev.mode&m.bit {
			if a.mode&m.bit != 0 {
				params = append(params, m.on)
			} else {
				params = append(params, m.off)
			}
		}
	}
	out = append(out, "\x1b["...)
	for i, p := range params {
		if i > 0 {
			out = append(out, ';')
		}
		out = appendNumber(out, p)
	}
	return append(out, 'm')
}
