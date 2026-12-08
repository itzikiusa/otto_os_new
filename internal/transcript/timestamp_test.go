package transcript

import "testing"

func TestTurnTimestampMatchesChronoSystemTimeLeapBridge(t *testing.T) {
	got := ParseTimestamp("2016-12-31T23:59:60.25Z")
	if got == nil || got.String() != "2017-01-01T00:00:00.250+00:00" {
		t.Fatal(got)
	}
}
