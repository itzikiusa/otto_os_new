package recapmedia

import (
	"encoding/base64"
	"encoding/binary"
	"testing"
)

func pcm(samples int) []byte {
	wav := make([]byte, 44+samples*2)
	copy(wav, "RIFF")
	binary.LittleEndian.PutUint32(wav[4:], uint32(len(wav)-8))
	copy(wav[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(wav[16:], 16)
	binary.LittleEndian.PutUint16(wav[20:], 1)
	binary.LittleEndian.PutUint16(wav[22:], 1)
	binary.LittleEndian.PutUint32(wav[24:], 16000)
	binary.LittleEndian.PutUint32(wav[28:], 32000)
	binary.LittleEndian.PutUint16(wav[32:], 2)
	binary.LittleEndian.PutUint16(wav[34:], 16)
	copy(wav[36:], "data")
	binary.LittleEndian.PutUint32(wav[40:], uint32(len(wav)-44))
	return wav
}

func screenHeader(width, height uint16) []byte {
	image := []byte{0xff, 0xd8, 0xff, 0xc0, 0x00, 0x08, 0x08, 0x00, 0x00, 0x00, 0x00, 0x01}
	binary.BigEndian.PutUint16(image[7:], height)
	binary.BigEndian.PutUint16(image[9:], width)
	return image
}

func TestAudioAcceptsCanonicalPCMAndOneMillisecondTolerance(t *testing.T) {
	for _, tc := range []struct {
		name     string
		wav      []byte
		declared uint64
		want     uint64
	}{
		{"ordinary chunk", pcm(16000), 1000, 1000},
		{"one millisecond rounding", pcm(16000), 999, 1000},
		{"thirty second limit", pcm(480000), 30000, 30000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Audio(base64.StdEncoding.EncodeToString(tc.wav), tc.declared)
			if err != nil || got != tc.want {
				t.Fatalf("got %d, %v, want %d ms", got, err, tc.want)
			}
		})
	}
}

func TestAudioRejectsFormatLengthAndDurationChanges(t *testing.T) {
	stereo := pcm(16000)
	stereo[22] = 2
	wrongSize := pcm(16000)
	wrongSize[40] ^= 1
	for _, tc := range []struct {
		name     string
		wav      []byte
		declared uint64
	}{
		{"no samples", pcm(0), 1000},
		{"too many samples", pcm(480001), 30000},
		{"wrong frame bytes", wrongSize, 1000},
		{"stereo", stereo, 1000},
		{"duration zero", pcm(16), 0},
		{"duration outside tolerance", pcm(16000), 1002},
		{"duration over 30 seconds", pcm(480000), 30001},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Audio(base64.StdEncoding.EncodeToString(tc.wav), tc.declared); err == nil {
				t.Fatal("accepted invalid audio")
			}
		})
	}
}

func TestScreenRejectsInvalidDimensionsAndTruncatedSegments(t *testing.T) {
	image := screenHeader(1280, 720)
	got, err := Screen(base64.StdEncoding.EncodeToString(image))
	if err != nil || got != (Dimensions{Width: 1280, Height: 720}) {
		t.Fatalf("got %+v, %v", got, err)
	}
	for _, invalid := range [][]byte{
		{0xff, 0xd8, 0xff, 0xc0, 0x00},
		screenHeader(0, 720),
		screenHeader(1281, 1),
		screenHeader(1280, 721),
		append(image, make([]byte, 256*1024)...),
	} {
		if _, err := Screen(base64.StdEncoding.EncodeToString(invalid)); err == nil {
			t.Fatal("accepted invalid screen sample")
		}
	}
}

func TestMediaRejectsNoncanonicalBase64(t *testing.T) {
	valid := base64.StdEncoding.EncodeToString(screenHeader(16, 16))
	if _, err := Screen(valid[:4] + "\n" + valid[4:]); err == nil || err.Error() != "Invalid base64 JPEG" {
		t.Fatalf("expected invalid base64, got %v", err)
	}
	if _, err := Audio("Zm9=", 1); err == nil || err.Error() != "Invalid base64 WAV" {
		t.Fatalf("expected invalid base64, got %v", err)
	}
}
