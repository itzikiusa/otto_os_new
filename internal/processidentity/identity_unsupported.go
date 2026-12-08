//go:build (!darwin && !linux) || (darwin && !cgo)

package processidentity

import "errors"

func newNativeReader() (nativeReader, error) {
	return nil, errors.New("native process identity unavailable on this platform/build")
}

func WaitChildUnreaped(PID) error { return errors.New("native owned-child observation unavailable") }
