// Package recapmedia validates the two bounded media formats used by Session Rooms.
package recapmedia

import (
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"
)

const (
	maxWAVLength  = 960_044
	maxJPEGLength = 256 * 1024
)

var (
	invalidWAV  = errors.New("Expected up to 30 seconds of 16 kHz mono 16-bit PCM WAV")
	invalidJPEG = errors.New("Screen sample must be a JPEG up to 1280×720 pixels and 256 KiB")
)

// Dimensions holds the content dimensions from the JPEG frame header.
type Dimensions struct {
	Width  uint16 `json:"width"`
	Height uint16 `json:"height"`
}

// Audio returns the duration of a canonical mono PCM WAV in milliseconds.
func Audio(encoded string, duration uint64) (uint64, error) {
	data, err := decode(encoded)
	if err != nil {
		return 0, errors.New("Invalid base64 WAV")
	}
	actual, err := wavDuration(data)
	if err != nil {
		return 0, err
	}
	if duration == 0 || duration > 30_000 || max(actual, duration)-min(actual, duration) > 1 {
		return 0, errors.New("WAV duration does not match metadata")
	}
	return actual, nil
}

func wavDuration(data []byte) (uint64, error) {
	if len(data) < 46 || len(data) > maxWAVLength {
		return 0, invalidWAV
	}
	read16 := func(at int) uint16 { return binary.LittleEndian.Uint16(data[at:]) }
	read32 := func(at int) uint32 { return binary.LittleEndian.Uint32(data[at:]) }
	if string(data[:4]) != "RIFF" || string(data[8:16]) != "WAVEfmt " || string(data[36:40]) != "data" ||
		uint64(read32(4)) != uint64(len(data)-8) || read32(16) != 16 ||
		read16(20) != 1 || read16(22) != 1 || read32(24) != 16_000 || read32(28) != 32_000 ||
		read16(32) != 2 || read16(34) != 16 ||
		uint64(read32(40)) != uint64(len(data)-44) || (len(data)-44)%2 != 0 {
		return 0, invalidWAV
	}
	return uint64(len(data)-44) / 32, nil
}

// Screen validates JPEG size and extracts dimensions before the native decoder
// allocates an image.
func Screen(encoded string) (Dimensions, error) {
	data, err := decode(encoded)
	if err != nil {
		return Dimensions{}, errors.New("Invalid base64 JPEG")
	}
	if len(data) < 2 || len(data) > maxJPEGLength || data[0] != 0xff || data[1] != 0xd8 {
		return Dimensions{}, invalidJPEG
	}

	at := 2
	for at+4 <= len(data) {
		if data[at] != 0xff {
			return Dimensions{}, invalidJPEG
		}
		for at < len(data) && data[at] == 0xff {
			at++
		}
		if at+3 > len(data) {
			break
		}
		marker := data[at]
		at++
		if marker == 0xda || marker == 0xd9 {
			break
		}
		size := int(binary.BigEndian.Uint16(data[at:]))
		if size < 2 || at+size > len(data) {
			break
		}
		if marker >= 0xc0 && marker <= 0xc3 {
			if size < 8 {
				break
			}
			height := binary.BigEndian.Uint16(data[at+3:])
			width := binary.BigEndian.Uint16(data[at+5:])
			if width == 0 || height == 0 || width > 1280 || height > 1280 || uint32(width)*uint32(height) > 1280*720 {
				break
			}
			return Dimensions{Width: width, Height: height}, nil
		}
		at += size
	}
	return Dimensions{}, invalidJPEG
}

func decode(encoded string) ([]byte, error) {
	// Go's decoder ignores newlines even in strict mode. The legacy decoder
	// requires canonical standard base64 without line wrapping.
	if strings.ContainsAny(encoded, "\r\n") {
		return nil, errors.New("base64 contains a newline")
	}
	return base64.StdEncoding.Strict().DecodeString(encoded)
}
