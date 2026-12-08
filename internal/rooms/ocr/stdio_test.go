package ocr

import (
	"bytes"
	"io"
	"testing"
)

func TestInvalidJPEGNeverReachesNativeStdio(t *testing.T) {
	for _, b := range [][]byte{[]byte("not JPEG"), {0xff, 0xd8, 0xff, 0xd9}, make([]byte, 262145)} {
		var out bytes.Buffer
		if RunStdio(bytes.NewReader(b), &out) || out.Len() != 0 {
			t.Fatal("invalid image returned output")
		}
	}
}
func TestUnreadableStdinFailsWithoutOutput(t *testing.T) {
	var out bytes.Buffer
	if RunStdio(failRead{}, &out) || out.Len() != 0 {
		t.Fatal("read failure returned output")
	}
}

type failRead struct{}

func (failRead) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
