//go:build !darwin && !linux

package scripts

import (
	"errors"
	"os/exec"
)

func observeExit(*exec.Cmd) (<-chan error, func(), error) {
	return nil, nil, errors.New("non-reaping script process ownership observation is unsupported on this platform")
}
