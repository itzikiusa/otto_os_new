//go:build !darwin || !cgo || usage_sampler_fixture

package sampler

import "errors"

func newNativeResourceReader() (resourceNativeReader, error) {
	return nil, errors.New("native per-PID resources require macOS with cgo")
}
