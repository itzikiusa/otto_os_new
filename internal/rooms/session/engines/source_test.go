package engines

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"otto/internal/core"
	"strings"
	"testing"
	"unicode/utf8"
)

func wav(samples int) []byte {
	b := make([]byte, 44+samples*2)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(len(b)-8))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 1)
	binary.LittleEndian.PutUint32(b[24:], 16000)
	binary.LittleEndian.PutUint32(b[28:], 32000)
	binary.LittleEndian.PutUint16(b[32:], 2)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(len(b)-44))
	return b
}
func TestSourceAcceptsOnlyBoundedMonoPCM(t *testing.T) {
	if n, e := ValidateWAV(wav(16000)); e != nil || n != 1000 {
		t.Fatalf("duration %d error %v", n, e)
	}
	for _, b := range [][]byte{wav(0), wav(480001), []byte("not audio")} {
		if _, e := ValidateWAV(b); e == nil {
			t.Fatal("invalid accepted")
		}
	}
	for _, at := range []int{22, 40, 24} {
		b := wav(16000)
		b[at] ^= 1
		if _, e := ValidateWAV(b); e == nil {
			t.Fatalf("header %d accepted", at)
		}
	}
	if n, e := ValidateWAV(wav(480000)); e != nil || n != 30000 {
		t.Fatal(n, e)
	}
}
func TestSourceTimestampedSegmentsPreserveHebrewRejectOffsets(t *testing.T) {
	s, e := parseSegments([]byte(`{"transcription":[{"text":" שלום ","offsets":{"from":0,"to":900}}]}`), 1000)
	if e != nil || len(s) != 1 || s[0] != (SpeechSegment{0, 900, "שלום"}) {
		t.Fatal(s, e)
	}
	for _, v := range []string{`{}`, `{"transcription":[{"text":"a","offsets":{"from":900,"to":1}}]}`, `{"transcription":[{"text":"a","offsets":{"from":0,"to":90000}}]}`, `{"transcription":[{"text":"a","offsets":{"from":0.0,"to":1}}]}`, `{"transcription":[{"text":"a","offsets":{"from":0,"to":1e400}}]}`} {
		if _, e := parseSegments([]byte(v), 1000); e == nil {
			t.Fatal("invalid segments accepted")
		}
	}
	s, e = parseSegments([]byte(`{"transcription":[{"text":" ","offsets":{"from":0,"to":0}},{"text":"a","offsets":{"from":0,"to":2000}}]}`), 1000)
	if e != nil || len(s) != 1 || s[0].EndMS != 1000 {
		t.Fatal(s, e)
	}
}
func TestSourceSettingsRequireLocalPathsBoundedThreads(t *testing.T) {
	c := Config{WhisperExecutable: "whisper-cli", WhisperModel: "model.bin", Language: "he", Threads: 2}
	if c.Validate() == nil {
		t.Fatal("relative accepted")
	}
	c.WhisperExecutable = "/tmp/whisper-cli"
	c.WhisperModel = "/tmp/model.bin"
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	c.Threads = 8
	if c.Validate() == nil {
		t.Fatal("threads accepted")
	}
}
func TestSourceMalformedLargeJPEGCannotReachNativeDecoder(t *testing.T) {
	for _, b := range [][]byte{[]byte("hello"), {0xff, 0xd8, 0xff, 0xe0, 0xff, 0xff}} {
		if _, _, e := JPEGDimensions(b); e == nil {
			t.Fatal("invalid accepted")
		}
	}
	b := []byte{0xff, 0xd8, 0xff, 0xc0, 0, 8, 8, 2, 208, 5, 0, 0}
	w, h, e := JPEGDimensions(b)
	if e != nil || w != 1280 || h != 720 {
		t.Fatal(w, h, e)
	}
	b[9] = 6
	if _, _, e = JPEGDimensions(b); e == nil {
		t.Fatal("width accepted")
	}
	b = append(b, make([]byte, 262145-len(b))...)
	if _, _, e = JPEGDimensions(b); e == nil {
		t.Fatal("size accepted")
	}
}
func TestSourceNoUnicodeOrTailLost(t *testing.T) {
	text := strings.Repeat("שלום, room!\n", 5000)
	parts := split(text, 24000)
	for _, p := range parts {
		if len(p) > 24000 || !utf8.ValidString(p) {
			t.Fatal("bad chunk")
		}
	}
	if strings.Join(parts, "") != text || len(split("", 24000)) != 0 {
		t.Fatal("loss")
	}
}
func TestSourceBoundedReaderRejectsOverflow(t *testing.T) {
	if _, e := readBounded(bytes.NewReader(make([]byte, outputLimit+1))); e == nil {
		t.Fatal("overflow accepted")
	}
	b, e := readBounded(strings.NewReader("ok"))
	if e != nil || string(b) != "ok" {
		t.Fatal(string(b), e)
	}
	if _, e = readBounded(io.MultiReader(strings.NewReader("x"), errorReader{})); e == nil {
		t.Fatal("reader failure accepted")
	} else {
		var typed core.Error
		if !errors.As(e, &typed) || typed.Kind != core.Upstream || typed.Detail != "Recognition process output: unexpected EOF" {
			t.Fatal(e)
		}
	}
}

type errorReader struct{}

func (errorReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }
