// Package engines implements the local, bounded Session Rooms recap engines.
// Native process entry points are separate from pure media/evidence validation.
package engines

import (
	"encoding/binary"
	"encoding/json"
	"io"
	"otto/internal/core"
	"otto/internal/orderedjson"
	"path/filepath"
	"strconv"
	"strings"
	"unicode/utf8"
)

const outputLimit = 256 * 1024

type Config struct {
	WhisperExecutable string `json:"whisper_executable"`
	WhisperModel      string `json:"whisper_model"`
	Language          string `json:"language"`
	Threads           uint8  `json:"threads"`
}
type SpeechSegment struct {
	StartMS uint64 `json:"start_ms"`
	EndMS   uint64 `json:"end_ms"`
	Text    string `json:"text"`
}

func invalid(s string) error  { return core.Error{Kind: core.Invalid, Detail: s} }
func upstream(s string) error { return core.Error{Kind: core.Upstream, Detail: s} }
func (c Config) Validate() error {
	if c.Threads < 1 || c.Threads > 4 || !(c.Language == "auto" || c.Language == "en" || c.Language == "he") {
		return invalid("Choose auto, en or he and 1–4 recognition threads")
	}
	for _, s := range []string{c.WhisperExecutable, c.WhisperModel} {
		if !filepath.IsAbs(s) || len(s) > 4096 {
			return invalid("Choose absolute paths for whisper-cli and a multilingual model")
		}
	}
	return nil
}
func ValidateWAV(b []byte) (uint64, error) {
	bad := func() (uint64, error) { return 0, invalid("Expected up to 30 seconds of 16 kHz mono 16-bit PCM WAV") }
	if len(b) < 46 || len(b) > 960044 {
		return bad()
	}
	u16 := func(n int) uint16 { return binary.LittleEndian.Uint16(b[n:]) }
	u32 := func(n int) uint32 { return binary.LittleEndian.Uint32(b[n:]) }
	if string(b[:4]) != "RIFF" || string(b[8:16]) != "WAVEfmt " || string(b[36:40]) != "data" || uint64(u32(4)) != uint64(len(b)-8) || u32(16) != 16 || u16(20) != 1 || u16(22) != 1 || u32(24) != 16000 || u32(28) != 32000 || u16(32) != 2 || u16(34) != 16 || uint64(u32(40)) != uint64(len(b)-44) || (len(b)-44)%2 != 0 {
		return bad()
	}
	return uint64(len(b)-44) / 32, nil
}
func get(v any, key string) any {
	if o, ok := v.(*orderedjson.Object); ok {
		v, _ := o.Get(key)
		return v
	}
	return nil
}
func u64(v any) (uint64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, e := strconv.ParseUint(string(n), 10, 64)
	return i, e == nil
}
func parseSegments(b []byte, duration uint64) ([]SpeechSegment, error) {
	v, e := orderedjson.Decode(b)
	if e != nil {
		return nil, upstream("Speech recognizer returned invalid JSON")
	}
	entries, ok := get(v, "transcription").([]any)
	if !ok {
		return nil, upstream("Speech recognizer omitted timestamped transcription")
	}
	result := []SpeechSegment{}
	for _, entry := range entries {
		text, ok := get(entry, "text").(string)
		if !ok {
			return nil, upstream("Invalid speech segment")
		}
		text = strings.TrimSpace(text)
		offsets := get(entry, "offsets")
		start, a := u64(get(offsets, "from"))
		end, z := u64(get(offsets, "to"))
		if !a || !z {
			return nil, upstream("Speech recognizer omitted segment offsets")
		}
		limit := duration + 1000
		if limit < duration {
			limit = ^uint64(0)
		}
		if start > end || start > duration || end > limit || len(text) > 16384 {
			return nil, upstream("Speech recognizer returned out-of-range segment")
		}
		if text != "" {
			result = append(result, SpeechSegment{start, min(end, duration), text})
		}
	}
	return result, nil
}
func JPEGDimensions(b []byte) (uint16, uint16, error) {
	bad := func() (uint16, uint16, error) {
		return 0, 0, invalid("Screen sample must be a JPEG up to 1280×720 pixels and 256 KiB")
	}
	if len(b) > 262144 || len(b) < 2 || b[0] != 0xff || b[1] != 0xd8 {
		return bad()
	}
	at := 2
	for at+4 <= len(b) {
		if b[at] != 0xff {
			return bad()
		}
		for at < len(b) && b[at] == 0xff {
			at++
		}
		if at+3 > len(b) {
			return bad()
		}
		marker := b[at]
		at++
		if marker == 0xda || marker == 0xd9 {
			break
		}
		size := int(binary.BigEndian.Uint16(b[at:]))
		if size < 2 || at+size > len(b) {
			return bad()
		}
		if marker >= 0xc0 && marker <= 0xc3 {
			if size < 8 {
				return bad()
			}
			height := binary.BigEndian.Uint16(b[at+3:])
			width := binary.BigEndian.Uint16(b[at+5:])
			if width == 0 || height == 0 || width > 1280 || height > 1280 || uint32(width)*uint32(height) > 1280*720 {
				return bad()
			}
			return width, height, nil
		}
		at += size
	}
	return bad()
}
func split(text string, limit int) []string {
	if limit < 4 {
		panic("recap chunk limit must be at least four")
	}
	result := []string{}
	for text != "" {
		end := min(len(text), limit)
		for end < len(text) && !utf8.RuneStart(text[end]) {
			end--
		}
		result = append(result, text[:end])
		text = text[end:]
	}
	return result
}
func readBounded(r io.Reader) ([]byte, error) {
	b, e := io.ReadAll(io.LimitReader(r, outputLimit+1))
	if e != nil {
		return nil, upstream("Recognition process output: " + e.Error())
	}
	if len(b) > outputLimit {
		return nil, upstream("Recognition process output exceeded its limit")
	}
	return b, nil
}
