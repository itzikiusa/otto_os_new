//go:build (!darwin && !linux) || (darwin && !cgo)

package processidentity

import "errors"

func ObserveChildUnreaped(PID) (bool, error) {
	return false, errors.New("native owned-child observation unavailable")
}
