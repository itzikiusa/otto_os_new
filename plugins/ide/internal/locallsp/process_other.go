//go:build !unix

package locallsp

import "os/exec"

func ownProcess(*exec.Cmd) {}
