package mcpstdio

import (
	"bufio"
	"bytes"
	"io"
	"strings"
	"testing"
)

// Source mcp_tools.rs::bounded_lines_drop_an_oversized_line_and_continue, including
// its32-byte focused cap; real actor limit is separately8MiB.
func TestToolsFramingBoundedLineDrainsAndRecovers(t *testing.T) {
	reader := bufio.NewReaderSize(strings.NewReader(strings.Repeat("x", 100000)+"\n{\"id\":1}\nlast"), 16)
	buffer := make([]byte, 0, 32)
	got, err := readBoundedLine(reader, &buffer, 32)
	if err != nil || got != boundedTooLong || len(buffer) != 0 || cap(buffer) != 0 {
		t.Fatalf("oversize state=%v err=%v len/cap%d/%d", got, err, len(buffer), cap(buffer))
	}
	got, err = readBoundedLine(reader, &buffer, 32)
	if err != nil || got != boundedReady || string(buffer) != "{\"id\":1}\n" {
		t.Fatalf("recovered state=%v err=%v body%q", got, err, buffer)
	}
	got, err = readBoundedLine(reader, &buffer, 32)
	if err != nil || got != boundedReady || string(buffer) != "last" {
		t.Fatalf("partial final state=%v err=%v body%q", got, err, buffer)
	}
	got, err = readBoundedLine(reader, &buffer, 32)
	if err != nil || got != boundedEOF || len(buffer) != 0 {
		t.Fatalf("EOF state=%v err=%v", got, err)
	}
}
func TestToolsFramingExactByteBoundaryIncludesNewline(t *testing.T) {
	for _, tc := range []struct {
		input string
		want  boundedLine
		body  string
	}{
		{"", boundedEOF, ""}, {"1234", boundedReady, "1234"}, {"123\n", boundedReady, "123\n"}, {"1234\n", boundedTooLong, ""}, {"12345", boundedTooLong, ""},
		{"界\n", boundedReady, "界\n"}, {"界界", boundedTooLong, ""}, {string([]byte{0xff, '\n'}), boundedReady, string([]byte{0xff, '\n'})},
	} {
		var buffer []byte
		got, err := readBoundedLine(bufio.NewReaderSize(strings.NewReader(tc.input), 16), &buffer, 4)
		if err != nil || got != tc.want || string(buffer) != tc.body {
			t.Fatalf("synthetic input%q state%v err%v body%q", tc.input, got, err, buffer)
		}
	}
}
func TestToolsFramingReadErrorAndRealSourceCap(t *testing.T) {
	var buffer []byte
	got, err := readBoundedLine(bufio.NewReader(io.MultiReader(strings.NewReader("partial"), serverFailureReader{})), &buffer, 32)
	if err != io.ErrUnexpectedEOF {
		t.Fatalf("read error state%v err%v", got, err)
	}
	input := bytes.NewBufferString(strings.Repeat("x", toolsMaxLineBytes) + "\n{}\n")
	reader := bufio.NewReader(input)
	got, err = readBoundedLine(reader, &buffer, toolsMaxLineBytes)
	if err != nil || got != boundedTooLong {
		t.Fatalf("real limit state%v err%v", got, err)
	}
	got, err = readBoundedLine(reader, &buffer, toolsMaxLineBytes)
	if err != nil || got != boundedReady || string(buffer) != "{}\n" {
		t.Fatalf("real recovery state%v err%v", got, err)
	}
	if toolsMaxLineBytes != 8*1024*1024 {
		t.Fatal("source8MiB boundary changed")
	}
}
