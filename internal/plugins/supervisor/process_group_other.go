//go:build !darwin && !linux

package supervisor

import (
	"errors"
	"os/exec"
)

func configurePluginGroup(*exec.Cmd) error {
	return errors.New("plugin owned process groups unsupported")
}
func killPluginGroup(*exec.Cmd) error { return errors.New("plugin owned process groups unsupported") }
