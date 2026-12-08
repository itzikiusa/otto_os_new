//go:build !unix

package status

import (
	"os/exec"

	"github.com/itzikiusa/otto-plugin-git/internal/gitprocess"
)

func configureProcessCancellation(cmd *exec.Cmd) {
	gitprocess.ConfigureCancellation(cmd)
}
