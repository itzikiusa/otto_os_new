// Port of pinned vt1000.16.2 screen.rs/grid.rs/term.rs formatters; MIT.
package vt

import "strings"

func (s *Screen) Size() (uint16, uint16) { g := s.active(); return uint16(g.height), uint16(g.width) }
func (s *Screen) CursorPosition() (uint16, uint16) {
	p := s.active().p
	return uint16(p.row), uint16(p.col)
}
func (s *Screen) HistoryStats() (int, int) {
	cells := 0
	for _, r := range s.primary.history {
		cells += len(r.cells)
	}
	return len(s.primary.history), cells
}
func (s *Screen) HistoryCap() int { return s.primary.cap }
func (s *Screen) RowWrapped(index uint16) bool {
	g := s.active()
	return int(index) < len(g.rows) && g.rows[index].wrapped
}
func (s *Screen) Rows() []string {
	g := s.active()
	out := make([]string, len(g.rows))
	for i, r := range g.rows {
		out[i] = r.plain(0, g.width, false)
	}
	return out
}
func (s *Screen) Contents() string {
	g := s.active()
	var out strings.Builder
	wrapping := false
	for _, r := range g.rows {
		out.WriteString(r.plain(0, g.width, wrapping))
		if !r.wrapped {
			out.WriteByte('\n')
		}
		wrapping = r.wrapped
	}
	return strings.TrimRight(out.String(), "\n")
}
func (s *Screen) AttributesFormatted() []byte { return s.a.diff([]byte("\x1b[m"), attrs{}) }
func (s *Screen) InputModeFormatted() []byte {
	out := []byte{}
	if s.modes&modeKeypad != 0 {
		out = append(out, "\x1b="...)
	} else {
		out = append(out, "\x1b>"...)
	}
	if s.modes&modeCursor != 0 {
		out = append(out, "\x1b[?1h"...)
	} else {
		out = append(out, "\x1b[?1l"...)
	}
	if s.modes&modePaste != 0 {
		out = append(out, "\x1b[?2004h"...)
	} else {
		out = append(out, "\x1b[?2004l"...)
	}
	for _, mode := range []int{s.mouse, s.encoding} {
		if mode != 0 {
			out = append(out, "\x1b[?"...)
			out = appendNumber(out, mode)
			out = append(out, 'h')
		}
	}
	return out
}
func (s *Screen) StateFormatted() []byte {
	return append(s.ContentsFormatted(), s.InputModeFormatted()...)
}
func (s *Screen) ContentsFormatted() []byte {
	out := []byte("\x1b[?25h")
	if s.modes&modeHidden != 0 {
		out = []byte("\x1b[?25l")
	}
	out = append(out, "\x1b[m\x1b[H\x1b[J"...)
	g := s.active()
	a := attrs{}
	p := pos{}
	wrapping := false
	for i, r := range g.rows {
		out, p, a = r.formatted(out, 0, g.width, i, wrapping, &p, &a)
		wrapping = r.wrapped
	}
	out = g.cursorFormatted(out, &p, a)
	return s.a.diff(out, a)
}
func (g *grid) cursorFormatted(out []byte, previous *pos, previousAttrs attrs) []byte {
	if (previous == nil || *previous != g.p) && g.p.col >= g.width {
		target := pos{g.p.row, g.width - 1}
		if g.rows[target.row].cells[target.col].continuation() {
			target.col = g.width - 2
		}
		c := g.rows[target.row].cells[target.col]
		draw := func(p pos, c cell) {
			if previous != nil {
				out = moveFromTo(out, *previous, p)
			} else {
				out = moveTo(out, p)
			}
			out = c.attrs.diff(out, previousAttrs)
			out = append(out, c.contents()...)
			out = previousAttrs.diff(out, c.attrs)
		}
		if c.hasContents() {
			draw(target, c)
		} else {
			found := false
			for i := g.p.row - 1; i >= 0; i-- {
				target = pos{i, g.width - 1}
				if g.rows[i].cells[target.col].continuation() {
					target.col = g.width - 2
				}
				c = g.rows[i].cells[target.col]
				if c.hasContents() {
					if previous == nil || previous.row != i || previous.col < g.width {
						draw(target, c)
					}
					out = append(out, strings.Repeat("\n", g.p.row-i)...)
					found = true
					break
				}
			}
			if !found {
				target = pos{g.p.row, g.width - 1}
				if previous != nil {
					out = moveFromTo(out, *previous, target)
				} else {
					out = moveTo(out, target)
				}
				out = append(out, ' ')
				end := g.rows[target.row].cells[target.col]
				out = end.attrs.diff(out, previousAttrs)
				out = append(out, "\x1b7\x08\x1b[X\x1b8"...)
				out = previousAttrs.diff(out, end.attrs)
			}
		}
	} else if previous != nil {
		out = moveFromTo(out, *previous, g.p)
	} else {
		out = moveTo(out, g.p)
	}
	return out
}
func (s *Screen) HistoryFormatted(take int) []byte {
	out := []byte{}
	history := s.active().history
	skip := max(0, len(history)-max(0, take))
	wrapping := false
	var join *attrs
	for i, r := range history[skip:] {
		if len(r.cells) == 0 {
			out = append(out, "\x1b[0m\r\n"...)
			wrapping = false
			join = nil
			continue
		}
		wrapIn := wrapping && i > 0
		var a attrs
		var previous *attrs
		if wrapIn {
			previous = join
		}
		out, _, a = r.formatted(out, 0, len(r.cells), min(i, 65535), wrapIn, nil, previous)
		wrapping = r.wrapped
		if wrapping {
			copyAttrs := a
			join = &copyAttrs
		} else {
			out = append(out, "\x1b[0m\r\n"...)
			join = nil
		}
	}
	if wrapping {
		out = append(out, "\x1b[0m\r\n"...)
	}
	return out
}

// Snapshot is source PtyHandle::format_snapshot over immutable captured state.
func (s *Screen) Snapshot(lines int) []byte {
	out := []byte{}
	if lines > 0 {
		out = s.HistoryFormatted(lines)
	}
	if len(out) > 0 {
		for i := 1; i < s.active().height; i++ {
			out = append(out, "\r\n"...)
		}
	}
	out = append(out, "\x1b[2J\x1b[H"...)
	return append(out, s.StateFormatted()...)
}
