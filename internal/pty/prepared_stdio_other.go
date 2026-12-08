//go:build !darwin && !linux

package pty

import "errors"

// PreparedStdio is constructor metadata only on unsupported native platforms.
// It starts no process; the native launcher still refuses these platforms.
type PreparedStdio struct {
	Program string
	Args    []string
	Dir     string
	Env     []string
}

func PrepareStdio(CommandSpec) (PreparedStdio, error) {
	return PreparedStdio{}, errors.New("native stdio preparation requires macOS or Linux")
}
