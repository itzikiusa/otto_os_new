package memory

import (
	"math"
	"strings"
	"testing"
)

func TestMemoryWireRetainsSourceF32KindsAndNonfiniteNull(t *testing.T) {
	m := remoteFixtureMemory("x")
	m.Confidence = 1
	m.Salience = float32(math.Inf(1))
	m.Title = "<tag>\u2028"
	raw, e := MarshalWire(m)
	if e != nil || !strings.Contains(string(raw), `"confidence":1.0`) || !strings.Contains(string(raw), `"salience":null`) || !strings.Contains(string(raw), "<tag>\u2028") || strings.Contains(string(raw), "undo_token") {
		t.Fatal(string(raw), e)
	}
	m.Confidence = .7
	raw, e = MarshalWire(m)
	if e != nil || !strings.Contains(string(raw), `"confidence":0.7`) {
		t.Fatal(string(raw), e)
	}
}
