package engines

import (
	"context"
	"encoding/json"
	"os"
	"otto/internal/serdejson"
	"runtime"
	"time"
)

// RecognizeScreen executes the composition root's captured ottod binary in its
// early, isolated room-ocr mode. Callers never select a program through an HTTP
// request. The owning process boundary makes native Vision cancellation real.
func RecognizeScreen(ctx context.Context, executable string, image []byte) (string, error) {
	if _, _, e := JPEGDimensions(image); e != nil {
		return "", e
	}
	if runtime.GOOS != "darwin" {
		return "", invalid("Local screen-text recognition requires macOS")
	}
	dir, e := os.MkdirTemp("", "otto-room-screen-")
	if e != nil {
		return "", internal(e)
	}
	defer os.RemoveAll(dir)
	out, e := run(ctx, executable, []string{"room-ocr"}, image, dir, 30*time.Second)
	if e != nil {
		return "", e
	}
	raw, parseError := serdejson.ParseField(out, serdejson.Field{Kind: serdejson.String})
	if parseError != nil {
		return "", upstream("Screen recognition returned invalid output")
	}
	var text string
	if e = json.Unmarshal(raw, &text); e != nil {
		return "", upstream("Screen recognition returned invalid output")
	}
	return text, nil
}
