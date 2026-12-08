//go:build !darwin && !linux

package product

import (
	"errors"
	"os"
	"os/exec"
	"otto/internal/processidentity"
)

func blenderConfigureChild(cmd *exec.Cmd) {}
func blenderStopChild(cmd *exec.Cmd) error {
	return blenderSignalOwned(func() error {
		_, err := processidentity.ObserveChildUnreaped(processidentity.PID(cmd.Process.Pid))
		return err
	}, func() error {
		err := cmd.Process.Kill()
		if errors.Is(err, os.ErrProcessDone) {
			return nil
		}
		return err
	})
}
