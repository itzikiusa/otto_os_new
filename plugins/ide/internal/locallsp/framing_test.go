package locallsp

import (
	"bufio"
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestSourceFramingRejectsOversizedBodyBeforeAllocating(t *testing.T) {
	if _, e := ReadMessage(bufio.NewReader(strings.NewReader("Content-Length: 16777217\r\n\r\n"))); e == nil || !strings.Contains(e.Error(), "16 MiB") {
		t.Fatal(e)
	}
}
func TestSourceFramingBoundsLineAndTotalHeaders(t *testing.T) {
	for _, s := range []string{"X-Extra: " + strings.Repeat("x", 8192) + "\r\nContent-Length: 0\r\n\r\n", strings.Repeat("X: value\r\n", 1000) + "Content-Length: 0\r\n\r\n"} {
		if _, e := ReadMessage(bufio.NewReader(strings.NewReader(s))); e == nil || !strings.Contains(e.Error(), "8 KiB") {
			t.Fatal(e)
		}
	}
}
func TestSourceFramingRejectsDuplicateAndTruncatedHeaders(t *testing.T) {
	if _, e := ReadMessage(bufio.NewReader(strings.NewReader("Content-Length: 0\r\nContent-Length: 1\r\n\r\nx"))); e == nil {
		t.Fatal("duplicate accepted")
	}
	if _, e := ReadMessage(bufio.NewReader(strings.NewReader("Content-Length: 4\r\n"))); !errors.Is(e, io.ErrUnexpectedEOF) {
		t.Fatal(e)
	}
}
func TestSourceFramingFragmentedEmptyBodyAndEOF(t *testing.T) {
	r := bufio.NewReaderSize(strings.NewReader("Content-Type: application/vscode-jsonrpc; charset=utf-8\r\ncontent-length: 2\r\n\r\n{}Content-Length: 0\r\n\r\n"), 1)
	b, e := ReadMessage(r)
	if e != nil || string(b) != "{}" {
		t.Fatal(string(b), e)
	}
	b, e = ReadMessage(r)
	if e != nil || b == nil || len(b) != 0 {
		t.Fatal(b, e)
	}
	if b, e = ReadMessage(r); e != io.EOF || b != nil {
		t.Fatal(b, e)
	}
	var out bytes.Buffer
	if e = WriteMessage(&out, []byte("🦀")); e != nil || out.String() != "Content-Length: 4\r\n\r\n🦀" {
		t.Fatal(out.String(), e)
	}
}
func TestFramingSourceTruncatedBodyProjectsUnexpectedEOF(t *testing.T) {
	for _, wire := range []string{"Content-Length: 2\r\n\r\n", "Content-Length: 2\r\n\r\nx"} {
		if _, e := ReadMessage(bufio.NewReader(strings.NewReader(wire))); !errors.Is(e, io.ErrUnexpectedEOF) {
			t.Fatal("source read_exact body error", e)
		}
	}
}
func TestFramingSourcePlusLengthAccepted(t *testing.T) {
	b, e := ReadMessage(bufio.NewReader(strings.NewReader("Content-Length: +2\r\n\r\n{}")))
	if e != nil || string(b) != "{}" {
		t.Fatal(string(b), e)
	}
}
