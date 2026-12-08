package gitrun

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestOutputStderrPreservesGoPrefixSuffixWithoutCappingStdout(t *testing.T) {
	for _, n := range []int{0, 7, 32768, 32769, 65536, 65537, 120000} {
		body := make([]byte, n)
		for i := range body {
			body[i] = byte(i % 251)
		}
		var w outputStderr
		for a := 0; a < len(body); {
			b := min(a+113, len(body))
			if count, err := w.Write(body[a:b]); count != b-a || err != nil {
				t.Fatal(count, err)
			}
			a = b
		}
		want := body
		if len(body) > 65536 {
			want = append(append(append([]byte{}, body[:32768]...), []byte(fmt.Sprintf("\n... omitting %d bytes ...\n", len(body)-65536))...), body[len(body)-32768:]...)
		}
		if !bytes.Equal(w.Bytes(), want) {
			t.Fatal("Go Output stderr prefix/suffix changed", n)
		}
	}
}

func TestCaptureTargetPreservesNilAndBorrowedDirectFileDescriptors(t *testing.T) {
	writer, capture, err := captureTarget(nil)
	if err != nil || writer != nil || capture != nil {
		t.Fatal("nil stream became an owned pipe", writer, capture, err)
	}
	file, err := os.Create(filepath.Join(t.TempDir(), "direct-output"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	writer, capture, err = captureTarget(file)
	if err != nil || writer != file || capture != nil {
		t.Fatal("direct descriptor became a pipe", writer, capture, err)
	}
	if _, err = file.Write([]byte("caller still owns this descriptor")); err != nil {
		t.Fatal("borrowed file was closed", err)
	}
}
func TestCapturedWriterStillUsesSeparateManualPipe(t *testing.T) {
	var buffer bytes.Buffer
	writer, capture, err := captureTarget(&buffer)
	if err != nil || writer == nil || capture == nil || capture.target != &buffer {
		t.Fatal("captured output missing", err)
	}
	defer capture.reader.Close()
	defer capture.writer.Close()
	if writer != capture.writer {
		t.Fatal("manual pipe writer mismatch")
	}
}
