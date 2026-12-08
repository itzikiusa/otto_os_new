// Port of pinned vt1000.16.2 parser.rs/perform.rs/screen.rs; MIT.
// x/ansi supplies only the streaming DEC tokenizer, never terminal semantics.
package vt

import (
	"github.com/charmbracelet/x/ansi"
	"unicode/utf8"
)

const (
	modeKeypad byte = 1
	modeCursor byte = 2
	modeHidden byte = 4
	modeAlt    byte = 8
	modePaste  byte = 16
)

type Parser struct {
	tokenizer *ansi.Parser
	screen    *Screen
}
type Screen struct {
	primary, alternate *grid
	a, savedAttrs      attrs
	modes              byte
	mouse, encoding    int
}

func newScreen(rows, cols, history int) *Screen {
	return &Screen{primary: newGrid(rows, cols, history, true), alternate: newGrid(rows, cols, 0, false)}
}

// New uses the source order: rows, columns, retained history rows.
func New(rows, cols uint16, history int) *Parser {
	if rows == 0 || cols == 0 {
		panic("terminal grid must be nonzero")
	}
	p := &Parser{tokenizer: ansi.NewParser(), screen: newScreen(int(rows), int(cols), max(0, history))}
	p.tokenizer.SetHandler(ansi.Handler{Print: func(r rune) {
		if r != utf8.RuneError && (r < 0x80 || r >= 0xa0) {
			p.screen.text(r)
		}
	}, Execute: func(b byte) { p.screen.control(b) }, HandleEsc: func(cmd ansi.Cmd) {
		if cmd.Prefix() == 0 && cmd.Intermediate() == 0 {
			p.screen.escape(cmd.Final())
		}
	}, HandleCsi: func(cmd ansi.Cmd, params ansi.Params) { p.screen.csi(cmd, params) }})
	return p
}
func (p *Parser) Process(data []byte) { p.tokenizer.Parse(data) }
func (p *Parser) Resize(rows, cols uint16) {
	p.screen.primary.resize(int(rows), int(cols))
	p.screen.alternate.resize(int(rows), int(cols))
}
func (p *Parser) SetHistoryCap(lines int) { p.screen.primary.setCap(lines) }
func (p *Parser) Capture() *Screen {
	copyScreen := *p.screen
	copyScreen.primary = p.screen.primary.clone()
	copyScreen.alternate = p.screen.alternate.clone()
	return &copyScreen
}
func (s *Screen) active() *grid {
	if s.modes&modeAlt != 0 {
		return s.alternate
	}
	return s.primary
}
func (s *Screen) save()     { s.active().save(); s.savedAttrs = s.a }
func (s *Screen) restore()  { s.active().restore(); s.a = s.savedAttrs }
func (s *Screen) enterAlt() { s.active().offset = 0; s.modes |= modeAlt; s.alternate.allocate() }
func (s *Screen) control(b byte) {
	g := s.active()
	switch b {
	case 8:
		g.p.col = max(0, g.p.col-1)
	case 9:
		g.p.col = g.p.col - g.p.col%8 + 8
		g.clampCol()
	case 10, 11, 12:
		g.rowInc(1, true)
	case 13:
		g.p.col = 0
	}
}
func (s *Screen) escape(b byte) {
	switch b {
	case '7':
		s.save()
	case '8':
		s.restore()
	case '=':
		s.modes |= modeKeypad
	case '>':
		s.modes &^= modeKeypad
	case 'M':
		s.active().rowDec(1, true)
	case 'c':
		*s = *newScreen(s.primary.height, s.primary.width, s.primary.cap)
	}
}
func (s *Screen) text(r rune) {
	if r < 0x20 || (r >= 0x7f && r < 0xa0) {
		return
	}
	g := s.active()
	width := RuneWidth(r)
	wrap := false
	if g.p.col > g.width-width {
		last := g.rows[g.p.row].cells[g.width-1]
		wrap = last.hasContents() || last.continuation()
	}
	g.colWrap(width, wrap)
	p := g.p
	if width == 0 {
		previous := pos{-1, 0}
		if p.col > 0 {
			previous = pos{p.row, p.col - 1}
		} else if p.row > 0 && g.rows[p.row-1].wrapped {
			previous = pos{p.row - 1, g.width - 1}
		}
		if previous.row >= 0 {
			cells := g.rows[previous.row].cells
			if cells[previous.col].continuation() {
				previous.col--
			}
			cells[previous.col].appendRune(r)
		}
		return
	}
	cells := g.rows[p.row].cells
	if cells[p.col].continuation() {
		cells[p.col-1].clear(s.a)
	}
	if cells[p.col].wide() {
		cells[p.col+1].set(' ', s.a)
	}
	cells[p.col].set(r, s.a)
	g.p.col++
	if width > 1 {
		p = g.p
		if cells[p.col].wide() {
			cells[p.col+1].clear(s.a)
			if p.col+1 == g.width-1 {
				g.rows[p.row].wrapped = false
			}
		}
		cells[p.col].clear(attrs{})
		cells[p.col].setContinuation(true)
		g.p.col++
	}
}
func groups(params ansi.Params) [][]int {
	out := [][]int{}
	group := []int{}
	for _, p := range params {
		group = append(group, min(65535, max(0, p.Param(0))))
		if !p.HasMore() {
			out = append(out, group)
			group = nil
		}
	}
	if len(group) > 0 {
		out = append(out, group)
	}
	return out
}
func first(groups [][]int, index, def int) int {
	if index >= len(groups) || len(groups[index]) == 0 || groups[index][0] == 0 {
		return def
	}
	return groups[index][0]
}
func (s *Screen) csi(cmd ansi.Cmd, params ansi.Params) {
	if cmd.Intermediate() != 0 {
		return
	}
	ps := groups(params)
	g := s.active()
	n := first(ps, 0, 1)
	f := cmd.Final()
	if cmd.Prefix() == '?' {
		switch f {
		case 'h', 'l':
			for _, group := range ps {
				if len(group) == 1 {
					s.decMode(group[0], f == 'h')
				}
			}
		case 'J':
			g.eraseAll(first(ps, 0, 0), s.a)
		case 'K':
			g.eraseRow(first(ps, 0, 0), s.a)
		}
		return
	}
	if cmd.Prefix() != 0 {
		return
	}
	switch f {
	case '@':
		g.insertCells(n)
	case 'A':
		g.rowDec(n, false)
	case 'B':
		g.rowInc(n, false)
	case 'C':
		g.p.col = min(65535, g.p.col+n)
		g.clampCol()
	case 'D':
		g.p.col = max(0, g.p.col-n)
	case 'E':
		g.rowInc(n, false)
		g.p.col = 0
	case 'F':
		g.rowDec(n, false)
		g.p.col = 0
	case 'G':
		g.p.col = n - 1
		g.clampCol()
	case 'H':
		g.setPos(pos{n - 1, first(ps, 1, 1) - 1})
	case 'J':
		g.eraseAll(first(ps, 0, 0), s.a)
	case 'K':
		g.eraseRow(first(ps, 0, 0), s.a)
	case 'L':
		g.insertLines(n)
	case 'M':
		g.deleteLines(n)
	case 'P':
		g.deleteCells(n)
	case 'S':
		g.scrollUp(n)
	case 'T':
		g.scrollDown(n)
	case 'X':
		g.eraseCells(n, s.a)
	case 'd':
		g.p.row = min(n-1, g.height-1)
	case 'm':
		s.sgr(ps)
	case 'r':
		g.setRegion(n-1, first(ps, 1, g.height)-1)
	}
}
func (s *Screen) decMode(n int, on bool) {
	set := func(bit byte) {
		if on {
			s.modes |= bit
		} else {
			s.modes &^= bit
		}
	}
	mouse := func(value int) {
		if on {
			s.mouse = value
		} else if s.mouse == value {
			s.mouse = 0
		}
	}
	encoding := func(value int) {
		if on {
			s.encoding = value
		} else if s.encoding == value {
			s.encoding = 0
		}
	}
	switch n {
	case 1:
		set(modeCursor)
	case 6:
		g := s.active()
		g.origin = on
		g.setPos(pos{})
	case 9:
		mouse(9)
	case 25:
		if on {
			s.modes &^= modeHidden
		} else {
			s.modes |= modeHidden
		}
	case 47:
		if on {
			s.enterAlt()
		} else {
			s.modes &^= modeAlt
		}
	case 1000, 1002, 1003:
		mouse(n)
	case 1005, 1006:
		encoding(n)
	case 1049:
		if on {
			s.save()
			s.alternate.clear()
			s.enterAlt()
		} else {
			s.modes &^= modeAlt
			s.restore()
		}
	case 2004:
		set(modePaste)
	}
}
func (s *Screen) sgr(ps [][]int) {
	if len(ps) == 0 {
		s.a = attrs{}
		return
	}
	for i := 0; i < len(ps); i++ {
		group := ps[i]
		if len(group) == 0 {
			continue
		}
		n := group[0]
		if n == 38 || n == 48 {
			values := group[1:]
			if len(group) == 1 {
				if i+1 >= len(ps) {
					return
				}
				i++
				if len(ps[i]) != 1 {
					return
				}
				kind := ps[i][0]
				count := 0
				if kind == 2 {
					count = 3
				} else if kind == 5 {
					count = 1
				} else {
					return
				}
				values = []int{kind}
				for range count {
					if i+1 >= len(ps) {
						return
					}
					i++
					if len(ps[i]) != 1 {
						return
					}
					values = append(values, ps[i][0])
				}
			}
			valid := true
			for _, v := range values {
				valid = valid && v <= 255
			}
			if !valid {
				return
			}
			c := color{}
			if len(values) == 4 && values[0] == 2 {
				c = rgb(byte(values[1]), byte(values[2]), byte(values[3]))
			} else if len(values) == 2 && values[0] == 5 {
				c = indexed(byte(values[1]))
			} else {
				continue
			}
			if n == 38 {
				s.a.fg = c
			} else {
				s.a.bg = c
			}
			continue
		}
		if len(group) != 1 {
			continue
		}
		switch {
		case n == 0:
			s.a = attrs{}
		case n == 1 || n == 2:
			s.a.mode = (s.a.mode &^ 3) | byte(n)
		case n == 3:
			s.a.mode |= 4
		case n == 4:
			s.a.mode |= 8
		case n == 7:
			s.a.mode |= 16
		case n == 22:
			s.a.mode &^= 3
		case n == 23:
			s.a.mode &^= 4
		case n == 24:
			s.a.mode &^= 8
		case n == 27:
			s.a.mode &^= 16
		case n >= 30 && n <= 37:
			s.a.fg = indexed(byte(n - 30))
		case n == 39:
			s.a.fg = color{}
		case n >= 40 && n <= 47:
			s.a.bg = indexed(byte(n - 40))
		case n == 49:
			s.a.bg = color{}
		case n >= 90 && n <= 97:
			s.a.fg = indexed(byte(n - 82))
		case n >= 100 && n <= 107:
			s.a.bg = indexed(byte(n - 92))
		}
	}
}

// Read-only live accessors avoid copying history merely to inspect metadata.
// Parser remains externally synchronized, like the source parser.
func (p *Parser) Size() (uint16, uint16)   { return p.screen.Size() }
func (p *Parser) Rows() []string           { return p.screen.Rows() }
func (p *Parser) HistoryStats() (int, int) { return p.screen.HistoryStats() }
func (p *Parser) HistoryCap() int          { return p.screen.HistoryCap() }
