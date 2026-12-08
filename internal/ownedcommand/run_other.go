//go:build !darwin && !linux

package ownedcommand

import (
	"errors"
	"os/exec"
)

func configureChild(*exec.Cmd) error { return errors.New("owned command unsupported on this platform") }
func killGroup(*exec.Cmd) error      { return errors.New("owned command unsupported on this platform") }
