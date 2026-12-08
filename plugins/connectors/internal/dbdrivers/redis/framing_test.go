package redis

import (
	"strings"
	"testing"
)

func TestFramesFragmentationAndRESP3Shapes(t *testing.T) {
	for _, wire := range []string{"+hello\r\n", "-ERR fixture\r\n", ":42\r\n", ",1.25\r\n", "#f\r\n", "_\r\n", "(123456789012345678901\r\n", "$3\r\nfoo\r\n", "$-1\r\n", "!11\r\nERR fixture\r\n", "=7\r\ntxt:abc\r\n", "~2\r\n:1\r\n:2\r\n", ">2\r\n+message\r\n+payload\r\n", "|1\r\n+k\r\n+v\r\n+data\r\n", "%1\r\n+k\r\n+v\r\n", "*0\r\n", "~-1\r\n", ">0\r\n"} {
		for chunk := 1; chunk <= len(wire); chunk++ {
			f := newFrames(defaultLimits())
			for pos := 0; pos < len(wire); pos += chunk {
				if err := f.accept([]byte(wire[pos:min(pos+chunk, len(wire))])); err != nil {
					t.Fatalf("%q chunk%d: %v", wire, chunk, err)
				}
			}
			if !f.atBoundary() {
				t.Fatalf("unfinished %q", wire)
			}
		}
	}
}
func TestFramesRejectDeclarationBeforePayload(t *testing.T) {
	for _, wire := range []string{"$1000000000\r\n", "*1000000000\r\n", "%1000000000\r\n", "*2\r\n$60\r\n", "$99999999999999999999999\r\n", "$3\r\nfooXX", "*1\r\n*1\r\n*1\r\n*1\r\n", "+" + strings.Repeat("x", 65) + "\r\n", "+bad\n", "?unknown\r\n"} {
		if err := newFrames(limits{64, 8, 3}).accept([]byte(wire)); err == nil {
			t.Fatalf("accepted %q", wire)
		}
	}
}
func TestFramesPipelineSharesByteAndNodeBudgets(t *testing.T) {
	for _, wire := range []string{strings.Repeat(":0\r\n", 9), "+" + strings.Repeat("x", 35) + "\r\n+" + strings.Repeat("y", 35) + "\r\n"} {
		if err := newFrames(limits{64, 8, 3}).accept([]byte(wire)); err == nil {
			t.Fatal("pipeline escaped cumulative budget")
		}
	}
	f := newFrames(limits{64, 8, 3})
	if err := f.accept([]byte("+OK\r\n")); err != nil {
		t.Fatal(err)
	}
	f.resetBudget()
	if err := f.accept([]byte("+OK\r\n")); err != nil {
		t.Fatal(err)
	}
}
