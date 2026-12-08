// Package ocr is the native, one-shot room-ocr child protocol. It has no daemon,
// state, configuration, logger, listener, session or credential dependencies.
package ocr

import (
	"io"
	"otto/internal/orderedjson"
	"otto/internal/rooms/session/engines"
)

// RunStdio mirrors source run_ocr_stdio: bounded JPEG stdin; one JSON string on
// success, and no diagnostic or private image/text output on failure.
func RunStdio(stdin io.Reader, stdout io.Writer) bool {
	b, e := io.ReadAll(io.LimitReader(stdin, 262145))
	if e != nil {
		return false
	}
	if _, _, e = engines.JPEGDimensions(b); e != nil {
		return false
	}
	text, e := recognize(b)
	if e != nil {
		return false
	}
	out, e := orderedjson.Marshal(text)
	if e != nil {
		return false
	}
	n, e := stdout.Write(out)
	return e == nil && n == len(out)
}
