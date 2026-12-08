package sqlast

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"strings"
	"testing"
)

func TestChunkTransportHasFiniteFramesAndNoTotalDocumentCap(t *testing.T) {
	text := strings.Repeat("é🦀\n", 450000)
	var output bytes.Buffer
	if err := WriteChunks(&output, strings.NewReader(text), 7); err != nil {
		t.Fatal(err)
	}
	wire := output.Bytes()
	for len(wire) > 0 {
		if len(wire) < 4 {
			t.Fatal("short header")
		}
		n := binary.BigEndian.Uint32(wire[:4])
		wire = wire[4:]
		if n > 7 {
			t.Fatal("oversize frame")
		}
		if n == 0 {
			if len(wire) != 0 {
				t.Fatal("trailing wire")
			}
			break
		}
		wire = wire[n:]
	}
	got, err := io.ReadAll(NewChunkReader(oneByteReader{bytes.NewReader(output.Bytes())}, 7))
	if err != nil || string(got) != text {
		t.Fatalf("chunk roundtrip len=%d %v", len(got), err)
	}
}
func TestChunkTransportRejectsTruncationAndLeavesNextEnvelope(t *testing.T) {
	for _, wire := range [][]byte{{}, {0, 0}, {0, 0, 0, 3, 'x'}, {0, 0, 0, 8}} {
		if _, err := io.ReadAll(NewChunkReader(bytes.NewReader(wire), 7)); err == nil {
			t.Fatalf("accepted truncated/oversize chunk %x", wire)
		}
	}
	var output bytes.Buffer
	if err := WriteChunks(&output, strings.NewReader("hello"), 3); err != nil {
		t.Fatal(err)
	}
	output.WriteString("next")
	source := bytes.NewReader(output.Bytes())
	body, err := io.ReadAll(NewChunkReader(source, 3))
	if err != nil || string(body) != "hello" {
		t.Fatal(string(body), err)
	}
	next, _ := io.ReadAll(source)
	if string(next) != "next" {
		t.Fatalf("body consumed next envelope: %q", next)
	}
	if err := WriteChunks(io.Discard, strings.NewReader("x"), 0); !errors.Is(err, ErrProtocol) {
		t.Fatal(err)
	}
}
