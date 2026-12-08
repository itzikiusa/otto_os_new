//go:build !unix

package fsio

import (
	"errors"
	"os"
)

// The source desktop filesystem operation is Unix-only. An unsupported host
// retains the best-effort cleanup root instead of widening deletion semantics.
func RemoveDirAll(path string) error {
	return &os.PathError{Op: "remove_dir_all", Path: path, Err: errors.ErrUnsupported}
}
