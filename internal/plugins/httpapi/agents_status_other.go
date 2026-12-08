//go:build !darwin && !linux

package httpapi

import "fmt"

type codexExitMetadata interface {
	ExitCode() int
	Sys() any
}

func codexExitDisplay(exit codexExitMetadata) string {
	return fmt.Sprintf("exit status: %d", exit.ExitCode())
}
