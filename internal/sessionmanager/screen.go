package sessionmanager

const MaxScreenCols = 240
const MaxScreenRows = 60

type SessionScreen struct {
	Live  bool     `json:"live"`
	Cols  uint16   `json:"cols"`
	Rows  uint16   `json:"rows"`
	Lines []string `json:"lines"`
}

func clipScreenLines(rows []string) []string {
	end := len(rows)
	for end > 0 && rows[end-1] == "" {
		end--
	}
	start := max(0, end-MaxScreenRows)
	out := make([]string, 0, end-start)
	for _, line := range rows[start:end] {
		r := []rune(line)
		if len(r) > MaxScreenCols {
			line = string(r[:MaxScreenCols])
		}
		out = append(out, line)
	}
	return out
}
func (m *Manager) CaptureScreen(id string) SessionScreen {
	h := m.LiveHandle(id)
	if h == nil {
		return SessionScreen{Lines: []string{}}
	}
	rows, cols := h.ScreenSize()
	return SessionScreen{Live: true, Cols: cols, Rows: rows, Lines: clipScreenLines(h.ScreenRows())}
}
