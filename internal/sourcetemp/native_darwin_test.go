//go:build darwin && cgo && otto_sourcetemp_native

package sourcetemp

import (
	"os"
	"testing"
)

// ROOT ONLY: invokes the actual Darwin confstr boundary, with no subprocess,
// directory scan, profile lookup or file writes. This is a native query receipt,
// not a disk durability or full application proof.
func TestNativeDarwinStandardTempUsesConfstr(t *testing.T) {
	if os.Getenv("OTTO_TEST_SOURCE_TEMP_NATIVE") != "1" {
		t.Skip("root-only native Darwin confstr gate")
	}
	got, e := CaptureFromTMPDIR(nil)
	if e != nil || got.Standard == "" || got.UTF8 != "/tmp" {
		t.Fatal(got, e)
	}
	t.Logf("actual Darwin standard-temp=%q; absent UTF8 TMPDIR=%q", got.Standard, got.UTF8)
}
