package pty

import "testing"

func TestTurnOutputRevisionCountsBytesNotSnapshotOrElapsedClock(t *testing.T) {
	m := newMirror(80, 24, NewRing(DefaultMaxLines, DefaultMaxBytes))
	m.resetTo(80, 24, []byte("restored history"), true)
	if m.outputRevision.Load() != 0 {
		t.Fatal("restored snapshot claimed new output")
	}
	m.feedOwned([]byte("first"))
	first := m.outputRevision.Load()
	// Equal millisecond observations are valid. Keep this boundary deterministic
	// without a sleep or an assertion on the host scheduler's clock precision.
	stamp := m.lastMS.Load()
	m.feedOwned([]byte("second"))
	m.lastMS.Store(stamp)
	if first == 0 || m.outputRevision.Load() != first+1 {
		t.Fatal("distinct same-clock output lost its turn fence")
	}
	revision := m.outputRevision.Load()
	m.feedOwned(nil)
	m.resetTo(80, 24, []byte("snapshot again"), true)
	if m.outputRevision.Load() != revision {
		t.Fatal("empty output or snapshot changed actual output identity")
	}
}
