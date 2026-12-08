//go:build !darwin && !linux

package secrets

import (
	"errors"
	"os"
)

func nativeSignature(os.FileInfo) (FileSignature, error) {
	return FileSignature{}, errors.New("source generation metadata unsupported on this platform")
}
