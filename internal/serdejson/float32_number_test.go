package serdejson

import (
	"math"
	"testing"
)

func TestSourceFloat32NumberIntegerAndFloatingVisitors(t *testing.T) {
	for _, v := range []struct {
		raw  string
		bits uint32
	}{{"18014399583223809", 0x5a800001}, {"-18014399583223809", 0xda800001}, {"18014399583223809.0", 0x5a800000}, {"-0", 0x80000000}, {"0", 0}, {"1e39", 0x7f800000}, {"-1e39", 0xff800000}, {"0.1", 0x3dcccccd}, {" \r\n1\t", 0x3f800000}} {
		f, e := ParseFloat32Number([]byte(v.raw))
		if e != nil || math.Float32bits(f) != v.bits {
			t.Fatalf("%s bits=%08x want=%08x err=%v", v.raw, math.Float32bits(f), v.bits, e)
		}
	}
	for _, raw := range []string{"", "null", "true", "\"1\"", "01", "1x", "1e999", "1 2", "+1"} {
		if _, e := ParseFloat32Number([]byte(raw)); e == nil {
			t.Fatal("accepted", raw)
		}
	}
}
