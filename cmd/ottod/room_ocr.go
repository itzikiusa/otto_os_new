package main

import (
	"io"
	"otto/internal/rooms/ocr"
)

// dispatchRoomOCR is called by the composition root before configuration,
// logging, signals, database access or listeners. It emits only the JSON string.
func dispatchRoomOCR(args []string, stdin io.Reader, stdout io.Writer) (int, bool) {
	if len(args) == 0 || args[0] != "room-ocr" {
		return 0, false
	}
	if ocr.RunStdio(stdin, stdout) {
		return 0, true
	}
	return 1, true
}
