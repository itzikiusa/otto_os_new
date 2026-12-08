package browserlive

import (
	"context"
	"strings"
	"testing"
)

func TestLiveSessionScreenshotUsesRustStrictBase64(t *testing.T) {
	f := newSessionFixture(t)
	s := newFixtureSession(t, f)
	for _, data := range []string{"aW1h\nZ2U=", "Zh=="} {
		f.mu.Lock()
		f.capture = data
		f.mu.Unlock()
		if _, e := s.Screenshot(context.Background(), ScreenshotRequest{Format: ImagePNG}); e == nil || !strings.Contains(e.Error(), "bad screenshot data:") {
			t.Fatal("accepted noncanonical base64", data, e)
		}
	}
}

func TestLiveBase64SourceErrorProjection(t *testing.T) {
	for _, tc := range []struct{ input, want string }{{"A", "Invalid input length: 1"}, {"AA", "Invalid padding"}, {"AA=", "Invalid padding"}, {"=AAA", "Invalid symbol 61, offset 0."}, {"AA=A", "Invalid symbol 61, offset 2."}, {"AAAA\n", "Invalid symbol 10, offset 4."}, {"Zh==", "Invalid last symbol 104, offset 1."}, {"Zm9=", "Invalid last symbol 57, offset 2."}} {
		if _, e := decodeLiveBase64(tc.input); e == nil || e.Error() != tc.want {
			t.Fatal(tc.input, e, tc.want)
		}
	}
}
