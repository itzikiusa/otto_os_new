//go:build darwin && !cgo

package sourcetemp

func platformDefault() (string, error) { return "", ErrNativeUnavailable }
