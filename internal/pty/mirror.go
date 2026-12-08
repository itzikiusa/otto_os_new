package pty

import (
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"otto/internal/pty/vt"
)

const EmulatorScrollbackLines = 4000
const UnviewedScrollbackLines = 1000

type ScreenCapture struct{ screen *vt.Screen }

func (c ScreenCapture) Size() (uint16, uint16)  { rows, cols := c.screen.Size(); return cols, rows }
func (c ScreenCapture) Format(lines int) []byte { return c.screen.Snapshot(max(0, lines)) }

type OutputSnapshot struct {
	Data       []byte
	Cols, Rows uint16
	Output     *OutputSubscription
}
type EmulatorStats struct {
	ScrollbackRows  int `json:"scrollback_rows"`
	ScrollbackCap   int `json:"scrollback_cap"`
	ScrollbackBytes int `json:"scrollback_bytes"`
}

// mirror is the one output path for both local and held backends. Parser and
// publication share one mutex; the raw ring remains outside that handover.
type mirror struct {
	parserMu       sync.Mutex
	parser         *vt.Parser
	ringMu         sync.Mutex
	ring           *RingBuffer
	output         *outputHub
	epoch          time.Time
	now            func() time.Time
	lastMS         atomic.Int64
	outputRevision atomic.Uint64
	echo           *echoClock
}

func newMirror(cols, rows uint16, ring *RingBuffer) *mirror {
	return newMirrorWithClock(cols, rows, ring, nil)
}
func newMirrorWithClock(cols, rows uint16, ring *RingBuffer, now func() time.Time) *mirror {
	if now == nil {
		now = time.Now
	}
	return &mirror{parser: vt.New(rows, cols, EmulatorScrollbackLines), ring: ring, output: newOutputHub(), epoch: now(), now: now, echo: newEchoClock()}
}
func (m *mirror) feed(data []byte) { m.feedOwned(append([]byte(nil), data...)) }
func (m *mirror) feedOwned(data []byte) {
	if len(data) == 0 {
		return
	}
	m.lastMS.Store(m.now().Sub(m.epoch).Milliseconds())
	m.outputRevision.Add(1)
	m.echo.output()
	m.parserMu.Lock()
	m.parser.Process(data)
	m.output.publish(data)
	m.parserMu.Unlock()
	m.ringMu.Lock()
	m.ring.Push(data)
	m.ringMu.Unlock()
}

// backdate is called before an adopting handle is published or starts reading,
// matching source Mirror's exclusive mutable borrow during construction.
func (m *mirror) backdate(age time.Duration) {
	m.epoch = m.now().Add(-max(0, age))
	m.lastMS.Store(0)
}
func (m *mirror) capture() ScreenCapture {
	m.parserMu.Lock()
	defer m.parserMu.Unlock()
	return ScreenCapture{screen: m.parser.Capture()}
}
func (m *mirror) captureAndSubscribe() (ScreenCapture, *OutputSubscription) {
	m.parserMu.Lock()
	defer m.parserMu.Unlock()
	return ScreenCapture{screen: m.parser.Capture()}, m.output.subscribe()
}
func (m *mirror) snapshotAndSubscribe(lines int) OutputSnapshot {
	capture, output := m.captureAndSubscribe()
	cols, rows := capture.Size()
	return OutputSnapshot{Data: capture.Format(lines), Cols: cols, Rows: rows, Output: output}
}
func (m *mirror) size() (uint16, uint16) {
	m.parserMu.Lock()
	defer m.parserMu.Unlock()
	rows, cols := m.parser.Size()
	return cols, rows
}
func (m *mirror) screenRows() []string {
	m.parserMu.Lock()
	defer m.parserMu.Unlock()
	rows := m.parser.Rows()
	for i := range rows {
		rows[i] = strings.TrimRightFunc(rows[i], unicode.IsSpace)
	}
	return rows
}
func (m *mirror) setHistoryCap(lines int) {
	lines = min(max(lines, 1), EmulatorScrollbackLines)
	m.parserMu.Lock()
	defer m.parserMu.Unlock()
	if m.parser.HistoryCap() != lines {
		m.parser.SetHistoryCap(lines)
	}
}
func (m *mirror) stats() EmulatorStats {
	m.parserMu.Lock()
	defer m.parserMu.Unlock()
	rows, cells := m.parser.HistoryStats()
	return EmulatorStats{ScrollbackRows: rows, ScrollbackCap: m.parser.HistoryCap(), ScrollbackBytes: cells * 32}
}
func (m *mirror) resize(cols, rows uint16, backend func() error) error {
	if err := ValidateResize(cols, rows); err != nil {
		return err
	}
	m.parserMu.Lock()
	oldRows, oldCols := m.parser.Size()
	if oldRows == rows && oldCols == cols {
		m.parserMu.Unlock()
		return nil
	}
	m.parser.Resize(rows, cols)
	m.parserMu.Unlock()
	err := backend()
	if err != nil {
		m.parserMu.Lock()
		currentRows, currentCols := m.parser.Size()
		if currentRows == rows && currentCols == cols {
			m.parser.Resize(oldRows, oldCols)
		}
		m.parserMu.Unlock()
	}
	return err
}
func (m *mirror) resetTo(cols, rows uint16, snapshot []byte, initial bool) {
	cols, rows = ClampLiveGrid(cols, rows)
	m.parserMu.Lock()
	defer m.parserMu.Unlock()
	fresh := vt.New(rows, cols, EmulatorScrollbackLines)
	fresh.Process(snapshot)
	m.parser = fresh
	if initial {
		m.ringMu.Lock()
		m.ring.Push(snapshot)
		m.ringMu.Unlock()
		m.output.publish(append([]byte(nil), snapshot...))
	} else {
		m.output.publish(m.parser.Capture().Snapshot(0))
	}
}
