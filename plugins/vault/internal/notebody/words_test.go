package notebody

import (
	"math/rand"
	"strings"
	"testing"
)

func TestWordCountAtByteBlockBoundaries(t *testing.T) {
	random := rand.New(rand.NewSource(31))
	characters := []rune("abc \x00\x09\x0a\x0b\x0c\x0d\x10\x1c\x1d\x1e\x1f\x7f\u0085\u00a0\u2002\u200b\u2028\u2029\u3000hié𐐀世界")
	for i := 0; i < 4096; i++ {
		var input strings.Builder
		for size := random.Intn(512); size > 0; size-- {
			input.WriteRune(characters[random.Intn(len(characters))])
		}
		if got, want := countWords(input.String()), len(strings.Fields(input.String())); got != want {
			t.Fatalf("countWords(%q) = %d, want %d", input.String(), got, want)
		}
	}
}

func BenchmarkScanBodyFourMiB(b *testing.B) {
	const prose = "The lifecycle of this job depends on the preceding task. Read the note before trying another step.\n"
	const markup = "## Overview [[guide#setup|Setup]]\nRun `[skip](other)` with #runtime to see ![[drawing]] and [more](src%20reference.md).\n"
	chapter := strings.Repeat(prose, 47) + markup
	input := strings.Repeat(chapter, (4*1024*1024)/len(chapter)+1)[:4*1024*1024]
	b.ReportAllocs()
	b.SetBytes(int64(len(input)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		Scan(input)
	}
}
