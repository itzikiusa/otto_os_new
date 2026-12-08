// Port of pinned vt1000.16.2 row.rs/term.rs; MIT, see LICENSE.
package vt

import "strings"

type pos struct{ row, col int }
type row struct {
	cells   []cell
	wrapped bool
}

func newRow(cols int) *row { return &row{cells: make([]cell, cols)} }
func (r *row) clone() *row { return &row{cells: append([]cell(nil), r.cells...), wrapped: r.wrapped} }
func (r *row) clear(a attrs) {
	for i := range r.cells {
		r.cells[i].clear(a)
	}
	r.wrapped = false
}
func (r *row) contentLen() int {
	n := len(r.cells)
	for n > 0 && r.cells[n-1].equal(cell{}) {
		n--
	}
	return n
}
func (r *row) pad(n int) {
	if len(r.cells) < n {
		r.cells = append(r.cells, make([]cell, n-len(r.cells))...)
	}
}
func (r *row) trim() {
	n := len(r.cells)
	if !r.wrapped {
		n = min(n, max(1, r.contentLen()))
	}
	r.cells = append([]cell(nil), r.cells[:n]...)
}
func (r *row) resize(n int) { r.pad(n); r.cells = r.cells[:n]; r.wrapped = false }
func (r *row) clearWide(col int) {
	if r.cells[col].wide() {
		r.cells[col+1].clear(r.cells[col+1].attrs)
	} else if r.cells[col].continuation() {
		r.cells[col-1].clear(r.cells[col-1].attrs)
	}
}
func (r *row) erase(col int, a attrs) {
	wide := r.cells[col].wide()
	r.clearWide(col)
	r.cells[col].clear(a)
	edge := len(r.cells) - 1
	if wide {
		edge--
	}
	if col == edge {
		r.wrapped = false
	}
}
func (r *row) insert(i int, c cell) {
	r.cells = append(r.cells, cell{})
	copy(r.cells[i+1:], r.cells[i:])
	r.cells[i] = c
	r.wrapped = false
}
func (r *row) remove(i int) {
	r.clearWide(i)
	copy(r.cells[i:], r.cells[i+1:])
	r.cells = r.cells[:len(r.cells)-1]
	r.wrapped = false
}
func (r *row) truncate(n int) {
	r.cells = r.cells[:n]
	r.wrapped = false
	if n > 0 && r.cells[n-1].wide() {
		r.cells[n-1].clear(r.cells[n-1].attrs)
	}
}
func (r *row) plain(start, width int, wrapping bool) string {
	var out strings.Builder
	previousWide := false
	previousCol := start
	for col := start; col < min(start+width, len(r.cells)); col++ {
		c := r.cells[col]
		if previousWide {
			previousWide = false
			continue
		}
		previousWide = c.wide()
		if c.hasContents() {
			out.WriteString(strings.Repeat(" ", max(0, col-previousCol)))
			previousCol = col
			out.WriteString(c.contents())
			previousCol++
			if c.wide() {
				previousCol++
			}
		}
	}
	if previousCol == start && wrapping {
		out.WriteByte('\n')
	}
	return out.String()
}
func moveTo(out []byte, p pos) []byte {
	if p == (pos{}) {
		return append(out, "\x1b[H"...)
	}
	out = append(out, "\x1b["...)
	out = appendNumber(out, p.row+1)
	out = append(out, ';')
	out = appendNumber(out, p.col+1)
	return append(out, 'H')
}
func countCode(out []byte, n int, code byte) []byte {
	if n == 0 {
		return out
	}
	out = append(out, "\x1b["...)
	if n != 1 {
		out = appendNumber(out, n)
	}
	return append(out, code)
}
func moveFromTo(out []byte, from, to pos) []byte {
	if to.row == from.row+1 && to.col == 0 {
		return append(out, "\r\n"...)
	}
	if from.row == to.row && from.col < to.col {
		return countCode(out, to.col-from.col, 'C')
	}
	if to != from {
		return moveTo(out, to)
	}
	return out
}
func (r *row) formatted(out []byte, start, width, index int, wrapping bool, previousPos *pos, previousAttrs *attrs) ([]byte, pos, attrs) {
	previousWide := false
	p := pos{index, start}
	if wrapping {
		p = pos{index - 1, len(r.cells)}
	}
	if previousPos != nil {
		p = *previousPos
	}
	a := attrs{}
	if previousAttrs != nil {
		a = *previousAttrs
	}
	if wrapping && r.cells[start].equal(cell{}) {
		out = (attrs{}).diff(out, a)
		a = attrs{}
		out = append(out, " \x08\x1b[X"...)
		p = pos{index, 0}
	}
	eraseCol := -1
	eraseAttrs := attrs{}
	flushErase := func(col int, last bool) {
		next := pos{index, eraseCol}
		if wrapping && p.row+1 == next.row && p.col >= len(r.cells) {
			if next.col > 0 {
				out = append(out, strings.Repeat(" ", next.col)...)
			} else {
				out = append(out, " \x08"...)
			}
		} else {
			out = moveFromTo(out, p, next)
		}
		p = next
		out = eraseAttrs.diff(out, a)
		a = eraseAttrs
		if last {
			out = append(out, "\x1b[K"...)
		} else {
			out = countCode(out, col-eraseCol, 'X')
		}
		eraseCol = -1
	}
	for col := start; col < min(start+width, len(r.cells)); col++ {
		c := r.cells[col]
		if previousWide {
			previousWide = false
			continue
		}
		previousWide = c.wide()
		next := pos{index, col}
		if eraseCol >= 0 && (c.hasContents() || c.attrs != eraseAttrs) {
			flushErase(col, false)
		}
		if !c.equal(cell{}) {
			if c.hasContents() {
				if next != p {
					wide := 0
					if c.wide() {
						wide = 1
					}
					if !wrapping || p.row+1 != next.row || p.col < len(r.cells)-wide || next.col != 0 {
						out = moveFromTo(out, p, next)
					}
					p = next
				}
				out = c.attrs.diff(out, a)
				a = c.attrs
				p.col++
				if c.wide() {
					p.col++
				}
				out = append(out, c.contents()...)
			} else if eraseCol < 0 {
				eraseCol = col
				eraseAttrs = c.attrs
			}
		}
	}
	if eraseCol >= 0 {
		flushErase(0, true)
	}
	return out, p, a
}
