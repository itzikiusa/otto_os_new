//go:build !darwin || !cgo

package ocr

import "errors"

func recognize([]byte) (string, error) {
	return "", errors.New("Local screen-text recognition requires macOS")
}
