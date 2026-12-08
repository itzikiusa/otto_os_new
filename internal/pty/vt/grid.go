// Port of pinned vt1000.16.2 grid.rs, including all Otto patches; MIT.
package vt

type grid struct {
	rows                []*row
	height, width       int
	p, saved            pos
	top, bottom         int
	origin, savedOrigin bool
	history             []*row
	cap, offset         int
}

func newGrid(rows, cols, history int, allocate bool) *grid {
	g := &grid{height: rows, width: cols, bottom: rows - 1, cap: history}
	if allocate {
		g.allocate()
	}
	return g
}
func (g *grid) allocate() {
	if len(g.rows) == 0 {
		for range g.height {
			g.rows = append(g.rows, newRow(g.width))
		}
	}
}
func (g *grid) clone() *grid {
	copyGrid := *g
	copyGrid.rows = make([]*row, len(g.rows))
	for i, r := range g.rows {
		copyGrid.rows[i] = r.clone()
	}
	copyGrid.history = append([]*row(nil), g.history...)
	return &copyGrid
}
func (g *grid) clear() {
	g.p, g.saved = pos{}, pos{}
	for _, r := range g.rows {
		r.clear(attrs{})
	}
	g.top, g.bottom = 0, g.height-1
	g.origin, g.savedOrigin = false, false
}
func (g *grid) pushHistory(r *row) {
	if g.cap <= 0 {
		return
	}
	r.trim()
	g.history = append(g.history, r)
	if len(g.history) > g.cap {
		g.history[0] = nil
		g.history = g.history[1:]
	}
}
func (g *grid) setCap(n int) {
	g.cap = max(0, n)
	if len(g.history) > g.cap {
		g.history = append([]*row(nil), g.history[len(g.history)-g.cap:]...)
	}
	g.offset = min(g.offset, len(g.history))
}
func (g *grid) resize(height, width int) {
	if g.cap > 0 && height > 0 && width > 0 {
		if width != g.width {
			g.rewrap(height, width)
		} else if height != g.height {
			for len(g.rows) > height {
				if g.p.row+1 < len(g.rows) && g.rows[len(g.rows)-1].contentLen() == 0 {
					g.rows = g.rows[:len(g.rows)-1]
				} else {
					r := g.rows[0]
					g.rows = g.rows[1:]
					g.pushHistory(r)
					g.p.row = max(0, g.p.row-1)
				}
			}
			for len(g.rows) < height {
				if len(g.history) > 0 {
					index := len(g.history) - 1
					r := g.history[index].clone()
					g.history = g.history[:index]
					r.pad(width)
					g.rows = append([]*row{r}, g.rows...)
					g.p.row++
				} else {
					g.rows = append(g.rows, newRow(width))
				}
			}
		}
		g.height, g.width = height, width
		g.top, g.bottom = 0, height-1
		g.offset = min(g.offset, len(g.history))
		g.clampTop(false)
		g.clampBottom(false)
		g.clampCol()
		g.saved.row = min(g.saved.row, height-1)
		g.saved.col = min(g.saved.col, width-1)
		return
	}
	if width != g.width {
		for _, r := range g.rows {
			r.wrapped = false
		}
	}
	if g.bottom == g.height-1 {
		g.bottom = height - 1
	}
	g.height, g.width = height, width
	for _, r := range g.rows {
		r.resize(width)
	}
	if len(g.rows) > height {
		g.rows = g.rows[:height]
	}
	for len(g.rows) < height {
		g.rows = append(g.rows, newRow(width))
	}
	g.bottom = min(g.bottom, height-1)
	if g.bottom < g.top {
		g.top = 0
	}
	g.clampTop(false)
	g.clampBottom(false)
	g.clampCol()
	g.saved.row = min(g.saved.row, height-1)
	g.saved.col = min(g.saved.col, width-1)
}
func (g *grid) rewrap(height, width int) {
	cursorAbs := len(g.history) + g.p.row
	cursorCol := g.p.col
	all := append(append([]*row(nil), g.history...), g.rows...)
	lines := [][]cell{}
	acc := []cell{}
	cursorLine, cursorOffset := 0, 0
	for i, r := range all {
		take := len(r.cells)
		if !r.wrapped {
			take = r.contentLen()
		}
		if i == cursorAbs {
			cursorLine, cursorOffset = len(lines), len(acc)+cursorCol
		}
		acc = append(acc, r.cells[:take]...)
		if !r.wrapped {
			lines = append(lines, acc)
			acc = nil
		}
	}
	if len(acc) > 0 {
		lines = append(lines, acc)
	}
	if len(lines) == 0 {
		lines = append(lines, nil)
	}
	sequence := []*row{}
	newCursorRow, newCursorCol := -1, 0
	for li, cells := range lines {
		start := 0
		for {
			end := min(start+width, len(cells))
			if end < len(cells) && cells[end].continuation() && end > start {
				end--
			}
			last := end >= len(cells)
			if li == cursorLine && newCursorRow < 0 && (cursorOffset < end || last) {
				newCursorRow = len(sequence)
				newCursorCol = min(max(0, cursorOffset-start), max(0, width-1))
			}
			r := &row{cells: append([]cell(nil), cells[start:end]...), wrapped: !last}
			sequence = append(sequence, r)
			if last {
				break
			}
			start = end
		}
	}
	for _, r := range sequence {
		r.pad(width)
	}
	if newCursorRow < 0 {
		newCursorRow = max(0, len(sequence)-1)
		newCursorCol = 0
	}
	start := max(0, len(sequence)-height)
	if newCursorRow < start {
		start = newCursorRow
	}
	end := min(start+height, max(len(sequence), start+1))
	if end < len(sequence) {
		sequence = sequence[:end]
	}
	split := min(start, len(sequence))
	visible := append([]*row(nil), sequence[split:]...)
	keepFrom := max(0, split-g.cap)
	g.history = nil
	for _, r := range sequence[keepFrom:split] {
		g.pushHistory(r)
	}
	for _, r := range visible {
		r.pad(width)
	}
	for len(visible) < height {
		visible = append(visible, newRow(width))
	}
	g.rows = visible
	g.p = pos{min(max(0, newCursorRow-start), height-1), min(newCursorCol, width-1)}
}
func (g *grid) setPos(p pos) {
	if g.origin {
		p.row = min(65535, p.row+g.top)
	}
	g.p = p
	g.clampTop(g.origin)
	g.clampBottom(g.origin)
	g.clampCol()
}
func (g *grid) save()          { g.saved, g.savedOrigin = g.p, g.origin }
func (g *grid) restore()       { g.p, g.origin = g.saved, g.savedOrigin }
func (g *grid) inRegion() bool { return g.p.row >= g.top && g.p.row <= g.bottom }
func (g *grid) clampTop(region bool) int {
	if region && g.p.row < g.top {
		n := g.top - g.p.row
		g.p.row = g.top
		return n
	}
	return 0
}
func (g *grid) clampBottom(region bool) int {
	bottom := g.height - 1
	if region {
		bottom = g.bottom
	}
	if g.p.row > bottom {
		n := g.p.row - bottom
		g.p.row = bottom
		return n
	}
	return 0
}
func (g *grid) clampCol() { g.p.col = min(g.p.col, g.width-1) }
func (g *grid) rowInc(n int, scroll bool) int {
	region := g.inRegion()
	g.p.row = min(65535, g.p.row+n)
	lines := g.clampBottom(region)
	if scroll && region {
		g.scrollUp(lines)
		return lines
	}
	return 0
}
func (g *grid) rowDec(n int, scroll bool) {
	region := g.inRegion()
	extra := max(0, n-g.p.row)
	g.p.row = max(0, g.p.row-n)
	lines := g.clampTop(region)
	if scroll {
		g.scrollDown(lines + extra)
	}
}
func (g *grid) colWrap(width int, wrap bool) {
	if g.p.col > g.width-width {
		previous := g.p
		g.p.col = 0
		scrolled := g.rowInc(1, true)
		previous.row -= scrolled
		g.rows[previous.row].wrapped = wrap && previous.row+1 == g.p.row
	}
}
func (g *grid) scrollUp(n int) {
	for range min(n, g.height-g.top) {
		g.rows = append(g.rows, nil)
		copy(g.rows[g.bottom+2:], g.rows[g.bottom+1:])
		g.rows[g.bottom+1] = newRow(g.width)
		removed := g.rows[g.top]
		copy(g.rows[g.top:], g.rows[g.top+1:])
		g.rows = g.rows[:len(g.rows)-1]
		if g.cap > 0 && g.top == 0 {
			g.pushHistory(removed)
			if g.offset > 0 {
				g.offset = min(len(g.history), g.offset+1)
			}
		}
	}
}
func (g *grid) scrollDown(n int) {
	for range n {
		copy(g.rows[g.bottom:], g.rows[g.bottom+1:])
		g.rows = g.rows[:len(g.rows)-1]
		g.rows = append(g.rows, nil)
		copy(g.rows[g.top+1:], g.rows[g.top:])
		g.rows[g.top] = newRow(g.width)
		g.rows[g.bottom].wrapped = false
	}
}
func (g *grid) setRegion(top, bottom int) {
	bottom = min(bottom, g.height-1)
	if top < bottom {
		g.top, g.bottom = top, bottom
	} else {
		g.top, g.bottom = 0, g.height-1
	}
	g.p = pos{g.top, 0}
}
func (g *grid) eraseRow(mode int, a attrs) {
	r := g.rows[g.p.row]
	switch mode {
	case 0:
		for col := g.p.col; col < g.width; col++ {
			r.erase(col, a)
		}
	case 1:
		for col := 0; col <= min(g.p.col, g.width-1); col++ {
			r.erase(col, a)
		}
	case 2:
		r.clear(a)
	}
}
func (g *grid) eraseAll(mode int, a attrs) {
	switch mode {
	case 0:
		for _, r := range g.rows[g.p.row+1:] {
			r.clear(a)
		}
		g.eraseRow(0, a)
	case 1:
		for _, r := range g.rows[:g.p.row] {
			r.clear(a)
		}
		g.eraseRow(1, a)
	case 2:
		for _, r := range g.rows {
			r.clear(a)
		}
	case 3:
		g.history = nil
		g.offset = 0
	}
}
func (g *grid) insertCells(n int) {
	r := g.rows[g.p.row]
	wide := g.p.col < g.width && r.cells[g.p.col].continuation()
	for range n {
		if wide {
			r.cells[g.p.col].setContinuation(false)
		}
		r.insert(g.p.col, cell{})
		if wide {
			r.cells[g.p.col].setContinuation(true)
		}
	}
	r.truncate(g.width)
}
func (g *grid) deleteCells(n int) {
	r := g.rows[g.p.row]
	for range min(n, g.width-g.p.col) {
		r.remove(g.p.col)
	}
	r.resize(g.width)
}
func (g *grid) eraseCells(n int, a attrs) {
	r := g.rows[g.p.row]
	for col := g.p.col; col < min(g.p.col+n, g.width); col++ {
		r.erase(col, a)
	}
}
func (g *grid) insertLines(n int) {
	for range n {
		copy(g.rows[g.bottom:], g.rows[g.bottom+1:])
		g.rows = g.rows[:len(g.rows)-1]
		g.rows = append(g.rows, nil)
		copy(g.rows[g.p.row+1:], g.rows[g.p.row:])
		g.rows[g.p.row] = newRow(g.width)
		g.rows[g.bottom].wrapped = false
	}
}
func (g *grid) deleteLines(n int) {
	for range min(n, g.height-g.p.row) {
		g.rows = append(g.rows, nil)
		copy(g.rows[g.bottom+2:], g.rows[g.bottom+1:])
		g.rows[g.bottom+1] = newRow(g.width)
		copy(g.rows[g.p.row:], g.rows[g.p.row+1:])
		g.rows = g.rows[:len(g.rows)-1]
	}
}
