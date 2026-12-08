package locallsp

import (
	"bufio"
	"fmt"
	"io"
	"strings"
	"testing"
)

type zeroStream struct{}

func (zeroStream) Read(buffer []byte) (int, error) {
	clear(buffer)
	return len(buffer), nil
}

type countedStream struct{ written int }

func (stream *countedStream) Write(buffer []byte) (int, error) {
	stream.written += len(buffer)
	return len(buffer), nil
}

func TestRelayPreservesOversizedResponseAndNextFrame(t *testing.T) {
	length := MaxBodyBytes + 1
	header := fmt.Sprintf("Content-Length: %d\r\n\r\n", length)
	next := "Content-Length: 2\r\n\r\n{}"
	source := io.MultiReader(strings.NewReader(header), io.LimitReader(zeroStream{}, int64(length)), strings.NewReader(next))
	sink := &countedStream{}
	if err := RelayMessages(sink, bufio.NewReader(source), 1<<30); err != nil {
		t.Fatal(err)
	}
	if expected := len(header) + length + len(next); sink.written != expected {
		t.Fatalf("relayed %d bytes, expected %d", sink.written, expected)
	}
	if err := RelayMessages(io.Discard, bufio.NewReader(strings.NewReader("Content-Length: 1073741825\r\n\r\n")), 1<<30); err == nil {
		t.Fatal("oversized peer payload was accepted")
	}
}
