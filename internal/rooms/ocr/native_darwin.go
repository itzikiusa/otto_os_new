//go:build darwin && cgo

package ocr

/*
#cgo CFLAGS: -mmacosx-version-min=12.0
#cgo LDFLAGS: -framework Foundation -framework Vision
#include <stdlib.h>
int otto_room_recognize(const void *bytes, size_t count, void **out, size_t *size);
*/
import "C"

import (
	"errors"
	"unsafe"
)

func recognize(bytes []byte) (string, error) {
	p := C.CBytes(bytes)
	defer C.free(p)
	var out unsafe.Pointer
	var n C.size_t
	if C.otto_room_recognize(p, C.size_t(len(bytes)), &out, &n) == 0 {
		return "", errors.New("Could not recognize text in this screen sample")
	}
	defer C.free(out)
	return string(C.GoBytes(out, C.int(n))), nil
}
