package localdap

import (
	"strings"
	"testing"
)

func TestDelveReadinessRequiresItsIPv4LoopbackAnnouncement(t *testing.T) {
	for _, tc := range []struct {
		line string
		port uint16
	}{
		{"DAP server listening at: 127.0.0.1:43210", 43210},
		{"DAP server listening at: 0.0.0.0:43210", 0},
		{"DAP server listening at: localhost:43210", 0},
		{"DAP server listening at: 127.0.0.1:0", 0},
		{"some unrelated message:43210", 0},
	} {
		if got := announcedPort(tc.line); got != tc.port {
			t.Errorf("%q returned %d, want %d", tc.line, got, tc.port)
		}
	}
}

func TestDiagnosticDrainsLongAndInvalidLinesWithoutLosingNextLine(t *testing.T) {
	var lines []string
	src := "short\r\n" + strings.Repeat("a", maxDiagnosticLine+20) + "\nlast\xff"
	drainLines(strings.NewReader(src), func(line string) { lines = append(lines, line) })
	if len(lines) != 3 || lines[0] != "short" || lines[1] != strings.Repeat("a", maxDiagnosticLine)+"... [truncated]" ||
		lines[2] != "last�" {
		t.Fatalf("lost diagnostics across a long or invalid line, got %d lines", len(lines))
	}
}
