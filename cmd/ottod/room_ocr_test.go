package main

import (
	"bytes"
	"testing"
)

func TestRoomOCRDispatchRejectsInvalidImageWithoutDaemonIO(t *testing.T) {
	var out bytes.Buffer
	code, handled := dispatchRoomOCR([]string{"room-ocr", "ignored-source-extra"}, bytes.NewReader([]byte("not JPEG")), &out)
	if !handled || code != 1 || out.Len() != 0 {
		t.Fatal(code, handled, out.Len())
	}
	if _, handled = dispatchRoomOCR([]string{"other"}, nil, nil); handled {
		t.Fatal("wrong mode selected")
	}
}
