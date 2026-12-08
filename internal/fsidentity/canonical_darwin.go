//go:build darwin && cgo

// Package fsidentity resolves existing filesystem paths to their canonical
// spelling for source-compatible path identity, not inode identity.
package fsidentity

/*
#include <stdlib.h>
*/
import "C"

import (
	"strings"
	"syscall"
	"unsafe"
)

// Canonical uses Rust std fs::canonicalize's realpath(path, NULL) semantics.
// EvalSymlinks alone retains lookup case on APFS; separate hardlink names
// must remain separate even though spelling aliases resolve to the same path.
func Canonical(path string) (string, error) {
	if strings.IndexByte(path, 0) >= 0 {
		return "", syscall.EINVAL
	}
	input := C.CString(path)
	defer C.free(unsafe.Pointer(input))
	result, err := C.realpath(input, nil)
	if result == nil {
		return "", err
	}
	defer C.free(unsafe.Pointer(result))
	return C.GoString(result), nil
}
