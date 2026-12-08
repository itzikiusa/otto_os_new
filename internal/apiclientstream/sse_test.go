package apiclientstream

import (
	"reflect"
	"testing"
)

// Source routes/api_stream.rs six original cases, all original predicates.
func TestSourceParsesNamedEventWithMultilineData(t *testing.T) {
	e := parseSSEEvent("event: update\nid: 42\ndata: line1\ndata: line2\n\n")
	if e == nil {
		t.Fatal("event")
	}
	if e.Event != "update" {
		t.Fatal(e)
	}
	if e.ID != "42" {
		t.Fatal(e)
	}
	if e.Data != "line1\nline2" {
		t.Fatal(e)
	}
}
func TestSourceDefaultsEventNameAndSkipsComments(t *testing.T) {
	e := parseSSEEvent(": keep-alive comment\ndata: hello\n\n")
	if e == nil {
		t.Fatal("event")
	}
	if e.Event != "message" {
		t.Fatal(e)
	}
	if e.Data != "hello" {
		t.Fatal(e)
	}
}
func TestSourceFramerKeepsSplitUTF8(t *testing.T) {
	text := []byte("data: héllo 🌍\n\n")
	a := 0
	for i, b := range text {
		if b == 0xc3 {
			a = i + 1
			break
		}
	}
	b := len(text) - 4
	f := sseFramer{}
	if len(f.push(text[:a])) != 0 {
		t.Fatal("premature")
	}
	if len(f.push(text[a:b])) != 0 {
		t.Fatal("premature")
	}
	blocks := f.push(text[b:])
	if len(blocks) != 1 {
		t.Fatal(blocks)
	}
	e := parseSSEEvent(blocks[0])
	if e == nil || e.Data != "héllo 🌍" {
		t.Fatal(e)
	}
	if f.pending() != 0 {
		t.Fatal(f.pending())
	}
}
func TestSourceFramerFoldsSplitCRLF(t *testing.T) {
	f := sseFramer{}
	if len(f.push([]byte("data: a\r"))) != 0 {
		t.Fatal("premature")
	}
	if len(f.push([]byte("\n\r"))) != 0 {
		t.Fatal("premature")
	}
	b := f.push([]byte("\ndata: b\r\n\r\n"))
	if !reflect.DeepEqual(b, []string{"data: a\n\n", "data: b\n\n"}) {
		t.Fatal(b)
	}
}
func TestSourceFramerChunkingInvariant(t *testing.T) {
	stream := []byte("data: a\r\n\r\nevent: x\ndata: 🌍\n\n:c\r\n\r\ndata: tail")
	whole := sseFramer{}
	expected := whole.push(stream)
	for _, size := range []int{1, 2, 3, 5, 7} {
		f := sseFramer{}
		var got []string
		for i := 0; i < len(stream); i += size {
			got = append(got, f.push(stream[i:min(i+size, len(stream))])...)
		}
		if !reflect.DeepEqual(got, expected) {
			t.Fatal(size, got, expected)
		}
		if f.pending() != whole.pending() {
			t.Fatal(size)
		}
	}
	big := sseFramer{}
	line := make([]byte, 1024)
	for i := range line {
		line[i] = 'x'
	}
	for range 1024 {
		if len(big.push(line)) != 0 {
			t.Fatal("premature")
		}
	}
	if len(big.push([]byte("\n\n"))) != 1 {
		t.Fatal("blocks")
	}
	if big.pending() != 0 {
		t.Fatal(big.pending())
	}
}
func TestSourceEmptyBlockYieldsNothing(t *testing.T) {
	if parseSSEEvent(":\n\n") != nil {
		t.Fatal("comment became event")
	}
}

func TestStreamSSEUsesSourceLossyUTF8Grouping(t *testing.T) {
	f := sseFramer{}
	blocks := f.push([]byte{'d', 'a', 't', 'a', ':', ' ', 0xff, 0xff, 0xe2, 0x82, '\n', '\n'})
	if len(blocks) != 1 {
		t.Fatal(blocks)
	}
	e := parseSSEEvent(blocks[0])
	if e == nil || e.Data != "���" {
		t.Fatal(e)
	}
}
