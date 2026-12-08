//go:build darwin && cgo

package ocr

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"os"
	"strings"
	"testing"
)

// The image is generated solely from public literal glyphs in this fixture.
// It never captures a screen or reads installed fonts/user images.
func fixtureJPEG(t *testing.T) []byte {
	t.Helper()
	glyphs := map[rune][]string{
		'H': {"10001", "10001", "10001", "11111", "10001", "10001", "10001"},
		'E': {"11111", "10000", "10000", "11110", "10000", "10000", "11111"},
		'L': {"10000", "10000", "10000", "10000", "10000", "10000", "11111"},
		'O': {"01110", "10001", "10001", "10001", "10001", "10001", "01110"},
		'R': {"11110", "10001", "10001", "11110", "10100", "10010", "10001"},
		'M': {"10001", "11011", "10101", "10101", "10001", "10001", "10001"},
	}
	img := image.NewRGBA(image.Rect(0, 0, 1000, 220))
	draw.Draw(img, img.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	x := 70
	for _, r := range "HELLO ROOM" {
		if r == ' ' {
			x += 50
			continue
		}
		for y, row := range glyphs[r] {
			for col, c := range row {
				if c == '1' {
					draw.Draw(img, image.Rect(x+col*12, 60+y*12, x+(col+1)*12, 60+(y+1)*12), image.NewUniform(color.Black), image.Point{}, draw.Src)
				}
			}
		}
		x += 72
	}
	var b bytes.Buffer
	if e := jpeg.Encode(&b, img, &jpeg.Options{Quality: 95}); e != nil {
		t.Fatal(e)
	}
	return b.Bytes()
}
func TestRootOnlyNativeVisionPrivateTextJPEG(t *testing.T) {
	if os.Getenv("OTTO_ROOMS_TEST_NATIVE_VISION") != "1" {
		t.Skip("root-only actual macOS Vision fixture")
	}
	var out bytes.Buffer
	if !RunStdio(bytes.NewReader(fixtureJPEG(t)), &out) {
		t.Fatal("actual Vision rejected owned JPEG")
	}
	var text string
	if e := json.Unmarshal(out.Bytes(), &text); e != nil {
		t.Fatal("child output was not a JSON string")
	}
	if !strings.Contains(text, "HELLO ROOM") {
		t.Fatal("native Vision did not recognize literal fixture text")
	}
	if !strings.HasSuffix(text, "\n") || len(text) > 32768 {
		t.Fatal("source OCR output bounds/newline mismatch")
	}
}
