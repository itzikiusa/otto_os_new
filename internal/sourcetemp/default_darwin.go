//go:build darwin && cgo

package sourcetemp

/*
#include <unistd.h>
*/
import "C"
import "unsafe"

func platformDefault() (string, error) {
	return confstrDefault(func(buf []byte) uint64 {
		return uint64(C.confstr(C._CS_DARWIN_USER_TEMP_DIR, (*C.char)(unsafe.Pointer(&buf[0])), C.size_t(len(buf))))
	}), nil
}
