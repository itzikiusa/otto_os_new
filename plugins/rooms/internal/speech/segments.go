// Package speech validates local recognizer output before it becomes recap evidence.
package speech

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"math"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"
)

const maxTranscriptBytes = 262144

var (
	errJSON       = errors.New("Speech recognizer returned invalid JSON")
	errMissing    = errors.New("Speech recognizer omitted timestamped transcription")
	errText       = errors.New("Invalid speech segment")
	errOffsets    = errors.New("Speech recognizer omitted segment offsets")
	errRange      = errors.New("Speech recognizer returned out-of-range segment")
	errTranscript = errors.New("Speech transcript exceeded chunk limit")
)

type Segment struct {
	StartMS uint64 `json:"start_ms"`
	EndMS   uint64 `json:"end_ms"`
	Text    string `json:"text"`
}

// Segments preserves the recognizer's order, including the first validation
// failure. The bounded parallel path writes each entry's own result slot.
func Segments(transcript []byte, duration uint64) ([]Segment, error) {
	if len(transcript) > maxTranscriptBytes {
		return nil, errTranscript
	}
	if !utf8.Valid(transcript) || !validSurrogates(transcript) {
		return nil, errJSON
	}
	decoder := json.NewDecoder(bytes.NewReader(transcript))
	decoder.UseNumber()
	var document any
	if err := decoder.Decode(&document); err != nil {
		return nil, errJSON
	}
	if _, err := decoder.Token(); err != io.EOF || !validValue(document, 0) {
		return nil, errJSON
	}
	entries, ok := object(document)["transcription"].([]any)
	if !ok {
		return nil, errMissing
	}
	return assemble(entries, duration)
}

func validValue(value any, depth int) bool {
	switch value := value.(type) {
	case map[string]any:
		if depth >= 127 {
			return false
		}
		for _, child := range value {
			if !validValue(child, depth+1) {
				return false
			}
		}
	case []any:
		if depth >= 127 {
			return false
		}
		for _, child := range value {
			if !validValue(child, depth+1) {
				return false
			}
		}
	case json.Number:
		number := value.String()
		if len(number) > 18 || strings.ContainsAny(number, "eE") {
			if _, err := strconv.ParseFloat(number, 64); err != nil {
				return false
			}
		}
	}
	return true
}

// Go's JSON decoder replaces lone UTF-16 surrogates. The native decoder
// rejects them. Regular JSON escape and quote syntax is checked by Decoder.
func validSurrogates(raw []byte) bool {
	for index := 0; index < len(raw); index++ {
		if raw[index] != '\\' {
			continue
		}
		index++
		if index == len(raw) || raw[index] != 'u' {
			continue
		}
		if index+4 >= len(raw) {
			return false
		}
		code, err := strconv.ParseUint(string(raw[index+1:index+5]), 16, 16)
		if err != nil {
			return false
		}
		index += 4
		switch {
		case code >= 0xDC00 && code <= 0xDFFF:
			return false
		case code >= 0xD800 && code <= 0xDBFF:
			if index+6 >= len(raw) || raw[index+1] != '\\' || raw[index+2] != 'u' {
				return false
			}
			partner, err := strconv.ParseUint(string(raw[index+3:index+7]), 16, 16)
			if err != nil || partner < 0xDC00 || partner > 0xDFFF {
				return false
			}
			index += 6
		}
	}
	return true
}

func assemble(entries []any, duration uint64) ([]Segment, error) {
	segments := make([]Segment, 0, len(entries))
	workers := min(4, runtime.GOMAXPROCS(0), len(entries)/64)
	if workers <= 1 {
		for _, entry := range entries {
			segment, err := parseSegment(entry, duration)
			if err != nil {
				return nil, err
			}
			if segment.Text != "" {
				segments = append(segments, segment)
			}
		}
		return segments, nil
	}

	type result struct {
		segment Segment
		err     error
	}
	results := make([]result, len(entries))
	var group sync.WaitGroup
	for worker := range workers {
		first := worker * len(entries) / workers
		last := (worker + 1) * len(entries) / workers
		group.Go(func() {
			for index := first; index < last; index++ {
				results[index].segment, results[index].err = parseSegment(entries[index], duration)
				if results[index].err != nil {
					break
				}
			}
		})
	}
	group.Wait()

	for _, result := range results {
		if result.err != nil {
			return nil, result.err
		}
		if result.segment.Text != "" {
			segments = append(segments, result.segment)
		}
	}
	return segments, nil
}

func object(value any) map[string]any {
	result, _ := value.(map[string]any)
	return result
}

func milliseconds(value any) (uint64, bool) {
	number, ok := value.(json.Number)
	if !ok {
		return 0, false
	}
	result, err := strconv.ParseUint(number.String(), 10, 64)
	return result, err == nil
}

func parseSegment(value any, duration uint64) (Segment, error) {
	entry := object(value)
	text, ok := entry["text"].(string)
	if !ok {
		return Segment{}, errText
	}
	text = strings.TrimSpace(text)
	offsets := object(entry["offsets"])
	start, startOK := milliseconds(offsets["from"])
	end, endOK := milliseconds(offsets["to"])
	if !startOK || !endOK {
		return Segment{}, errOffsets
	}
	limit := duration + min(1000, math.MaxUint64-duration)
	if start > end || start > duration || end > limit || len(text) > 16384 {
		return Segment{}, errRange
	}
	return Segment{StartMS: start, EndMS: min(end, duration), Text: text}, nil
}
