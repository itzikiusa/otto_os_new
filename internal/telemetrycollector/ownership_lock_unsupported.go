//go:build !darwin && !linux

package telemetrycollector

import (
	"errors"
	"os"
)

func acquireOwnerLock(string) (*os.File, error) {
	return nil, errors.New("managed collector unavailable on this platform")
}
func openOwnedFile(string, int, os.FileMode) (*os.File, error) {
	return nil, errors.New("managed collector unavailable on this platform")
}
