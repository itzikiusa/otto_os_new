package engines

import (
	"context"
	"testing"
)

func TestInvalidScreenSampleRejectedBeforeChild(t *testing.T) {
	if _, e := RecognizeScreen(context.Background(), "/not-an-executable", []byte("not JPEG")); e == nil {
		t.Fatal("invalid sample accepted")
	}
}
