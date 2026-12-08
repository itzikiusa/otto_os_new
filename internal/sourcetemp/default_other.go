//go:build !darwin

package sourcetemp

import "runtime"

func platformDefault() (string, error) {
	if runtime.GOOS == "android" {
		return "/data/local/tmp", nil
	}
	if runtime.GOOS == "windows" {
		return "", ErrNativeUnavailable
	}
	return "/tmp", nil
}
